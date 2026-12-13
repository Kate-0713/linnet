// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/changes/changesdb"
	"github.com/kate-0713/linnet/internal/outbox"
)

// Outbox events (ADR 38). All are internal: requesters never get them.
const (
	EventAwaitingApproval = "change.awaiting_approval"
	EventApproved         = "change.approved"
	EventRejected         = "change.rejected"

	// The same three for standard change templates (ADR 39).
	EventTemplateAwaitingApproval = "change_template.awaiting_approval"
	EventTemplateApproved         = "change_template.approved"
	EventTemplateRejected         = "change_template.rejected"
)

type eventData struct {
	Change eventChange `json:"change"`
	Actor  eventActor  `json:"actor"`
	// Approvers are those being asked, on change.awaiting_approval.
	Approvers []uuid.UUID `json:"approvers,omitempty"`
}

// eventChange never carries the plans or anyone's comment.
type eventChange struct {
	ID     uuid.UUID `json:"id"`
	Number int64     `json:"number"`
	Key    string    `json:"key"`
	Title  string    `json:"title"`
	Type   Type      `json:"type"`
	Risk   Risk      `json:"risk"`
	Status Status    `json:"status"`
}

type eventActor struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"display_name"`
}

// announce records an event about a change, as it is about to be saved, in
// tx.
func (s *Service) announce(ctx context.Context, tx *sql.Tx, q *changesdb.Queries, c Caller, x changesdb.Change, typ string, approvers []uuid.UUID) error {
	a, err := q.GetActor(ctx, changesdb.GetActorParams{UserID: c.UserID, DepartmentID: c.DepartmentID})
	if err != nil {
		return fmt.Errorf("actor name: %w", err)
	}
	data := eventData{
		Change: eventChange{
			ID: x.ID, Number: x.Number, Key: Key(a.TicketPrefix, x.Number), Title: x.Title,
			Type: Type(x.Type), Risk: Risk(x.Risk), Status: Status(x.Status),
		},
		Actor:     eventActor{ID: c.UserID, DisplayName: a.DisplayName},
		Approvers: approvers,
	}
	if _, err := s.outbox.Publish(ctx, tx, c.DepartmentID, typ, outbox.Internal, data); err != nil {
		return fmt.Errorf("publish %s: %w", typ, err)
	}
	return nil
}

// ask announces that a change is waiting on those listed who haven't
// decided: all of them, or those also in only.
func (s *Service) ask(ctx context.Context, tx *sql.Tx, q *changesdb.Queries, c Caller, x changesdb.Change, only []uuid.UUID) error {
	if !takingApprovers(Type(x.Type), Status(x.Status)) {
		return nil
	}
	rows, err := q.ListApprovals(ctx, changesdb.ListApprovalsParams{ChangeID: x.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return fmt.Errorf("list approvals: %w", err)
	}
	var waiting []uuid.UUID
	for _, a := range rows {
		if a.Decision == nil && (only == nil || slices.Contains(only, a.ApproverID)) {
			waiting = append(waiting, a.ApproverID)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	return s.announce(ctx, tx, q, c, x, EventAwaitingApproval, waiting)
}

// WaitingOn reports whether a change still wants this user's decision, so a
// queued email isn't sent to someone who has answered, been taken off the
// list or lost the right to approve.
func (s *Service) WaitingOn(ctx context.Context, department, change, user uuid.UUID) (bool, error) {
	n, err := s.q.GetApprovalNotice(ctx, changesdb.GetApprovalNoticeParams{ChangeID: change, DepartmentID: department, ApproverID: user})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("approval: %w", err)
	}
	if n.Decision != nil || !takingApprovers(Type(n.Type), Status(n.Status)) {
		return false, nil
	}
	return s.mayApprove(ctx, s.q, user, department, n.RaisedBy)
}

type templateEventData struct {
	Template eventTemplate `json:"template"`
	Actor    eventActor    `json:"actor"`
	// Approvers are those being asked, on change_template.awaiting_approval.
	Approvers []uuid.UUID `json:"approvers,omitempty"`
}

// eventTemplate, like eventChange, never carries the plans or a comment.
type eventTemplate struct {
	ID     uuid.UUID      `json:"id"`
	Name   string         `json:"name"`
	Title  string         `json:"title"`
	Risk   Risk           `json:"risk"`
	Status TemplateStatus `json:"status"`
}

// announceTemplate records an event about a template, as it is about to be
// saved, in tx.
func (s *Service) announceTemplate(ctx context.Context, tx *sql.Tx, q *changesdb.Queries, c Caller, t changesdb.ChangeTemplate, typ string, approvers []uuid.UUID) error {
	a, err := q.GetActor(ctx, changesdb.GetActorParams{UserID: c.UserID, DepartmentID: c.DepartmentID})
	if err != nil {
		return fmt.Errorf("actor name: %w", err)
	}
	data := templateEventData{
		Template:  eventTemplate{ID: t.ID, Name: t.Name, Title: t.Title, Risk: Risk(t.Risk), Status: TemplateStatus(t.Status)},
		Actor:     eventActor{ID: c.UserID, DisplayName: a.DisplayName},
		Approvers: approvers,
	}
	if _, err := s.outbox.Publish(ctx, tx, c.DepartmentID, typ, outbox.Internal, data); err != nil {
		return fmt.Errorf("publish %s: %w", typ, err)
	}
	return nil
}

// WaitingOnTemplate is WaitingOn for a template.
func (s *Service) WaitingOnTemplate(ctx context.Context, department, template, user uuid.UUID) (bool, error) {
	n, err := s.q.GetTemplateApprovalNotice(ctx, changesdb.GetTemplateApprovalNoticeParams{TemplateID: template, DepartmentID: department, ApproverID: user})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("approval: %w", err)
	}
	if n.Decision != nil || TemplateStatus(n.Status) != TemplateAwaiting || !n.SubmittedBy.Valid {
		return false, nil
	}
	return s.mayApprove(ctx, s.q, user, department, n.SubmittedBy.UUID)
}
