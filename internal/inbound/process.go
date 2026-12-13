// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/inbound/inbounddb"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// Outcomes of a message.
const (
	OutcomeCreated  = "created"  // a new ticket
	OutcomeReplied  = "replied"  // a reply on a ticket
	OutcomeIgnored  = "ignored"  // automatic mail, unknown senders
	OutcomeRejected = "rejected" // couldn't be trusted or used
)

// systemActor is who audit entries made by mail are from.
var systemActor = audit.Actor{Username: "email"}

type result struct {
	outcome, reason string
	ticket          uuid.NullUUID
}

// handle turns one message into a ticket or reply, or decides not to, and
// logs what happened. It returns an error only for failures worth trying
// again (the database); everything about the message itself is an outcome.
func (s *Service) handle(ctx context.Context, m inbounddb.Mailbox, raw []byte, own map[string]bool) error {
	e, err := Parse(raw)
	if err != nil {
		return s.record(ctx, m, Email{MessageKey: hashKey(raw)}, result{OutcomeRejected, "couldn't read the message", uuid.NullUUID{}})
	}
	seen, err := s.q.SeenMessage(ctx, inbounddb.SeenMessageParams{MailboxID: m.ID, MessageKey: e.MessageKey})
	if err != nil {
		return err
	}
	if seen > 0 {
		return nil // handled before, say before a crash
	}
	r, err := s.decide(ctx, m, e, own)
	if err != nil {
		// Logged and recorded rather than retried: a message that always
		// fails would otherwise block the mailbox. It's left unread there.
		slog.Error("inbound: handle message", "mailbox", m.ID, "err", err)
		r = result{OutcomeRejected, "Linnet couldn't handle this message: see the server log", noTicket}
		if err := s.record(ctx, m, e, r); err != nil {
			return err
		}
		return errLeaveUnread
	}
	return s.record(ctx, m, e, r)
}

// errLeaveUnread: handled, but don't mark the message read.
var errLeaveUnread = errors.New("leave unread")

var noTicket = uuid.NullUUID{}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func (s *Service) record(ctx context.Context, m inbounddb.Mailbox, e Email, r result) error {
	from := e.From.Address
	if from == "" && e.FromCount > 1 {
		from = "(several senders)"
	}
	slog.Info("inbound email", "mailbox", m.ID, "from", from, "outcome", r.outcome, "reason", r.reason)
	return s.q.RecordMessage(ctx, inbounddb.RecordMessageParams{
		ID: uuid.Must(uuid.NewV7()), MailboxID: m.ID, DepartmentID: m.DepartmentID, MessageKey: e.MessageKey,
		FromAddress: clip(from, 320), Subject: clip(e.Subject, 300), Outcome: r.outcome,
		Reason: clip(r.reason, 500), TicketID: r.ticket,
	})
}

func (s *Service) decide(ctx context.Context, m inbounddb.Mailbox, e Email, own map[string]bool) (result, error) {
	none := uuid.NullUUID{}
	switch {
	case e.FromCount != 1 || !validate.Email(e.From.Address):
		return result{OutcomeRejected, "the message must be from exactly one address", none}, nil
	case own[e.From.Address]:
		return result{OutcomeIgnored, "sent from one of Linnet's own addresses", none}, nil
	case e.Automatic:
		return result{OutcomeIgnored, "automatic mail (" + e.AutomaticWhy + ")", none}, nil
	}
	if m.RequireAuth {
		if ok, why := Authenticated(e.AuthResults, e.From.Address, m.AuthservID); !ok {
			return result{OutcomeRejected, "sender not verified: " + why, none}, nil
		}
	}

	user, why, err := s.sender(ctx, m, e)
	if err != nil || user == uuid.Nil {
		return result{OutcomeIgnored, why, none}, err
	}
	perms, err := s.deps.Perms.PermissionsFor(ctx, user, m.DepartmentID)
	if err != nil {
		return result{}, err
	}
	c := tickets.Caller{UserID: user, DepartmentID: m.DepartmentID, Perms: perms}

	body := StripReply(e.Text)
	ups, skipped := s.uploads(e)
	if len(skipped) > 0 {
		body = strings.TrimSpace(body + "\n\n_Attachments not added: " + strings.Join(skipped, "; ") + "._")
	}
	body = clipBody(body)

	prefix, err := s.q.TicketPrefix(ctx, m.DepartmentID)
	if err != nil {
		s.deps.Tickets.DiscardUploads(ups)
		return result{}, err
	}
	followUp := ""
	if num, ok, err := s.thread(ctx, m, e, prefix); err != nil {
		s.deps.Tickets.DiscardUploads(ups)
		return result{}, err
	} else if ok {
		_, t, err := s.deps.Tickets.AddMessage(ctx, c, num, tickets.MessageInput{Body: body, Visibility: tickets.Public, Uploads: ups})
		switch {
		case err == nil:
			return result{OutcomeReplied, "", uuid.NullUUID{UUID: t.ID, Valid: true}}, nil
		case errors.Is(err, tickets.ErrClosed):
			// A closed ticket is locked: start a new one that points back.
			followUp = prefix + "-" + strconv.FormatInt(num, 10)
		case errors.Is(err, tickets.ErrForbidden), errors.Is(err, tickets.ErrNotFound):
			// Not theirs to reply on: a new ticket of their own, without
			// saying whether the other one exists.
		default:
			var fe validate.FieldErrors
			if errors.As(err, &fe) {
				return result{OutcomeRejected, "the reply couldn't be added: " + fe.Error(), none}, nil
			}
			return result{}, err
		}
		ups, _ = s.uploads(e) // AddMessage discarded them on failure
	}

	title := cleanSubject(e.Subject, prefix)
	if followUp != "" {
		body = "Follow-up to " + followUp + ", which is closed.\n\n" + body
	}
	if body == "" && len(ups) > 0 {
		body = "(no text)"
	}
	t, err := s.deps.Tickets.Create(ctx, c, tickets.CreateInput{Title: title, Description: clipBody(body)})
	if err != nil {
		s.deps.Tickets.DiscardUploads(ups)
		var fe validate.FieldErrors
		switch {
		case errors.Is(err, tickets.ErrForbidden):
			return result{OutcomeRejected, "the sender can't raise tickets in this department", none}, nil
		case errors.As(err, &fe):
			return result{OutcomeRejected, "the ticket couldn't be created: " + fe.Error(), none}, nil
		}
		return result{}, err
	}
	created := uuid.NullUUID{UUID: t.ID, Valid: true}
	if len(ups) > 0 {
		// Attachments go on a first message from the requester: tickets
		// are created without files.
		if _, _, err := s.deps.Tickets.AddMessage(ctx, c, t.Number, tickets.MessageInput{Body: "Attachments from the email.", Visibility: tickets.Public, Uploads: ups}); err != nil {
			return result{OutcomeCreated, "the attachments couldn't be added", created}, nil
		}
	}
	return result{OutcomeCreated, "", created}, nil
}

// sender finds the account a message is from, making one if the mailbox
// allows it. uuid.Nil with a reason means ignore the message.
func (s *Service) sender(ctx context.Context, m inbounddb.Mailbox, e Email) (uuid.UUID, string, error) {
	row, err := s.q.MemberByEmail(ctx, inbounddb.MemberByEmailParams{DepartmentID: m.DepartmentID, Email: e.From.Address})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !m.CreateRequesters {
			return uuid.Nil, "unknown sender (this mailbox doesn't create accounts)", nil
		}
		u, err := s.newRequester(ctx, e.From.Address, e.From.Name)
		if err != nil {
			return uuid.Nil, "", err
		}
		if err := s.join(ctx, m.DepartmentID, u.Username); err != nil {
			return uuid.Nil, "", err
		}
		return u.ID, "", nil
	case err != nil:
		return uuid.Nil, "", err
	case !row.Active:
		return uuid.Nil, "the sender's account is deactivated", nil
	case !row.Member:
		if !m.CreateRequesters {
			return uuid.Nil, "the sender isn't a member of this department", nil
		}
		if err := s.join(ctx, m.DepartmentID, row.Username); err != nil {
			return uuid.Nil, "", err
		}
	}
	return row.ID, "", nil
}

func (s *Service) join(ctx context.Context, dept uuid.UUID, username string) error {
	key := rbac.RoleRequester
	role, err := s.q.RoleIDByKey(ctx, &key)
	if err != nil {
		return fmt.Errorf("requester role: %w", err)
	}
	_, err = s.deps.Members.AddMember(ctx, systemActor, dept, username, role)
	return err
}

var notUsername = regexp.MustCompile(`[^a-z0-9._-]+`)

// newRequester invites an account for an unknown sender: no password,
// so they sign in once staff send them the invite link (or with SSO).
func (s *Service) newRequester(ctx context.Context, addr, name string) (accounts.User, error) {
	local := strings.ToLower(addr[:strings.LastIndexByte(addr, '@')])
	base := strings.Trim(notUsername.ReplaceAllString(local, "-"), "-._")
	if base == "" {
		base = "requester"
	}
	if len(base) > 56 {
		base = base[:56]
	}
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) {
		name = local
	}
	for i := 0; i < 20; i++ {
		u := base
		if i > 0 {
			u = base + "-" + strconv.Itoa(i+1)
		}
		if i >= 10 {
			u = base + "-" + uuid.Must(uuid.NewRandom()).String()[:6]
		}
		taken, err := s.q.UsernameTaken(ctx, u)
		if err != nil {
			return accounts.User{}, err
		}
		if taken > 0 {
			continue
		}
		user, _, err := s.deps.Accounts.Invite(ctx, systemActor, accounts.InviteInput{Username: u, DisplayName: clip(name, 200), Email: addr})
		var fe validate.FieldErrors
		if errors.As(err, &fe) && fe["username"] != "" {
			continue // taken meanwhile
		}
		return user, err
	}
	return accounts.User{}, errors.New("no free username for a new requester")
}

var ticketToken = regexp.MustCompile(`\[([A-Za-z][A-Za-z0-9]{0,9})-([0-9]{1,18})\]`)

// thread finds the ticket a message replies to: by the thread ID Linnet
// puts in In-Reply-To and References, or by [IT-42] in the subject. Only
// tickets of this department count; whether the sender may reply on it is
// for AddMessage to decide.
func (s *Service) thread(ctx context.Context, m inbounddb.Mailbox, e Email, prefix string) (int64, bool, error) {
	for _, id := range e.InReplyTo {
		rest, ok := strings.CutPrefix(id, "ticket-")
		if !ok {
			continue
		}
		raw, _, ok := strings.Cut(rest, "@")
		if !ok {
			continue
		}
		tid, err := uuid.Parse(raw)
		if err != nil {
			continue
		}
		num, err := s.q.TicketByID(ctx, inbounddb.TicketByIDParams{ID: tid, DepartmentID: m.DepartmentID})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, false, err
		}
		return num, true, nil
	}
	for _, mt := range ticketToken.FindAllStringSubmatch(e.Subject, -1) {
		if strings.EqualFold(mt[1], prefix) {
			n, err := strconv.ParseInt(mt[2], 10, 64)
			if err == nil {
				return n, true, nil
			}
		}
	}
	return 0, false, nil
}

var replyPrefix = regexp.MustCompile(`(?i)^\s*((re|fw|fwd|aw|sv|vs|antw)\s*(\[\d+\])?\s*:\s*)+`)

// cleanSubject makes a ticket title from a subject: without Re:/Fwd:, the
// department's [IT-42] tokens or Linnet's "Resolved:" prefix.
func cleanSubject(s, prefix string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = ticketToken.ReplaceAllStringFunc(s, func(t string) string {
		if mt := ticketToken.FindStringSubmatch(t); strings.EqualFold(mt[1], prefix) {
			return ""
		}
		return t
	})
	for {
		before := s
		s = replyPrefix.ReplaceAllString(strings.TrimSpace(s), "")
		for _, p := range []string{"Resolved:", "Closed:"} {
			if len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) {
				s = s[len(p):]
			}
		}
		s = strings.TrimSpace(s)
		if s == before {
			break
		}
	}
	if s == "" {
		s = "(no subject)"
	}
	return clip(s, tickets.MaxTitleLen)
}

// uploads stores a message's attachments through the same checks as the
// API (allowed types, size), up to the per-message limit. It returns
// what couldn't be added, for a note on the message.
func (s *Service) uploads(e Email) ([]tickets.Upload, []string) {
	var ups []tickets.Upload
	var skipped []string
	for _, p := range e.Attachments {
		if len(ups) >= attachments.MaxFilesPerMessage {
			skipped = append(skipped, fmt.Sprintf("%s (more than %d files)", attachments.CleanFilename(p.Filename), attachments.MaxFilesPerMessage))
			continue
		}
		u, err := s.deps.Tickets.StoreUpload(p.Filename, bytes.NewReader(p.Content))
		if err != nil {
			reason := "not an allowed file type"
			switch {
			case errors.Is(err, tickets.ErrNoStore):
				reason = "attachments aren't set up"
			case errors.Is(err, attachments.ErrTooLarge):
				reason = "too large"
			case errors.Is(err, attachments.ErrContentMismatch):
				reason = "content doesn't match its file type"
			}
			skipped = append(skipped, attachments.CleanFilename(p.Filename)+" ("+reason+")")
			continue
		}
		ups = append(ups, u)
	}
	return ups, skipped
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func clipBody(s string) string {
	const note = "\n\n_The email was longer; the rest was cut._"
	if len(s) <= tickets.MaxBodyLen {
		return s
	}
	return clip(s, tickets.MaxBodyLen-len(note)) + note
}
