// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/mail"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/markdown"
	"github.com/kate-0713/linnet/internal/notify/notifydb"
	"github.com/kate-0713/linnet/internal/outbox"
)

// EmailSink is the outbox sink name for requester email.
const EmailSink = "email"

// emailPayload is the part of a ticket event that email uses.
type emailPayload struct {
	Type string `json:"type"`
	Data struct {
		Ticket struct {
			ID        uuid.UUID `json:"id"`
			Key       string    `json:"key"`
			Title     string    `json:"title"`
			Requester struct {
				ID uuid.UUID `json:"id"`
			} `json:"requester"`
		} `json:"ticket"`
		Actor *struct {
			ID          uuid.UUID `json:"id"`
			DisplayName string    `json:"display_name"`
		} `json:"actor"`
		Changes []struct {
			Type  string         `json:"type"`
			After map[string]any `json:"after"`
		} `json:"changes"`
		Message *struct {
			Visibility  string `json:"visibility"`
			BodyMD      string `json:"body_md"`
			Attachments int    `json:"attachments"`
		} `json:"message"`
	} `json:"data"`
}

// emailKind says which requester email an event is, or "": a public reply
// by someone else, or the ticket resolved or closed by someone else (or
// by Linnet, as when it auto-closes). Internal events are never email.
func emailKind(e outbox.Event, p emailPayload) string {
	if e.Visibility != outbox.Public || p.Data.Ticket.Requester.ID == uuid.Nil {
		return ""
	}
	byRequester := p.Data.Actor != nil && p.Data.Actor.ID == p.Data.Ticket.Requester.ID
	if byRequester {
		return ""
	}
	switch p.Type {
	case "ticket.message_added":
		if p.Data.Message != nil && p.Data.Message.Visibility == "public" && p.Data.Actor != nil {
			return "reply"
		}
	case "ticket.updated":
		kind := ""
		for _, c := range p.Data.Changes {
			if c.Type != "status_changed" {
				continue
			}
			switch c.After["status"] {
			case "resolved":
				kind = "resolved"
			case "closed":
				kind = "closed"
			}
		}
		return kind
	}
	return ""
}

func parseEmailPayload(raw []byte) (emailPayload, error) {
	var p emailPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, outbox.Permanent(fmt.Errorf("payload: %w", err))
	}
	return p, nil
}

// EmailSink returns the outbox sink for requester email.
func (s *Service) EmailSink() outbox.Sink { return emailSink{s} }

type emailSink struct{ s *Service }

func (emailSink) Kind() string { return EmailSink }

// A target is "<department>/<user>".
func emailTarget(dept, user uuid.UUID) string { return dept.String() + "/" + user.String() }

func parseTarget(t string) (dept, user uuid.UUID, ok bool) {
	a, b, found := strings.Cut(t, "/")
	d, err1 := uuid.Parse(a)
	u, err2 := uuid.Parse(b)
	return d, u, found && err1 == nil && err2 == nil
}

// Routes: the ticket's requester, if the event is one they're mailed
// about and the department sends email. Requester mail is always public.
func (k emailSink) Routes(ctx context.Context, e outbox.Event) ([]outbox.Route, error) {
	if !strings.HasPrefix(e.Type, "ticket.") || e.Visibility != outbox.Public {
		return nil, nil
	}
	p, err := parseEmailPayload(e.Payload)
	if err != nil || emailKind(e, p) == "" {
		return nil, nil //nolint:nilerr // a payload email can't use is simply not routed
	}
	_, _, ok, err := k.s.sender(ctx, e.DepartmentID)
	if err != nil || !ok {
		return nil, err
	}
	return []outbox.Route{{Target: emailTarget(e.DepartmentID, p.Data.Ticket.Requester.ID)}}, nil
}

// Lookup: gone if the department stopped sending, or the requester was
// deactivated, lost their address or left the department.
func (k emailSink) Lookup(ctx context.Context, target string) (outbox.Route, error) {
	dept, user, ok := parseTarget(target)
	if !ok {
		return outbox.Route{}, outbox.ErrGone
	}
	if _, _, on, err := k.s.sender(ctx, dept); err != nil {
		return outbox.Route{}, err
	} else if !on {
		return outbox.Route{}, outbox.ErrGone
	}
	if _, err := k.s.recipient(ctx, dept, user); err != nil {
		return outbox.Route{}, err
	}
	return outbox.Route{Target: target}, nil
}

func (s *Service) recipient(ctx context.Context, dept, user uuid.UUID) (mail.Address, error) {
	r, err := s.q.EmailRecipient(ctx, notifydb.EmailRecipientParams{UserID: user, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && r.Email == nil) {
		return mail.Address{}, outbox.ErrGone
	}
	if err != nil {
		return mail.Address{}, err
	}
	a, perr := mail.ParseAddress(*r.Email)
	if perr != nil {
		return mail.Address{}, outbox.Permanent(fmt.Errorf("the requester's address isn't valid: %w", perr))
	}
	return mail.Address{Name: r.DisplayName, Address: a.Address}, nil
}

func (k emailSink) Deliver(ctx context.Context, target string, e outbox.Event) error {
	dept, user, ok := parseTarget(target)
	if !ok || dept != e.DepartmentID || e.Visibility != outbox.Public {
		return outbox.Permanent(errors.New("email target doesn't match the event")) // defence in depth
	}
	p, err := parseEmailPayload(e.Payload)
	if err != nil {
		return err
	}
	kind := emailKind(e, p)
	if kind == "" || p.Data.Ticket.Requester.ID != user {
		return outbox.Permanent(errors.New("not an event the requester is emailed about"))
	}
	cfg, d, on, err := k.s.sender(ctx, dept)
	if err != nil {
		return err
	}
	if !on {
		return outbox.Permanent(errors.New("email was turned off"))
	}
	to, err := k.s.recipient(ctx, dept, user)
	if errors.Is(err, outbox.ErrGone) {
		return outbox.Permanent(errors.New("the requester can no longer be emailed"))
	}
	if err != nil {
		return err
	}
	v := emailView{
		Kind: kind, Dept: cfg.FromName, Key: p.Data.Ticket.Key, Title: clip(p.Data.Ticket.Title, 200),
		CloseDays: d.AutoCloseDays,
	}
	if p.Data.Actor != nil {
		v.Actor = p.Data.Actor.DisplayName
	}
	if kind == "reply" && p.Data.Message != nil {
		// Only public messages reach here (emailKind); the body is the
		// same sanitised HTML the requester sees in Linnet.
		v.BodyText = p.Data.Message.BodyMD
		v.Body = template.HTML(markdown.ToHTML(p.Data.Message.BodyMD)) //nolint:gosec // sanitised by bluemonday
		v.Files = p.Data.Message.Attachments
	}
	if s := k.s; s.base != nil {
		v.Link = s.base.JoinPath(d.Slug, "tickets", v.Key).String()
	}
	// With email-to-ticket on, replies go to the department's mailbox.
	replyTo, err := k.s.q.DepartmentMailbox(ctx, dept)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		replyTo = ""
	case err != nil:
		return err
	}
	v.Replyable = replyTo != ""
	dom := domainOf(cfg.FromAddress)
	m := outgoing{ReplyTo: replyTo,
		From: mail.Address{Name: cfg.FromName, Address: cfg.FromAddress}, To: to,
		Subject: subjectFor(v), MessageID: e.ID.String() + "@" + dom,
		Thread: "ticket-" + p.Data.Ticket.ID.String() + "@" + dom, Date: k.s.now(),
	}
	return k.s.send(ctx, cfg, m, v)
}

// send renders and sends one email.
func (s *Service) send(ctx context.Context, cfg EmailSettings, m outgoing, v emailView) error {
	var html strings.Builder
	if err := htmlMail.Execute(&html, v); err != nil {
		return outbox.Permanent(err)
	}
	m.Text, m.HTML = textMail(v), html.String()
	msg, err := m.bytes()
	if err != nil {
		return outbox.Permanent(err)
	}
	var password []byte
	if cfg.HasPassword {
		r, err := s.q.EmailSettings(ctx)
		if err != nil {
			return err
		}
		if password, err = s.box.Open(r.SmtpPassword, smtpBoxContext); err != nil {
			return outbox.Permanent(fmt.Errorf("can't read the SMTP password: %w", err))
		}
	}
	return s.sendMail(ctx, cfg, password, m.To.Address, msg)
}

// TestEmail sends a test message now, from the department's sender if
// dept isn't Nil (even before email is turned on there), or else from
// the instance's.
func (s *Service) TestEmail(ctx context.Context, dept uuid.UUID, to string) error {
	addr, err := mail.ParseAddress(strings.TrimSpace(to))
	if err != nil || addr.Name != "" {
		return fieldError("to", "must be an email address")
	}
	cfg, err := s.EmailSettings(ctx)
	if err != nil {
		return err
	}
	if !cfg.Configured() {
		return fieldError("to", "set up the SMTP server first (Administration, General)")
	}
	name := cfg.FromName
	if dept != uuid.Nil {
		d, err := s.q.DepartmentEmail(ctx, dept)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		name = d.Name
		if d.EmailFromName != "" {
			name = d.EmailFromName
		}
		if d.EmailFromAddress != "" {
			cfg.FromAddress = d.EmailFromAddress
		}
	}
	cfg.FromName = name
	id := uuid.Must(uuid.NewV7())
	m := outgoing{
		From: mail.Address{Name: name, Address: cfg.FromAddress}, To: mail.Address{Address: addr.Address},
		Subject: "Linnet test email", MessageID: id.String() + "@" + domainOf(cfg.FromAddress), Date: s.now(),
	}
	return s.send(ctx, cfg, m, emailView{Kind: "test", Dept: name})
}

func fieldError(field, msg string) error {
	return addField(nil, field, msg)
}

// TestEmailToSelf sends a department's test email to the caller's own
// address: a department admin can't use it to mail anyone else.
func (s *Service) TestEmailToSelf(ctx context.Context, dept, user uuid.UUID) (string, error) {
	addr, err := s.q.UserEmail(ctx, user)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && addr == nil) {
		return "", fieldError("to", "your account has no email address")
	}
	if err != nil {
		return "", err
	}
	return *addr, s.TestEmail(ctx, dept, *addr)
}
