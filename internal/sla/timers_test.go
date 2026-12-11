// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sla_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/tickets"
)

var london = func() *time.Location {
	l, err := time.LoadLocation("Europe/London")
	if err != nil {
		panic(err)
	}
	return l
}()

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, london)
	if err != nil {
		panic(err)
	}
	return t
}

func mins(n int) tickets.Field[int] { return tickets.Field[int]{Set: true, Value: ptr(n)} }

// clocks returns the ticket's clocks as staff see them.
func (w *world) clocks(number int64) (resp, res *tickets.SLATimer) {
	w.t.Helper()
	tk, err := w.tickets.Get(ctx, w.as(w.tech), number)
	if err != nil || tk.SLA == nil {
		w.t.Fatalf("Get = %+v, %v", tk.SLA, err)
	}
	return tk.SLA.Response, tk.SLA.Resolution
}

func (w *world) run(want sla.RunResult) {
	w.t.Helper()
	got, err := w.svc.RunDue(ctx)
	if err != nil || got != want {
		w.t.Fatalf("RunDue = %+v, %v; want %+v", got, err, want)
	}
}

func (w *world) outboxTypes(ticket uuid.UUID) []string {
	w.t.Helper()
	rows, err := w.db.QueryContext(ctx, `SELECT type || ':' || visibility FROM outbox_events
		WHERE type LIKE 'sla.%' AND payload->>'$.data.ticket.id' = ? ORDER BY id`, ticket.String())
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func eq(t *testing.T, what string, got, want time.Duration) {
	t.Helper()
	if got.Round(time.Second) != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func dueIs(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()
	if got == nil || !got.Equal(want) {
		t.Errorf("%s due = %v, want %v", what, got, want)
	}
}

func TestTimerLifecycle(t *testing.T) {
	t.Parallel()
	w := newWorld(t) // round the clock: no calendar
	tech, req := w.as(w.tech), w.as(w.req)
	w.policy("Default", sla.PolicyInput{ResponseMins: mins(60), ResolveMins: mins(240)})
	t0 := at("2026-12-14 09:00")
	w.clock.Set(t0)

	tk, err := w.tickets.Create(ctx, req, tickets.CreateInput{Title: "VPN down"})
	if err != nil {
		t.Fatal(err)
	}
	resp, res := w.clocks(tk.Number)
	if resp.State != tickets.SLARunning || *resp.TargetMins != 60 || *res.TargetMins != 240 {
		t.Fatalf("on creation: %+v / %+v", resp, res)
	}
	dueIs(t, "response", resp.DueAt, t0.Add(time.Hour))
	dueIs(t, "resolution", res.DueAt, t0.Add(4*time.Hour))

	// Waiting on the requester pauses both clocks.
	w.clock.Add(30 * time.Minute)
	if _, err := w.tickets.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusWaitingRequester)}); err != nil {
		t.Fatal(err)
	}
	resp, _ = w.clocks(tk.Number)
	if resp.State != tickets.SLAPaused || resp.DueAt != nil {
		t.Errorf("waiting: %+v", resp)
	}
	w.clock.Add(2 * time.Hour)
	resp, _ = w.clocks(tk.Number)
	eq(t, "paused response elapsed", resp.Elapsed, 30*time.Minute)

	// The requester's reply reopens it and the clocks carry on.
	if _, _, err := w.tickets.AddMessage(ctx, req, tk.Number, tickets.MessageInput{Body: "still down"}); err != nil {
		t.Fatal(err)
	}
	resp, _ = w.clocks(tk.Number)
	if resp.State != tickets.SLARunning {
		t.Errorf("after the reply: %s", resp.State)
	}
	dueIs(t, "response", resp.DueAt, w.clock.Now().Add(30*time.Minute))

	// An internal note doesn't count as a response; a public reply does.
	w.clock.Add(5 * time.Minute)
	if _, _, err := w.tickets.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "checking", Visibility: tickets.Internal}); err != nil {
		t.Fatal(err)
	}
	if resp, _ = w.clocks(tk.Number); resp.State != tickets.SLARunning {
		t.Errorf("an internal note stopped the response clock")
	}
	w.clock.Add(5 * time.Minute)
	if _, _, err := w.tickets.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "On it"}); err != nil {
		t.Fatal(err)
	}
	resp, res = w.clocks(tk.Number)
	if resp.State != tickets.SLAStopped || resp.BreachedAt != nil || res.State != tickets.SLARunning {
		t.Errorf("after the public reply: %+v / %+v", resp, res)
	}
	eq(t, "response elapsed", resp.Elapsed, 40*time.Minute)

	// Resolution: 40m so far; warning at 192m, breach at 240m.
	w.run(sla.RunResult{})
	w.clock.Add(151 * time.Minute)
	w.run(sla.RunResult{})
	w.clock.Add(time.Minute)
	w.run(sla.RunResult{Warned: 1})
	w.run(sla.RunResult{}) // once
	w.clock.Add(48 * time.Minute)
	w.run(sla.RunResult{Breached: 1})
	_, res = w.clocks(tk.Number)
	if res.BreachedAt == nil || !res.BreachedAt.Equal(w.clock.Now()) {
		t.Errorf("breached at %v, want %v", res.BreachedAt, w.clock.Now())
	}

	// Resolving stops it; the requester reopening it restarts resolution.
	if _, err := w.tickets.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
		t.Fatal(err)
	}
	_, res = w.clocks(tk.Number)
	if res.State != tickets.SLAStopped {
		t.Errorf("resolved: %s", res.State)
	}
	w.clock.Add(time.Hour)
	if _, _, err := w.tickets.AddMessage(ctx, req, tk.Number, tickets.MessageInput{Body: "back again"}); err != nil {
		t.Fatal(err)
	}
	resp, res = w.clocks(tk.Number)
	if res.State != tickets.SLARunning || res.BreachedAt == nil || resp.State != tickets.SLAStopped {
		t.Errorf("reopened: %+v / %+v", resp, res)
	}
	eq(t, "resolution elapsed", res.Elapsed, 240*time.Minute)
	w.run(sla.RunResult{}) // already breached: not again

	if got := w.outboxTypes(tk.ID); len(got) != 2 || got[0] != "sla.warning:internal" || got[1] != "sla.breached:internal" {
		t.Errorf("outbox = %v", got)
	}

	t.Run("requesters don't see clocks", func(t *testing.T) {
		got, _ := w.tickets.Get(ctx, req, tk.Number)
		if got.SLA != nil {
			t.Errorf("requester sees %+v", got.SLA)
		}
		if _, _, err := w.tickets.List(ctx, req, tickets.Filter{SLA: tickets.SLABreached, Limit: 10}); err == nil {
			t.Error("requester filtered by SLA")
		}
	})

	t.Run("filters", func(t *testing.T) {
		other, err := w.tickets.Create(ctx, req, tickets.CreateInput{Title: "printer"})
		if err != nil {
			t.Fatal(err)
		}
		count := func(f string) []string {
			got, _, err := w.tickets.List(ctx, tech, tickets.Filter{SLA: f, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, x := range got {
				keys = append(keys, x.Key)
			}
			return keys
		}
		if got := count(tickets.SLABreached); len(got) != 1 || got[0] != tk.Key {
			t.Errorf("sla:breached = %v", got)
		}
		w.clock.Add(49 * time.Minute) // other's response: 49 of 60 minutes
		w.run(sla.RunResult{Warned: 1})
		if got := count(tickets.SLAAtRisk); len(got) != 1 || got[0] != other.Key {
			t.Errorf("sla:at_risk = %v", got)
		}
	})
}

func TestBreachAtStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tech := w.as(w.tech)
	w.policy("Default", sla.PolicyInput{ResponseMins: mins(30)})
	w.clock.Set(at("2026-12-14 09:00"))
	tk, err := w.tickets.Create(ctx, tech, tickets.CreateInput{Title: "x", Requester: &w.req})
	if err != nil {
		t.Fatal(err)
	}
	// Answered late, before the job ran.
	w.clock.Add(45 * time.Minute)
	if _, _, err := w.tickets.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "sorry"}); err != nil {
		t.Fatal(err)
	}
	resp, res := w.clocks(tk.Number)
	if resp.BreachedAt == nil || resp.State != tickets.SLAStopped {
		t.Errorf("late reply: %+v", resp)
	}
	if res.TargetMins != nil || res.DueAt != nil {
		t.Errorf("no resolution target, but %+v", res)
	}
	w.run(sla.RunResult{})
	if got := w.outboxTypes(tk.ID); len(got) != 1 || got[0] != "sla.breached:internal" {
		t.Errorf("outbox = %v", got)
	}
}

func TestTriageChangesTargets(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tech := w.as(w.tech)
	w.policy("Critical", sla.PolicyInput{Priorities: &[]tickets.Priority{tickets.PriorityCritical}, ResponseMins: mins(15)})
	w.policy("Default", sla.PolicyInput{ResponseMins: mins(120)})
	t0 := at("2026-12-14 09:00")
	w.clock.Set(t0)
	tk, err := w.tickets.Create(ctx, tech, tickets.CreateInput{Title: "x", Requester: &w.req})
	if err != nil {
		t.Fatal(err)
	}
	// 20 minutes in, it turns out to be critical: already past 15 minutes,
	// counted from when it was raised.
	w.clock.Add(20 * time.Minute)
	if _, err := w.tickets.Update(ctx, tech, tk.Number, tickets.Patch{Priority: ptr(tickets.PriorityCritical)}); err != nil {
		t.Fatal(err)
	}
	resp, _ := w.clocks(tk.Number)
	dueIs(t, "response", resp.DueAt, t0.Add(15*time.Minute))
	w.run(sla.RunResult{Breached: 1}) // straight past the warning too: one event
	// Back to normal: the stricter target no longer applies, nor its breach.
	if _, err := w.tickets.Update(ctx, tech, tk.Number, tickets.Patch{ResetPriority: true}); err != nil {
		t.Fatal(err)
	}
	resp, _ = w.clocks(tk.Number)
	if resp.BreachedAt != nil || *resp.TargetMins != 120 {
		t.Errorf("after de-escalating: %+v", resp)
	}
	dueIs(t, "response", resp.DueAt, t0.Add(2*time.Hour))
}

func TestBusinessHoursClocks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tech := w.as(w.tech)
	w.policy("Default", sla.PolicyInput{ResponseMins: mins(60)})
	w.clock.Set(at("2026-12-18 17:00")) // a Friday
	tk, err := w.tickets.Create(ctx, tech, tickets.CreateInput{Title: "x", Requester: &w.req})
	if err != nil {
		t.Fatal(err)
	}
	resp, _ := w.clocks(tk.Number)
	dueIs(t, "round the clock", resp.DueAt, at("2026-12-18 18:00"))

	// The department moves to office hours: Mon–Fri 09:00–17:30.
	cal, err := w.svc.CreateCalendar(ctx, w.actor, sla.CalendarInput{Name: ptr("Office"), Timezone: ptr("Europe/London"), Hours: weekdays(540, 1050)})
	if err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE departments SET business_calendar_id = ? WHERE id = ?`, cal.ID, w.it)
	if _, err := w.svc.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	// Running since 17:00 Friday: 30 minutes on Friday, 30 on Monday. (The
	// clock started under round-the-clock hours; it recounts on the new.)
	resp, _ = w.clocks(tk.Number)
	dueIs(t, "office hours", resp.DueAt, at("2026-12-21 09:30"))
	w.clock.Set(at("2026-12-20 23:00"))
	w.run(sla.RunResult{}) // the weekend doesn't count
	w.clock.Set(at("2026-12-21 09:30"))
	w.run(sla.RunResult{Breached: 1})
}

func TestBackfill(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.policy("Default", sla.PolicyInput{ResponseMins: mins(60)})
	// A ticket raised before SLA clocks existed.
	plain := tickets.NewService(w.db, rbac.NewStore(w.db), w.clock.Now)
	tk, err := plain.Create(ctx, w.as(w.req), tickets.CreateInput{Title: "old"})
	if err != nil {
		t.Fatal(err)
	}
	w.clock.Set(time.Now().Add(time.Hour))
	if n, err := w.svc.Backfill(ctx); err != nil || n != 1 {
		t.Fatalf("Backfill = %d, %v", n, err)
	}
	resp, res := w.clocks(tk.Number)
	if resp.State != tickets.SLARunning || res.State != tickets.SLARunning || resp.Elapsed < time.Hour {
		t.Errorf("backfilled: %+v / %+v", resp, res)
	}
	if n, _ := w.svc.Backfill(ctx); n != 0 {
		t.Errorf("second backfill did %d", n)
	}
}
