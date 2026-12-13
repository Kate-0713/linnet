// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/outbox"
)

// ApprovalEmailSink is the outbox sink name for email to change approvers
// (ADR 38).
const ApprovalEmailSink = "approval_email"

const (
	awaitingApproval         = "change.awaiting_approval"
	templateAwaitingApproval = "change_template.awaiting_approval"
)

// Approvals says whether a change or template is still waiting on a user.
// *changes.Service implements it.
type Approvals interface {
	WaitingOn(ctx context.Context, department, change, user uuid.UUID) (bool, error)
	WaitingOnTemplate(ctx context.Context, department, template, user uuid.UUID) (bool, error)
}

// SetApprovals turns on email to approvers; without it none is sent.
func (s *Service) SetApprovals(a Approvals) { s.approvals = a }

// changePayload is the part of a change event that notices use.
type changePayload struct {
	Type string `json:"type"`
	Data struct {
		Change struct {
			ID     uuid.UUID `json:"id"`
			Key    string    `json:"key"`
			Title  string    `json:"title"`
			Type   string    `json:"type"`
			Risk   string    `json:"risk"`
			Status string    `json:"status"`
		} `json:"change"`
		// Template is set instead of Change on change_template.* events.
		Template struct {
			ID    uuid.UUID `json:"id"`
			Name  string    `json:"name"`
			Title string    `json:"title"`
			Risk  string    `json:"risk"`
		} `json:"template"`
		Actor struct {
			ID          uuid.UUID `json:"id"`
			DisplayName string    `json:"display_name"`
		} `json:"actor"`
		Approvers []uuid.UUID `json:"approvers"`
	} `json:"data"`
}

// subject is what an awaiting-approval event asks about.
func (p changePayload) subject(typ string) uuid.UUID {
	if typ == templateAwaitingApproval {
		return p.Data.Template.ID
	}
	return p.Data.Change.ID
}

// emergencyStarted is the notice sent while an emergency change is still
// being carried out: there is nothing to decide yet.
func (p changePayload) emergencyStarted() bool { return p.Data.Change.Status == "in_progress" }

func parseChangePayload(raw []byte) (changePayload, error) {
	var p changePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, outbox.Permanent(fmt.Errorf("payload: %w", err))
	}
	return p, nil
}

// ApprovalEmailSink returns the outbox sink for approver email.
func (s *Service) ApprovalEmailSink() outbox.Sink { return approvalSink{s} }

type approvalSink struct{ s *Service }

func (approvalSink) Kind() string { return ApprovalEmailSink }

// A target is "<department>/<change or template>/<user>".
func parseApprovalTarget(t string) (dept, change, user uuid.UUID, ok bool) {
	parts := strings.Split(t, "/")
	if len(parts) != 3 {
		return dept, change, user, false
	}
	d, err1 := uuid.Parse(parts[0])
	c, err2 := uuid.Parse(parts[1])
	u, err3 := uuid.Parse(parts[2])
	return d, c, u, err1 == nil && err2 == nil && err3 == nil
}

// Routes: each approver being asked, except whoever did the asking, if the
// department sends email. Change events are internal, and so are these
// targets: an approver can read the change.
func (k approvalSink) Routes(ctx context.Context, e outbox.Event) ([]outbox.Route, error) {
	if (e.Type != awaitingApproval && e.Type != templateAwaitingApproval) || k.s.approvals == nil {
		return nil, nil
	}
	p, err := parseChangePayload(e.Payload)
	if err != nil {
		return nil, nil //nolint:nilerr // a payload email can't use is simply not routed
	}
	if _, _, ok, err := k.s.sender(ctx, e.DepartmentID); err != nil || !ok {
		return nil, err
	}
	var out []outbox.Route
	for _, user := range p.Data.Approvers {
		if user == p.Data.Actor.ID {
			continue
		}
		target := e.DepartmentID.String() + "/" + p.subject(e.Type).String() + "/" + user.String()
		out = append(out, outbox.Route{Target: target, Internal: true})
	}
	return out, nil
}

// Lookup: gone if the department stopped sending, the change or template no
// longer waits on this person, or they have no address.
func (k approvalSink) Lookup(ctx context.Context, target string) (outbox.Route, error) {
	dept, change, user, ok := parseApprovalTarget(target)
	if !ok || k.s.approvals == nil {
		return outbox.Route{}, outbox.ErrGone
	}
	if _, _, on, err := k.s.sender(ctx, dept); err != nil {
		return outbox.Route{}, err
	} else if !on {
		return outbox.Route{}, outbox.ErrGone
	}
	// The target is one or the other: IDs are unique, so asking both is safe.
	waiting, err := k.s.approvals.WaitingOn(ctx, dept, change, user)
	if err == nil && !waiting {
		waiting, err = k.s.approvals.WaitingOnTemplate(ctx, dept, change, user)
	}
	if err != nil {
		return outbox.Route{}, err
	} else if !waiting {
		return outbox.Route{}, outbox.ErrGone
	}
	if _, err := k.s.approver(ctx, user); err != nil {
		return outbox.Route{}, err
	}
	return outbox.Route{Target: target, Internal: true}, nil
}

func (s *Service) approver(ctx context.Context, user uuid.UUID) (mail.Address, error) {
	r, err := s.q.ApproverRecipient(ctx, user)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && r.Email == nil) {
		return mail.Address{}, outbox.ErrGone
	}
	if err != nil {
		return mail.Address{}, err
	}
	a, perr := mail.ParseAddress(*r.Email)
	if perr != nil {
		return mail.Address{}, outbox.Permanent(fmt.Errorf("the approver's address isn't valid: %w", perr))
	}
	return mail.Address{Name: r.DisplayName, Address: a.Address}, nil
}

func (k approvalSink) Deliver(ctx context.Context, target string, e outbox.Event) error {
	dept, change, user, ok := parseApprovalTarget(target)
	p, err := parseChangePayload(e.Payload)
	if err != nil {
		return err
	}
	if !ok || dept != e.DepartmentID || (e.Type != awaitingApproval && e.Type != templateAwaitingApproval) || change != p.subject(e.Type) ||
		!slices.Contains(p.Data.Approvers, user) {
		return outbox.Permanent(errors.New("email target doesn't match the event")) // defence in depth
	}
	// Checked again as the mail is made: the list may have changed.
	if _, err := k.Lookup(ctx, target); errors.Is(err, outbox.ErrGone) {
		return outbox.Permanent(errors.New("the approval no longer waits on this person"))
	} else if err != nil {
		return err
	}
	cfg, d, _, err := k.s.sender(ctx, dept)
	if err != nil {
		return err
	}
	to, err := k.s.approver(ctx, user)
	if err != nil {
		return err
	}
	v := emailView{
		Kind: "approval", Dept: cfg.FromName, Key: p.Data.Change.Key, Title: clip(p.Data.Change.Title, 200),
		Actor: p.Data.Actor.DisplayName, ChangeType: p.Data.Change.Type, Risk: p.Data.Change.Risk,
	}
	if p.emergencyStarted() {
		v.Kind = "emergency"
	}
	// path is what the link and the mail thread are about.
	path, thread := []string{d.Slug, "changes", v.Key}, "change-"
	if e.Type == templateAwaitingApproval {
		t := p.Data.Template
		v.Kind, v.Title, v.Risk = "template", clip(t.Name, 200), t.Risk
		path, thread = []string{d.Slug, "changes", "templates", t.ID.String()}, "change-template-"
	}
	if s := k.s; s.base != nil {
		v.Link = s.base.JoinPath(path...).String()
	}
	dom := domainOf(cfg.FromAddress)
	m := outgoing{
		From: mail.Address{Name: cfg.FromName, Address: cfg.FromAddress}, To: to,
		Subject: subjectFor(v), MessageID: e.ID.String() + "." + user.String() + "@" + dom,
		Thread: thread + change.String() + "@" + dom, Date: k.s.now(),
	}
	return k.s.send(ctx, cfg, m, v)
}
