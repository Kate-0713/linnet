// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/changes/changesdb"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// Ticket is a ticket linked to a change, as the caller may see it.
type Ticket struct {
	Number int64
	Key    string
	Title  string
	Status string
}

// ticketScope is which tickets the caller sees: ok is false for none, and
// only is set for those who see just their own.
func (c Caller) ticketScope() (only uuid.NullUUID, ok bool) {
	if c.Perms.Has(rbac.TicketRead) {
		return only, true
	}
	return uuid.NullUUID{UUID: c.UserID, Valid: true}, c.Perms.Has(rbac.TicketReadOwn)
}

// Tickets lists a change's tickets. Seeing a change doesn't show anyone a
// ticket they couldn't open: a Change approver sees only their own.
func (s *Service) Tickets(ctx context.Context, c Caller, number int64) ([]Ticket, error) {
	r, err := get(ctx, s.q, c, number)
	if err != nil {
		return nil, err
	}
	out := []Ticket{}
	only, ok := c.ticketScope()
	if !ok {
		return out, nil
	}
	rows, err := s.q.ListLinks(ctx, changesdb.ListLinksParams{
		ChangeID: r.Change.ID, DepartmentID: c.DepartmentID, OnlyRequester: only,
	})
	if err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}
	for _, t := range rows {
		out = append(out, Ticket{Number: t.Number, Key: fmt.Sprintf("%s-%d", t.TicketPrefix, t.Number), Title: t.Title, Status: t.Status})
	}
	return out, nil
}

// LinkTicket links a ticket the caller can see. Linking one that's already
// there does nothing.
func (s *Service) LinkTicket(ctx context.Context, c Caller, actor audit.Actor, number, ticket int64) error {
	return s.changeLink(ctx, c, number, ticket, func(tx *sql.Tx, q *changesdb.Queries, change, id uuid.UUID) error {
		n, err := q.InsertLink(ctx, changesdb.InsertLinkParams{
			ChangeID: change, TicketID: id, DepartmentID: c.DepartmentID, CreatedBy: c.UserID,
		})
		if err != nil {
			return fmt.Errorf("link ticket: %w", err)
		}
		if n == 0 {
			return nil
		}
		count, err := q.CountLinks(ctx, changesdb.CountLinksParams{ChangeID: change, DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("count links: %w", err)
		}
		if count > MaxTicketsPerChange {
			return validate.FieldErrors{"ticket": "a change can have at most 50 tickets"}
		}
		return record(ctx, tx, c, actor, change, "change.ticket_linked", number, ticket)
	})
}

// UnlinkTicket takes a ticket off; ErrNotFound if it isn't on the change.
func (s *Service) UnlinkTicket(ctx context.Context, c Caller, actor audit.Actor, number, ticket int64) error {
	return s.changeLink(ctx, c, number, ticket, func(tx *sql.Tx, q *changesdb.Queries, change, id uuid.UUID) error {
		n, err := q.DeleteLink(ctx, changesdb.DeleteLinkParams{ChangeID: change, TicketID: id, DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("unlink ticket: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return record(ctx, tx, c, actor, change, "change.ticket_unlinked", number, ticket)
	})
}

// changeLink runs fn with the change and ticket both checked. Links are
// audited but make no change or ticket event: those trails reach people
// who may not see the ticket, or the change.
func (s *Service) changeLink(ctx context.Context, c Caller, number, ticket int64,
	fn func(tx *sql.Tx, q *changesdb.Queries, change, ticket uuid.UUID) error,
) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := get(ctx, q, c, number)
		if err != nil {
			return err
		}
		if !c.owns(r.Change.RaisedBy) {
			return ErrForbidden
		}
		if Status(r.Change.Status) == Reviewed {
			return ErrLocked
		}
		only, ok := c.ticketScope()
		if !ok {
			return ErrNotFound
		}
		id, err := q.LinkTicket(ctx, changesdb.LinkTicketParams{DepartmentID: c.DepartmentID, Number: ticket, OnlyRequester: only})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("find ticket: %w", err)
		}
		return fn(tx, q, r.Change.ID, id)
	})
}

func record(ctx context.Context, tx *sql.Tx, c Caller, actor audit.Actor, change uuid.UUID, action string, number, ticket int64) error {
	return audit.Record(ctx, tx, audit.Entry{
		Actor: actor, Action: action, TargetType: "change", TargetID: change,
		Details: map[string]any{"department_id": c.DepartmentID, "number": number, "ticket": ticket},
	})
}
