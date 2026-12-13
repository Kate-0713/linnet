// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
)

// AlertInput is a ticket opened by a monitoring alert (ADR 26). The
// alerts package checked the source when it was saved; the requester is
// the source's account.
type AlertInput struct {
	DepartmentID    uuid.UUID
	Requester       uuid.UUID
	Title           string
	Description     string
	Impact, Urgency Level
	Tags            []uuid.UUID
	Source          string // the alert source's name, for the history
	Key             string
}

// CreateAlert raises a ticket as the system, inside the caller's
// transaction so the alert's state is saved in the same commit.
func (s *Service) CreateAlert(ctx context.Context, tx *sql.Tx, in AlertInput) (Ticket, error) {
	return s.insert(ctx, tx, newTicket{
		dept: in.DepartmentID, title: clipText(in.Title, MaxTitleLen), description: clipText(in.Description, MaxBodyLen),
		requester: in.Requester, status: StatusNew,
		impact: in.Impact, urgency: in.Urgency, priority: matrix(in.Impact, in.Urgency),
		createdDetails: map[string]any{"alert_source": in.Source},
		tags:           in.Tags,
	})
}

// AlertChange is a known alert firing again or recovering.
type AlertChange struct {
	Recovered bool
	Source    string
	Message   string // what the tool said, clipped
	// Resolve the ticket on recovery unless staff have worked on it.
	Resolve bool
}

// AlertResult is what an alert change did to its ticket.
type AlertResult string

// Results of ApplyAlert.
const (
	AlertNoted    AlertResult = "noted"    // recorded in the history only
	AlertResolved AlertResult = "resolved" // recovered, and nobody had worked on it
	AlertReopened AlertResult = "reopened" // fired again on a resolved ticket
)

// ApplyAlert records an alert firing again or recovering on its ticket,
// as the system. A closed ticket is left alone (ErrClosed): the caller
// opens a new one for a new firing.
//
//   - Recovery resolves a ticket nobody but the requester has touched
//     (assigned, written on or changed), when asked to; otherwise it's
//     only noted.
//   - Firing again reopens a resolved ticket.
func (s *Service) ApplyAlert(ctx context.Context, tx *sql.Tx, dept, ticketID uuid.UUID, ch AlertChange) (Ticket, AlertResult, error) {
	q := s.q.WithTx(tx)
	r, err := q.LockTicketByID(ctx, ticketsdb.LockTicketByIDParams{ID: ticketID, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, "", ErrNotFound
	}
	if err != nil {
		return Ticket{}, "", fmt.Errorf("lock ticket: %w", err)
	}
	cur := ticketsdb.LockTicketRow(r)
	if Status(cur.Status) == StatusClosed {
		return Ticket{}, "", ErrClosed
	}
	ev := s.events(tx, cur.ID, dept, uuid.Nil)
	typ := EventAlertFired
	if ch.Recovered {
		typ = EventAlertRecovered
	}
	if err := ev.add(ctx, typ, nil, map[string]any{"source": ch.Source, "message": clipText(ch.Message, 1000)}); err != nil {
		return Ticket{}, "", err
	}
	result := AlertNoted
	next := cur
	switch {
	case ch.Recovered && ch.Resolve && Status(cur.Status) != StatusResolved:
		touched, err := q.TouchedByStaff(ctx, ticketsdb.TouchedByStaffParams{ID: cur.ID, DepartmentID: dept})
		if err != nil {
			return Ticket{}, "", err
		}
		if !touched {
			setStatus(&next, StatusResolved, s.now())
			result = AlertResolved
		}
	case !ch.Recovered && Status(cur.Status) == StatusResolved:
		setStatus(&next, StatusOpen, s.now())
		result = AlertReopened
	}
	if next.Status != cur.Status {
		if err := ev.add(ctx, EventStatusChanged, map[string]any{"status": cur.Status},
			map[string]any{"status": next.Status, "reason": "alert_" + string(result)}); err != nil {
			return Ticket{}, "", err
		}
		if err := s.write(ctx, q, next); err != nil {
			return Ticket{}, "", err
		}
		if err := s.track(ctx, tx, SLAChange{TicketID: cur.ID, DepartmentID: dept, At: s.now(), From: Status(cur.Status), To: Status(next.Status)}); err != nil {
			return Ticket{}, "", err
		}
	}
	t, err := s.get(ctx, q, dept, cur.Number, uuid.NullUUID{})
	if err != nil {
		return Ticket{}, "", err
	}
	return t, result, ev.publish(ctx, t)
}

// clipText shortens s to at most n bytes on a rune boundary.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
