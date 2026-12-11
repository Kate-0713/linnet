// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sla

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/calendar"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/sla/sladb"
	"github.com/kate-0713/linnet/internal/tickets"
)

// SLA clocks (ADR 16). Each ticket has a response and a resolution timer
// counting business time from when it was raised. Both pause in the two
// waiting statuses. The first public reply from staff stops the response
// timer; resolving stops both; reopening restarts resolution; closing
// stops everything. Targets come from the ticket's policy, and change with
// it. The minute job (RunDue) raises sla.warning at 80% and sla.breached
// at 100% through the outbox.

// Timer kinds.
const (
	Response   = "response"
	Resolution = "resolution"
)

// Warning is the share of a target at which sla.warning fires.
const Warning = 0.8

// timer is one clock in memory.
type timer struct {
	kind     string
	target   *int64 // minutes
	elapsed  time.Duration
	resumed  *time.Time
	stopped  *time.Time
	due      *time.Time
	warn     *time.Time
	warned   *time.Time
	breached *time.Time
}

func timerFrom(r sladb.SlaTimer) *timer {
	return &timer{
		kind: r.Kind, target: r.TargetMins, elapsed: time.Duration(r.ElapsedMs) * time.Millisecond,
		resumed: r.ResumedAt, stopped: r.StoppedAt, due: r.DueAt, warn: r.WarnAt, warned: r.WarnedAt, breached: r.BreachedAt,
	}
}

func (t *timer) targetDur() time.Duration { return time.Duration(*t.target) * time.Minute }

// at is the business time elapsed by now.
func (t *timer) at(cal *calendar.Calendar, now time.Time) time.Duration {
	if t.resumed == nil {
		return t.elapsed
	}
	return t.elapsed + cal.Elapsed(*t.resumed, now)
}

func (t *timer) pause(cal *calendar.Calendar, now time.Time) {
	if t.resumed != nil {
		t.elapsed = t.at(cal, now)
		t.resumed = nil
	}
}

func (t *timer) resume(now time.Time) {
	if t.resumed == nil && t.stopped == nil {
		t.resumed = &now
	}
}

func (t *timer) stop(cal *calendar.Calendar, now time.Time) {
	t.pause(cal, now)
	if t.stopped == nil {
		t.stopped = &now
	}
}

// deadlines works out when a running timer reaches 80% and 100%.
func (t *timer) deadlines(cal *calendar.Calendar) {
	t.due, t.warn = nil, nil
	if t.resumed == nil || t.target == nil {
		return
	}
	at := func(share float64) *time.Time {
		left := time.Duration(float64(t.targetDur())*share) - t.elapsed
		if left < 0 {
			left = 0
		}
		d, ok := cal.Add(*t.resumed, left)
		if !ok {
			return nil // a calendar with no hours for years: never due
		}
		return &d
	}
	t.due, t.warn = at(1), at(Warning)
}

func waiting(s tickets.Status) bool {
	return s == tickets.StatusWaitingRequester || s == tickets.StatusWaitingThirdParty
}

func done(s tickets.Status) bool { return s == tickets.StatusResolved || s == tickets.StatusClosed }

// calendarFor is the calendar a ticket's clocks count: its policy's, or
// its department's, or round the clock.
func (s *Service) calendarFor(ctx context.Context, dept uuid.UUID, policy *Policy) (*calendar.Calendar, error) {
	if policy != nil && policy.CalendarID != nil {
		c, err := s.GetCalendar(ctx, *policy.CalendarID)
		if err != nil {
			return nil, err
		}
		return c.Build()
	}
	return s.ForDepartment(ctx, dept)
}

func (s *Service) policyFor(ctx context.Context, dept uuid.UUID, id uuid.NullUUID) (*Policy, error) {
	if !id.Valid {
		return nil, nil
	}
	p, err := s.GetPolicy(ctx, dept, id.UUID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// Track implements tickets.SLA: it moves a ticket's clocks for a change,
// inside the change's transaction.
func (s *Service) Track(ctx context.Context, tx *sql.Tx, ch tickets.SLAChange) error {
	q := s.q.WithTx(tx)
	tk, err := q.TimerTicket(ctx, sladb.TimerTicketParams{ID: ch.TicketID, DepartmentID: ch.DepartmentID})
	if err != nil {
		return fmt.Errorf("load ticket: %w", err)
	}
	policy, err := s.policyFor(ctx, ch.DepartmentID, tk.SlaPolicyID)
	if err != nil {
		return err
	}
	cal, err := s.calendarFor(ctx, ch.DepartmentID, policy)
	if err != nil {
		return err
	}
	rows, err := q.TicketTimers(ctx, sladb.TicketTimersParams{TicketID: ch.TicketID, DepartmentID: ch.DepartmentID})
	if err != nil {
		return fmt.Errorf("load timers: %w", err)
	}
	ts := map[string]*timer{}
	for _, r := range rows {
		ts[r.Kind] = timerFrom(r)
	}
	now := ch.At
	for _, kind := range []string{Response, Resolution} {
		if ts[kind] != nil {
			continue
		}
		// New ticket: start now. A ticket from before SLA clocks existed
		// starts from when it was raised (and counts its waits too; it's a
		// one-off).
		start := now
		if !ch.Created && tk.CreatedAt.Before(now) {
			start = tk.CreatedAt
		}
		t := &timer{kind: kind, resumed: &start}
		if !ch.Created && waiting(ch.From) {
			t.pause(cal, now)
		}
		if !ch.Created && done(ch.From) {
			t.stop(cal, now)
		}
		ts[kind] = t
	}

	// Targets follow the policy.
	targets := map[string]*int{}
	if policy != nil {
		targets[Response], targets[Resolution] = policy.ResponseMins, policy.ResolveMins
	}
	for kind, t := range ts {
		var want *int64
		if v := targets[kind]; v != nil {
			n := int64(*v)
			want = &n
		}
		if !sameTarget(t.target, want) {
			t.target = want
			// A breach or warning stands only if the new target is also past.
			el := t.at(cal, now)
			if t.target == nil || el < t.targetDur() {
				t.breached = nil
			}
			if t.target == nil || el < time.Duration(float64(t.targetDur())*Warning) {
				t.warned = nil
			}
		}
	}

	resp, res := ts[Response], ts[Resolution]
	if ch.From != ch.To {
		switch {
		case ch.To == tickets.StatusResolved || ch.To == tickets.StatusClosed:
			resp.stop(cal, now)
			res.stop(cal, now)
		case waiting(ch.To):
			if ch.From == tickets.StatusResolved {
				res.stopped = nil // reopened, then straight to waiting
			}
			resp.pause(cal, now)
			res.pause(cal, now)
		default: // new or open
			if ch.From == tickets.StatusResolved {
				res.stopped = nil // reopened: the resolution clock carries on
			}
			resp.resume(now)
			res.resume(now)
		}
	}
	if ch.PublicStaffReply {
		resp.stop(cal, now)
	}

	for _, kind := range []string{Response, Resolution} {
		t := ts[kind]
		t.deadlines(cal)
		// Stopped past its target before the minute job saw it: the breach
		// is recorded (and announced) now.
		if t.stopped != nil && t.target != nil && t.breached == nil && t.elapsed >= t.targetDur() {
			t.breached = &now
			if err := s.announce(ctx, tx, tk.ID, tk.DepartmentID, t, policy, "sla.breached"); err != nil {
				return err
			}
		}
		if err := q.UpsertTimer(ctx, sladb.UpsertTimerParams{
			TicketID: ch.TicketID, DepartmentID: ch.DepartmentID, Kind: kind, TargetMins: t.target,
			ElapsedMs: t.elapsed.Milliseconds(), ResumedAt: t.resumed, StoppedAt: t.stopped,
			DueAt: t.due, WarnAt: t.warn, WarnedAt: t.warned, BreachedAt: t.breached,
		}); err != nil {
			return fmt.Errorf("save %s timer: %w", kind, err)
		}
	}
	return nil
}

func sameTarget(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// announce publishes an SLA event: internal, like SLA policies.
func (s *Service) announce(ctx context.Context, tx *sql.Tx, ticketID, dept uuid.UUID, t *timer, policy *Policy, typ string) error {
	tk, err := s.q.WithTx(tx).TimerTicket(ctx, sladb.TimerTicketParams{ID: ticketID, DepartmentID: dept})
	if err != nil {
		return fmt.Errorf("load ticket: %w", err)
	}
	ticket := map[string]any{
		"id": tk.ID, "key": fmt.Sprintf("%s-%d", tk.TicketPrefix, tk.Number), "number": tk.Number,
		"title": tk.Title, "status": tk.Status, "priority": tickets.PriorityFromNum(tk.Priority),
		"assignee_id": nil,
	}
	if tk.AssigneeID.Valid {
		ticket["assignee_id"] = tk.AssigneeID.UUID
	}
	tm := map[string]any{"kind": t.kind, "target_mins": t.target, "due_at": t.due, "breached_at": t.breached, "warned_at": t.warned}
	var pol any
	if policy != nil {
		pol = map[string]any{"id": policy.ID, "name": policy.Name}
	}
	_, err = s.outbox.Publish(ctx, tx, dept, typ, outbox.Internal, map[string]any{"ticket": ticket, "timer": tm, "policy": pol})
	return err
}

// RunResult counts what RunDue did.
type RunResult struct {
	Warned, Breached int
}

// RunDue raises warnings and breaches that have come due, each ticket in
// its own transaction.
func (s *Service) RunDue(ctx context.Context) (RunResult, error) {
	now := s.now()
	rows, err := s.q.DueTimers(ctx, now)
	if err != nil {
		return RunResult{}, fmt.Errorf("due timers: %w", err)
	}
	var res RunResult
	seen := map[uuid.UUID]bool{}
	for _, r := range rows {
		if seen[r.TicketID] {
			continue
		}
		seen[r.TicketID] = true
		err := s.db.InTx(ctx, func(tx *sql.Tx) error {
			q := s.q.WithTx(tx)
			tk, err := q.TimerTicket(ctx, sladb.TimerTicketParams{ID: r.TicketID, DepartmentID: r.DepartmentID})
			if err != nil {
				return fmt.Errorf("load ticket: %w", err)
			}
			policy, err := s.policyFor(ctx, r.DepartmentID, tk.SlaPolicyID)
			if err != nil {
				return err
			}
			timers, err := q.TicketTimers(ctx, sladb.TicketTimersParams{TicketID: r.TicketID, DepartmentID: r.DepartmentID})
			if err != nil {
				return err
			}
			for _, row := range timers {
				t := timerFrom(row)
				changed := false
				breaching := t.due != nil && t.breached == nil && !t.due.After(now)
				if t.warn != nil && t.warned == nil && !t.warn.After(now) {
					w := *t.warn
					t.warned, changed = &w, true
					if !breaching { // straight past both: the breach says it all
						if err := s.announce(ctx, tx, r.TicketID, r.DepartmentID, t, policy, "sla.warning"); err != nil {
							return err
						}
						res.Warned++
					}
				}
				if breaching {
					b := *t.due
					t.breached, changed = &b, true
					if err := s.announce(ctx, tx, r.TicketID, r.DepartmentID, t, policy, "sla.breached"); err != nil {
						return err
					}
					res.Breached++
				}
				if changed {
					if err := q.UpsertTimer(ctx, sladb.UpsertTimerParams{
						TicketID: row.TicketID, DepartmentID: row.DepartmentID, Kind: row.Kind, TargetMins: t.target,
						ElapsedMs: t.elapsed.Milliseconds(), ResumedAt: t.resumed, StoppedAt: t.stopped,
						DueAt: t.due, WarnAt: t.warn, WarnedAt: t.warned, BreachedAt: t.breached,
					}); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return res, fmt.Errorf("ticket %s: %w", r.TicketID, err)
		}
	}
	return res, nil
}

// Recompute works out every running timer's deadlines again, for when
// a calendar, a department's calendar or a policy's calendar changed.
func (s *Service) Recompute(ctx context.Context) (int, error) {
	rows, err := s.q.RunningTimers(ctx)
	if err != nil {
		return 0, fmt.Errorf("running timers: %w", err)
	}
	cals := map[[2]uuid.UUID]*calendar.Calendar{}
	n := 0
	err = s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		for _, r := range rows {
			key := [2]uuid.UUID{r.DepartmentID, r.SlaPolicyID.UUID}
			cal := cals[key]
			if cal == nil {
				policy, err := s.policyFor(ctx, r.DepartmentID, r.SlaPolicyID)
				if err != nil {
					return err
				}
				if cal, err = s.calendarFor(ctx, r.DepartmentID, policy); err != nil {
					return err
				}
				cals[key] = cal
			}
			t := timerFrom(sladb.SlaTimer{
				TicketID: r.TicketID, DepartmentID: r.DepartmentID, Kind: r.Kind, TargetMins: r.TargetMins,
				ElapsedMs: r.ElapsedMs, ResumedAt: r.ResumedAt, StoppedAt: r.StoppedAt,
			})
			t.deadlines(cal)
			if sameTime(t.due, r.DueAt) && sameTime(t.warn, r.WarnAt) {
				continue
			}
			if err := q.SetDeadlines(ctx, sladb.SetDeadlinesParams{TicketID: r.TicketID, Kind: r.Kind, DueAt: t.due, WarnAt: t.warn}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// Backfill gives open tickets without timers (raised before SLA clocks
// existed) their clocks, counted from when they were raised.
func (s *Service) Backfill(ctx context.Context) (int, error) {
	rows, err := s.q.OpenTicketsWithoutTimers(ctx)
	if err != nil {
		return 0, fmt.Errorf("tickets without timers: %w", err)
	}
	for _, r := range rows {
		err := s.db.InTx(ctx, func(tx *sql.Tx) error {
			tk, err := s.q.WithTx(tx).TimerTicket(ctx, sladb.TimerTicketParams(r))
			if err != nil {
				return err
			}
			st := tickets.Status(tk.Status)
			return s.Track(ctx, tx, tickets.SLAChange{TicketID: r.ID, DepartmentID: r.DepartmentID, At: s.now(), From: st, To: st})
		})
		if err != nil {
			return 0, fmt.Errorf("backfill %s: %w", r.ID, err)
		}
	}
	return len(rows), nil
}

// Status implements tickets.SLA: the clocks of some tickets as they stand
// now. Callers must only show it to staff.
func (s *Service) Status(ctx context.Context, dept uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]tickets.SLAStatus, error) {
	if len(ids) == 0 {
		return nil, nil // an empty slice would render as NULL
	}
	rows, err := s.q.TimersFor(ctx, sladb.TimersForParams{DepartmentID: dept, TicketIds: ids})
	if err != nil {
		return nil, fmt.Errorf("load timers: %w", err)
	}
	now := s.now()
	cals := map[uuid.UUID]*calendar.Calendar{}
	out := map[uuid.UUID]tickets.SLAStatus{}
	for _, r := range rows {
		cal := cals[r.SlaPolicyID.UUID]
		if cal == nil {
			policy, err := s.policyFor(ctx, dept, r.SlaPolicyID)
			if err != nil {
				return nil, err
			}
			if cal, err = s.calendarFor(ctx, dept, policy); err != nil {
				return nil, err
			}
			cals[r.SlaPolicyID.UUID] = cal
		}
		t := timerFrom(sladb.SlaTimer{
			Kind: r.Kind, TargetMins: r.TargetMins, ElapsedMs: r.ElapsedMs, ResumedAt: r.ResumedAt, StoppedAt: r.StoppedAt,
			DueAt: r.DueAt, WarnAt: r.WarnAt, WarnedAt: r.WarnedAt, BreachedAt: r.BreachedAt,
		})
		st := tickets.SLATimer{Elapsed: t.at(cal, now), DueAt: t.due, StoppedAt: t.stopped, WarnedAt: t.warned, BreachedAt: t.breached}
		if t.target != nil {
			n := int(*t.target)
			st.TargetMins = &n
		}
		switch {
		case t.stopped != nil:
			st.State = tickets.SLAStopped
		case t.resumed != nil:
			st.State = tickets.SLARunning
		default:
			st.State = tickets.SLAPaused
		}
		x := out[r.TicketID]
		if r.Kind == Response {
			x.Response = &st
		} else {
			x.Resolution = &st
		}
		out[r.TicketID] = x
	}
	return out, nil
}

// Run is the SLA job: backfill once, then every minute raise what's due,
// and every quarter of an hour recompute deadlines (so calendar changes
// are picked up even if made elsewhere).
func (s *Service) Run(ctx context.Context, log *slog.Logger) {
	if n, err := s.Backfill(ctx); err != nil {
		log.Warn("sla backfill", "err", err)
	} else if n > 0 {
		log.Info("sla clocks started for existing tickets", "count", n)
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	last := time.Time{}
	for {
		if time.Since(last) >= 15*time.Minute {
			if _, err := s.Recompute(ctx); err != nil && ctx.Err() == nil {
				log.Warn("sla recompute", "err", err)
			}
			last = time.Now()
		}
		res, err := s.RunDue(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.Warn("sla timers", "err", err)
		case res.Warned+res.Breached > 0:
			log.Info("sla timers", "warned", res.Warned, "breached", res.Breached)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
