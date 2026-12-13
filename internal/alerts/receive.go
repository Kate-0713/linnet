// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package alerts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/alerts/alertsdb"
	"github.com/kate-0713/linnet/internal/tickets"
)

// Outcomes of one notification.
const (
	OutcomeCreated     = "created"      // a new ticket
	OutcomeRepeat      = "repeat"       // nothing new: counted on the alert
	OutcomeReopened    = "reopened"     // fired again on a resolved ticket
	OutcomeNoted       = "noted"        // recorded in the ticket's history
	OutcomeResolved    = "resolved"     // recovered, and the ticket resolved
	OutcomeUnknown     = "unknown"      // a recovery for an alert Linnet never saw
	OutcomeRateLimited = "rate_limited" // not opened: too many new tickets
	OutcomeTest        = "test"         // a tool's test request
)

// Result is what happened to one notification.
type Result struct {
	Key       string
	Outcome   string
	TicketKey string
}

// Receive handles a webhook from the source whose token this is. An
// unknown or inactive token is ErrNotFound; a body the format can't read
// is an *ErrPayload. ErrRateLimited comes with the results so far, when
// some alerts couldn't open tickets.
func (s *Service) Receive(ctx context.Context, token string, body []byte) ([]Result, error) {
	if !strings.HasPrefix(token, "lna_") || len(token) > 100 {
		return nil, ErrNotFound
	}
	src, err := s.q.SourceByToken(ctx, hashToken(token))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!src.Active || src.Archived)) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ns, err := Parse(src.Format, body)
	if err != nil {
		var pe *ErrPayload
		if errors.As(err, &pe) {
			s.received(ctx, src.ID, pe.Msg)
		}
		return nil, err
	}
	out := make([]Result, 0, len(ns))
	limited := false
	for _, n := range ns {
		if n.Test {
			out = append(out, Result{Outcome: OutcomeTest})
			continue
		}
		r, err := s.apply(ctx, src, n)
		if err != nil {
			s.received(ctx, src.ID, "Linnet couldn't handle an alert: see the server log")
			return out, err
		}
		limited = limited || r.Outcome == OutcomeRateLimited
		out = append(out, r)
	}
	msg := ""
	if limited {
		msg = fmt.Sprintf("more than %d new tickets in an hour: some alerts weren't opened", MaxOpenedPerHour)
	}
	s.received(ctx, src.ID, msg)
	if limited {
		return out, ErrRateLimited
	}
	return out, nil
}

func (s *Service) received(ctx context.Context, id uuid.UUID, msg string) {
	now := s.now()
	if err := s.q.SetReceived(ctx, alertsdb.SetReceivedParams{ID: id, LastReceivedAt: &now, LastError: clip(msg, 500)}); err != nil {
		slog.Error("alerts: save received", "source", id, "err", err)
	}
}

// apply handles one notification in one transaction:
//
//   - Firing with no alert yet, or its ticket closed: a new ticket.
//   - Firing while already firing: a repeat, only counted.
//   - Firing after recovering: noted on the ticket, which reopens if it
//     was resolved.
//   - Recovering: noted, and the ticket resolved if nobody but the
//     requester has worked on it.
func (s *Service) apply(ctx context.Context, src alertsdb.SourceByTokenRow, n Notification) (Result, error) {
	res := Result{Key: n.Key}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		now := s.now()
		cur, err := q.GetAlert(ctx, alertsdb.GetAlertParams{SourceID: src.ID, AlertKey: n.Key})
		known := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		closed := known && tickets.Status(cur.TicketStatus) == tickets.StatusClosed

		if !n.Recovered && (!known || closed) {
			opened, err := q.OpenedSince(ctx, alertsdb.OpenedSinceParams{SourceID: src.ID, Since: now.Add(-time.Hour)})
			if err != nil {
				return err
			}
			if opened >= MaxOpenedPerHour {
				res.Outcome = OutcomeRateLimited
				return nil
			}
			t, err := s.tickets.CreateAlert(ctx, tx, tickets.AlertInput{
				DepartmentID: src.DepartmentID, Requester: src.RequesterID, Title: n.Title,
				Description: description(n, src.Name), Impact: tickets.LevelFromNum(src.Impact),
				Urgency: tickets.LevelFromNum(src.Urgency), Source: src.Name, Key: n.Key,
			})
			if err != nil {
				return err
			}
			res.Outcome, res.TicketKey = OutcomeCreated, t.Key
			return q.UpsertAlert(ctx, alertsdb.UpsertAlertParams{
				ID: uuid.Must(uuid.NewV7()), SourceID: src.ID, DepartmentID: src.DepartmentID,
				AlertKey: n.Key, TicketID: t.ID, Now: now,
			})
		}
		switch {
		case !known:
			res.Outcome = OutcomeUnknown
			return nil
		case closed:
			// Recovered after the ticket was closed: nothing to change.
			res.Outcome = OutcomeRepeat
			return q.SetAlertState(ctx, alertsdb.SetAlertStateParams{ID: cur.ID, State: "resolved", Now: now})
		case (cur.State == "firing") == !n.Recovered:
			res.Outcome = OutcomeRepeat
			return q.SetAlertState(ctx, alertsdb.SetAlertStateParams{ID: cur.ID, State: cur.State, Now: now})
		}
		t, result, err := s.tickets.ApplyAlert(ctx, tx, src.DepartmentID, cur.TicketID, tickets.AlertChange{
			Recovered: n.Recovered, Source: src.Name, Message: n.Message, Resolve: true,
		})
		if err != nil {
			return err
		}
		res.TicketKey = t.Key
		switch result {
		case tickets.AlertResolved:
			res.Outcome = OutcomeResolved
		case tickets.AlertReopened:
			res.Outcome = OutcomeReopened
		default:
			res.Outcome = OutcomeNoted
		}
		state := "firing"
		if n.Recovered {
			state = "resolved"
		}
		return q.SetAlertState(ctx, alertsdb.SetAlertStateParams{ID: cur.ID, State: state, Now: now})
	})
	return res, err
}

// description is the new ticket's text: what the tool said, and where it
// came from. Rendered as Markdown through the usual sanitiser.
func description(n Notification, source string) string {
	var b strings.Builder
	if n.Message != "" {
		b.WriteString(n.Message + "\n\n")
	}
	fmt.Fprintf(&b, "_Opened by the alert source %s (alert key %s)._", escapeMD(source), "`"+strings.ReplaceAll(n.Key, "`", "'")+"`")
	return b.String()
}

func escapeMD(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`)
	return r.Replace(s)
}
