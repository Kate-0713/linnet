// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package recurring_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

var london, _ = time.LoadLocation("Europe/London")

func at(s string) time.Time {
	t, err := time.ParseInLocation(recurring.LocalLayout, s, london)
	if err != nil {
		panic(err)
	}
	return t
}

// world: IT (admin, tech, req) and Facilities (facTech).
type world struct {
	t                         *testing.T
	pool                      *store.DB
	clock                     *clock
	svc                       *recurring.Service
	tickets                   *tickets.Service
	rbac                      *rbac.Store
	it, fac                   uuid.UUID
	admin, tech, req, facTech uuid.UUID
	actor                     audit.Actor
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pool := storetest.New(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: at("2026-12-07T12:00")} // a Monday
	ts := tickets.NewService(pool, store, c.Now)
	w := &world{t: t, pool: pool, clock: c, rbac: store, tickets: ts,
		svc: recurring.NewService(pool, ts, store, c.Now, log)}
	w.svc.SetDefaultTimezone(func(context.Context) (*time.Location, error) { return london, nil })
	w.it, w.fac = w.dept("it", "IT"), w.dept("facilities", "FAC")
	w.admin = w.user("admin", w.it, rbac.RoleDepartmentAdmin)
	w.tech = w.user("tech", w.it, rbac.RoleTechnician)
	w.req = w.user("req", w.it, rbac.RoleRequester)
	w.facTech = w.user("factech", w.fac, rbac.RoleTechnician)
	w.actor = audit.Actor{UserID: w.admin, Username: "admin"}
	return w
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.ExecContext(context.Background(), sql, args...); err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
}

func (w *world) dept(slug, prefix string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, ?2, ?2, ?3)`, id, slug, prefix)
	return id
}

func (w *world) user(name string, dept uuid.UUID, role string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?1, ?2, ?2)`, id, name)
	w.exec(`INSERT INTO memberships (user_id, department_id, role_id) SELECT ?1, ?2, id FROM roles WHERE key = ?3`, id, dept, role)
	return id
}

func (w *world) category(dept uuid.UUID, name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO categories (id, department_id, name) VALUES (?1, ?2, ?3)`, id, dept, name)
	return id
}

func ptr[T any](v T) *T { return &v }

func set[T any](v T) tickets.Field[T] { return tickets.Field[T]{Set: true, Value: &v} }

func (w *world) template(name string, p recurring.TemplatePatch) recurring.Template {
	w.t.Helper()
	p.Name = &name
	if p.Title == nil {
		p.Title = ptr("Check backups")
	}
	tpl, err := w.svc.CreateTemplate(context.Background(), w.actor, w.it, p, true)
	if err != nil {
		w.t.Fatalf("CreateTemplate: %v", err)
	}
	return tpl
}

func (w *world) schedule(tpl uuid.UUID, rule, start string, mod func(*recurring.SchedulePatch)) recurring.Schedule {
	w.t.Helper()
	p := recurring.SchedulePatch{Template: &tpl, Rule: &rule, StartsAt: &start}
	if mod != nil {
		mod(&p)
	}
	s, err := w.svc.CreateSchedule(context.Background(), w.actor, w.it, p)
	if err != nil {
		w.t.Fatalf("CreateSchedule: %v", err)
	}
	return s
}

func (w *world) run(want recurring.RunResult) {
	w.t.Helper()
	got, err := w.svc.RunDue(context.Background())
	if err != nil || got != want {
		w.t.Fatalf("RunDue = %+v, %v; want %+v", got, err, want)
	}
}

// raised lists the tickets a schedule has raised, oldest first.
func (w *world) raised(schedule uuid.UUID) []tickets.Ticket {
	w.t.Helper()
	all, _, err := w.tickets.List(context.Background(), tickets.Caller{UserID: w.admin, DepartmentID: w.it, Perms: w.perms(w.admin)},
		tickets.Filter{Sort: "oldest", Limit: 200})
	if err != nil {
		w.t.Fatal(err)
	}
	var out []tickets.Ticket
	for _, t := range all {
		if t.ScheduleID != nil && *t.ScheduleID == schedule {
			out = append(out, t)
		}
	}
	return out
}

func (w *world) perms(user uuid.UUID) rbac.Set {
	p, err := w.rbac.PermissionsFor(context.Background(), user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) createdEvent(number int64) map[string]any {
	w.t.Helper()
	evs, err := w.tickets.Events(context.Background(), tickets.Caller{UserID: w.admin, DepartmentID: w.it, Perms: w.perms(w.admin)}, number)
	if err != nil || len(evs) == 0 || evs[0].Type != tickets.EventCreated {
		w.t.Fatalf("events = %v, %v", evs, err)
	}
	if evs[0].Actor != nil {
		w.t.Errorf("created by %v, want the system", evs[0].Actor)
	}
	return evs[0].After
}

func fieldErr(t *testing.T, err error, field string) {
	t.Helper()
	var fe validate.FieldErrors
	if !errors.As(err, &fe) || fe[field] == "" {
		t.Errorf("err = %v, want a %s field error", err, field)
	}
}

func TestTemplateValidation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	itCat, facCat := w.category(w.it, "Hardware"), w.category(w.fac, "Doors")
	archived := w.category(w.it, "Old")
	w.exec(`UPDATE categories SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?1`, archived)
	w.template("Backups", recurring.TemplatePatch{})

	tests := []struct {
		name  string
		p     recurring.TemplatePatch
		field string
	}{
		{"blank name", recurring.TemplatePatch{Name: ptr(" "), Title: ptr("x")}, "name"},
		{"duplicate name, any case", recurring.TemplatePatch{Name: ptr("BACKUPS"), Title: ptr("x")}, "name"},
		{"no title", recurring.TemplatePatch{Name: ptr("a")}, "title"},
		{"bad impact", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Impact: ptr(tickets.Level("huge"))}, "impact"},
		{"bad priority", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Priority: set(tickets.Priority("asap"))}, "priority"},
		{"due too soon", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), DueAfterHours: set(int64(0))}, "due_after_hours"},
		{"another department's category", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Category: set(facCat)}, "category_id"},
		{"archived category", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Category: set(archived)}, "category_id"},
		{"requester as assignee", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Assignee: set(w.req)}, "assignee_id"},
		{"assignee from another department", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Assignee: set(w.facTech)}, "assignee_id"},
		{"requester from another department", recurring.TemplatePatch{Name: ptr("a"), Title: ptr("x"), Requester: ptr(w.facTech)}, "requester_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := w.svc.CreateTemplate(ctx, w.actor, w.it, tt.p, true)
			fieldErr(t, err, tt.field)
		})
	}

	full := w.template("Monthly patching", recurring.TemplatePatch{
		Title: ptr("Patch servers"), Description: ptr("Run the patch checklist"),
		Impact: ptr(tickets.LevelHigh), Urgency: ptr(tickets.LevelLow), Priority: set(tickets.PriorityCritical),
		Category: set(itCat), Assignee: set(w.tech), Requester: ptr(w.req), DueAfterHours: set(int64(48)),
	})
	if full.RequesterID != w.req || *full.AssigneeID != w.tech || *full.Priority != tickets.PriorityCritical || *full.DueAfterHours != 48 {
		t.Errorf("template = %+v", full)
	}
	// Requester defaults to whoever made it.
	if tpl := w.template("Defaults", recurring.TemplatePatch{}); tpl.RequesterID != w.admin || tpl.Impact != tickets.LevelMedium {
		t.Errorf("defaults = %+v", tpl)
	}
	// Clearing nullable fields.
	upd, err := w.svc.UpdateTemplate(ctx, w.actor, w.it, full.ID, recurring.TemplatePatch{
		Priority: tickets.Field[tickets.Priority]{Set: true}, Assignee: tickets.Field[uuid.UUID]{Set: true},
	}, true)
	if err != nil || upd.Priority != nil || upd.AssigneeID != nil || upd.Title != "Patch servers" {
		t.Errorf("update = %+v, %v", upd, err)
	}

	t.Run("departments are isolated", func(t *testing.T) {
		if _, err := w.svc.GetTemplate(ctx, w.fac, full.ID, true); !errors.Is(err, recurring.ErrNotFound) {
			t.Errorf("get from other department: %v", err)
		}
		if _, err := w.svc.UpdateTemplate(ctx, w.actor, w.fac, full.ID, recurring.TemplatePatch{Title: ptr("x")}, true); !errors.Is(err, recurring.ErrNotFound) {
			t.Errorf("update from other department: %v", err)
		}
		if err := w.svc.DeleteTemplate(ctx, w.actor, w.fac, full.ID); !errors.Is(err, recurring.ErrNotFound) {
			t.Errorf("delete from other department: %v", err)
		}
		if ts, _ := w.svc.Templates(ctx, w.fac, true); len(ts) != 0 {
			t.Errorf("Facilities lists %d templates", len(ts))
		}
		_, err := w.svc.CreateSchedule(ctx, w.actor, w.fac, recurring.SchedulePatch{
			Template: &full.ID, Rule: ptr("FREQ=DAILY"), StartsAt: ptr("2026-12-08T09:00"),
		})
		fieldErr(t, err, "template_id")
	})

	var n int
	_ = w.pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'recurring.template_%'`).Scan(&n)
	if n != 4 {
		t.Errorf("audit entries = %d, want 4", n)
	}
}

func TestScheduleValidation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tpl := w.template("Backups", recurring.TemplatePatch{})

	tests := []struct {
		name  string
		p     recurring.SchedulePatch
		field string
	}{
		{"no template", recurring.SchedulePatch{Rule: ptr("FREQ=DAILY"), StartsAt: ptr("2026-12-08T09:00")}, "template_id"},
		{"no rule", recurring.SchedulePatch{Template: &tpl.ID, StartsAt: ptr("2026-12-08T09:00")}, "rrule"},
		{"no start", recurring.SchedulePatch{Template: &tpl.ID, Rule: ptr("FREQ=DAILY")}, "starts_at"},
		{"bad rule", recurring.SchedulePatch{Template: &tpl.ID, Rule: ptr("FREQ=OFTEN"), StartsAt: ptr("2026-12-08T09:00")}, "rrule"},
		{"too often", recurring.SchedulePatch{Template: &tpl.ID, Rule: ptr("FREQ=MINUTELY"), StartsAt: ptr("2026-12-08T09:00")}, "rrule"},
		{"bad zone", recurring.SchedulePatch{Template: &tpl.ID, Rule: ptr("FREQ=DAILY"), StartsAt: ptr("2026-12-08T09:00"), Timezone: ptr("Mars/Olympus")}, "timezone"},
		{"start with offset", recurring.SchedulePatch{Template: &tpl.ID, Rule: ptr("FREQ=DAILY"), StartsAt: ptr("2026-12-08T09:00Z")}, "starts_at"},
		{"already finished", recurring.SchedulePatch{Template: &tpl.ID, Rule: ptr("FREQ=DAILY;COUNT=2"), StartsAt: ptr("2026-01-01T09:00")}, "rrule"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := w.svc.CreateSchedule(ctx, w.actor, w.it, tt.p)
			fieldErr(t, err, tt.field)
		})
	}

	// Second Wednesday 09:00, started in January: the first run is the next
	// one after now (Mon 7 Dec 12:00), not a catch-up of January's.
	s := w.schedule(tpl.ID, "FREQ=MONTHLY;BYDAY=2WE", "2026-01-01T09:00", nil)
	if s.Timezone != "Europe/London" || !s.NextRunAt.Equal(at("2026-12-09T09:00")) || len(s.Upcoming) != recurring.UpcomingCount {
		t.Fatalf("schedule = %+v", s)
	}
	if !s.Upcoming[1].Equal(at("2027-01-13T09:00")) || s.StartsAt.Format(recurring.LocalLayout) != "2026-01-01T09:00" {
		t.Errorf("upcoming = %v, starts %v", s.Upcoming, s.StartsAt)
	}

	t.Run("changing the zone keeps the wall-clock start", func(t *testing.T) {
		u, err := w.svc.UpdateSchedule(ctx, w.actor, w.it, s.ID, recurring.SchedulePatch{Timezone: ptr("America/New_York")})
		if err != nil {
			t.Fatal(err)
		}
		ny, _ := time.LoadLocation("America/New_York")
		if u.StartsAt.Format(recurring.LocalLayout) != "2026-01-01T09:00" || !u.NextRunAt.Equal(time.Date(2026, 12, 9, 9, 0, 0, 0, ny)) {
			t.Errorf("after zone change: starts %v, next %v", u.StartsAt, u.NextRunAt)
		}
	})

	t.Run("preview", func(t *testing.T) {
		got, err := w.svc.Preview(ctx, "FREQ=WEEKLY;BYDAY=FR", "", "2026-12-01T16:30")
		if err != nil || len(got) != recurring.UpcomingCount || !got[0].Equal(at("2026-12-11T16:30")) {
			t.Errorf("preview = %v, %v", got, err)
		}
		_, err = w.svc.Preview(ctx, "nonsense", "", "2026-12-01T16:30")
		fieldErr(t, err, "rrule")
	})

	t.Run("a used template can't be deleted", func(t *testing.T) {
		if err := w.svc.DeleteTemplate(ctx, w.actor, w.it, tpl.ID); !errors.Is(err, recurring.ErrInUse) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestRunDue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	cat := w.category(w.it, "Servers")
	tpl := w.template("Backups", recurring.TemplatePatch{
		Title: ptr("Check backups"), Description: ptr("See the runbook"), Impact: ptr(tickets.LevelHigh),
		Category: set(cat), Assignee: set(w.tech), Requester: ptr(w.req), DueAfterHours: set(int64(24)),
	})
	s := w.schedule(tpl.ID, "FREQ=DAILY", "2026-12-01T09:00", nil)

	w.clock.Set(at("2026-12-08T08:59"))
	w.run(recurring.RunResult{})

	w.clock.Set(at("2026-12-08T09:00").Add(30 * time.Second))
	w.run(recurring.RunResult{Created: 1})
	w.run(recurring.RunResult{}) // not twice

	got := w.raised(s.ID)
	if len(got) != 1 {
		t.Fatalf("raised %d tickets", len(got))
	}
	tk := got[0]
	switch {
	case tk.Title != "Check backups" || tk.DescriptionMD != "See the runbook":
		t.Errorf("text = %q / %q", tk.Title, tk.DescriptionMD)
	case tk.Requester.ID != w.req || tk.Assignee == nil || tk.Assignee.ID != w.tech || tk.Status != tickets.StatusOpen:
		t.Errorf("people/status = %+v", tk)
	case tk.Category == nil || tk.Category.ID != cat || tk.Priority != tickets.PriorityHigh:
		t.Errorf("category/priority = %+v", tk)
	case tk.DueAt == nil || !tk.DueAt.Equal(w.clock.Now().Add(24*time.Hour)):
		t.Errorf("due = %v", tk.DueAt)
	case tk.TemplateID == nil || *tk.TemplateID != tpl.ID || tk.CatchUp:
		t.Errorf("link = %v catch-up %v", tk.TemplateID, tk.CatchUp)
	}
	if ev := w.createdEvent(tk.Number); ev["scheduled_for"] != at("2026-12-08T09:00").UTC().Format(time.RFC3339) || ev["catch_up"] != nil {
		t.Errorf("created event = %v", ev)
	}
	// Raised by the system, so the outbox events have no actor.
	var types string
	var withActor int
	if err := w.pool.QueryRowContext(ctx, `SELECT group_concat(type, ' ' ORDER BY id), count(*) FILTER (WHERE payload->'$.data.actor' <> 'null')
		FROM outbox_events WHERE payload->>'$.data.ticket.id' = ?`, tk.ID.String()).Scan(&types, &withActor); err != nil {
		t.Fatal(err)
	}
	if types != "ticket.created ticket.assigned" || withActor != 0 {
		t.Errorf("outbox = %q, %d with an actor", types, withActor)
	}
	cur, _ := w.svc.GetSchedule(ctx, w.it, s.ID)
	if !cur.NextRunAt.Equal(at("2026-12-09T09:00")) || cur.LastResult != "created" || *cur.LastTicketNumber != tk.Number {
		t.Errorf("after run: %+v", cur)
	}

	t.Run("missed runs raise one catch-up ticket", func(t *testing.T) {
		// Down from before Wednesday's run until Saturday afternoon: Wed,
		// Thu, Fri and Sat were all missed.
		w.clock.Set(at("2026-12-12T15:00"))
		w.run(recurring.RunResult{Created: 1})
		got := w.raised(s.ID)
		if len(got) != 2 || !got[1].CatchUp {
			t.Fatalf("raised = %d, catch-up %v", len(got), got[len(got)-1].CatchUp)
		}
		ev := w.createdEvent(got[1].Number)
		if ev["catch_up"] != true || ev["missed_runs"] != float64(4) || ev["scheduled_for"] != at("2026-12-12T09:00").UTC().Format(time.RFC3339) {
			t.Errorf("created event = %v", ev)
		}
		cur, _ := w.svc.GetSchedule(ctx, w.it, s.ID)
		if !cur.NextRunAt.Equal(at("2026-12-13T09:00")) {
			t.Errorf("next = %v", cur.NextRunAt)
		}
	})

	t.Run("a late single run is flagged too", func(t *testing.T) {
		w.clock.Set(at("2026-12-13T09:45"))
		w.run(recurring.RunResult{Created: 1})
		got := w.raised(s.ID)
		if last := got[len(got)-1]; !last.CatchUp {
			t.Error("45 minutes late but not flagged")
		}
	})
}

func TestSkipIfOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tpl := w.template("Weekly", recurring.TemplatePatch{Assignee: set(w.tech)})
	s := w.schedule(tpl.ID, "FREQ=WEEKLY", "2026-12-08T09:00", func(p *recurring.SchedulePatch) { p.SkipIfOpen = ptr(true) })

	w.clock.Set(at("2026-12-08T09:00"))
	w.run(recurring.RunResult{Created: 1})
	w.clock.Set(at("2026-12-15T09:00"))
	w.run(recurring.RunResult{Skipped: 1})
	cur, _ := w.svc.GetSchedule(ctx, w.it, s.ID)
	if cur.LastResult != "skipped" || cur.LastTicketNumber == nil || !cur.NextRunAt.Equal(at("2026-12-22T09:00")) {
		t.Errorf("after skip: %+v", cur)
	}

	// Resolved counts as done.
	first := w.raised(s.ID)[0]
	tech := tickets.Caller{UserID: w.tech, DepartmentID: w.it, Perms: w.perms(w.tech)}
	if _, err := w.tickets.Update(ctx, tech, first.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
		t.Fatal(err)
	}
	w.clock.Set(at("2026-12-22T09:00"))
	w.run(recurring.RunResult{Created: 1})
}

func TestScheduleLifecycle(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tpl := w.template("Twice", recurring.TemplatePatch{Assignee: set(w.tech)})

	t.Run("a rule that runs out deactivates", func(t *testing.T) {
		s := w.schedule(tpl.ID, "FREQ=DAILY;COUNT=2", "2026-12-08T09:00", nil)
		w.clock.Set(at("2026-12-08T09:00"))
		w.run(recurring.RunResult{Created: 1})
		w.clock.Set(at("2026-12-09T09:00"))
		w.run(recurring.RunResult{Created: 1})
		cur, _ := w.svc.GetSchedule(ctx, w.it, s.ID)
		if cur.Active || cur.NextRunAt != nil || len(cur.Upcoming) != 0 {
			t.Errorf("finished schedule = %+v", cur)
		}
		// Turning it back on with nothing left to run is refused.
		_, err := w.svc.UpdateSchedule(ctx, w.actor, w.it, s.ID, recurring.SchedulePatch{Active: ptr(true)})
		fieldErr(t, err, "rrule")
	})

	t.Run("a stale assignee is dropped, not fatal", func(t *testing.T) {
		s := w.schedule(tpl.ID, "FREQ=DAILY", "2026-12-10T09:00", nil)
		w.exec(`DELETE FROM memberships WHERE user_id = ?1`, w.tech)
		t.Cleanup(func() {
			w.exec(`INSERT INTO memberships (user_id, department_id, role_id) SELECT ?1, ?2, id FROM roles WHERE key = 'technician'`, w.tech, w.it)
		})
		w.clock.Set(at("2026-12-10T09:00"))
		w.run(recurring.RunResult{Created: 1})
		tk := w.raised(s.ID)[0]
		if tk.Assignee != nil || tk.Status != tickets.StatusNew {
			t.Errorf("ticket = %+v", tk)
		}
		if ev := w.createdEvent(tk.Number); len(ev["dropped"].([]any)) != 1 {
			t.Errorf("created event = %v", ev)
		}
		_ = w.svc.DeleteSchedule(ctx, w.actor, w.it, s.ID)
	})

	t.Run("paused schedules don't catch up when resumed", func(t *testing.T) {
		s := w.schedule(tpl.ID, "FREQ=DAILY", "2026-12-11T09:00", func(p *recurring.SchedulePatch) { p.Active = ptr(false) })
		if s.NextRunAt != nil {
			t.Fatalf("paused schedule has a next run: %v", s.NextRunAt)
		}
		w.clock.Set(at("2026-12-14T12:00"))
		w.run(recurring.RunResult{})
		u, err := w.svc.UpdateSchedule(ctx, w.actor, w.it, s.ID, recurring.SchedulePatch{Active: ptr(true)})
		if err != nil || !u.NextRunAt.Equal(at("2026-12-15T09:00")) {
			t.Fatalf("resumed: %+v, %v", u.NextRunAt, err)
		}
		w.run(recurring.RunResult{})
		_ = w.svc.DeleteSchedule(ctx, w.actor, w.it, s.ID)
	})

	t.Run("archived departments wait, then catch up once", func(t *testing.T) {
		s := w.schedule(tpl.ID, "FREQ=DAILY", "2026-12-15T09:00", nil)
		w.exec(`UPDATE departments SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?1`, w.it)
		w.clock.Set(at("2026-12-17T10:00"))
		w.run(recurring.RunResult{})
		w.exec(`UPDATE departments SET archived_at = NULL WHERE id = ?1`, w.it)
		w.run(recurring.RunResult{Created: 1})
		if tk := w.raised(s.ID); len(tk) != 1 || !tk[0].CatchUp {
			t.Errorf("raised = %+v", tk)
		}

		// Deleting the schedule keeps its tickets.
		if err := w.svc.DeleteSchedule(ctx, w.actor, w.it, s.ID); err != nil {
			t.Fatal(err)
		}
		var n int
		_ = w.pool.QueryRowContext(ctx, `SELECT count(*) FROM tickets WHERE template_id = ?1 AND schedule_id IS NULL`, tpl.ID).Scan(&n)
		if n == 0 {
			t.Error("tickets lost their template link or were deleted")
		}
	})
}

func TestConcurrentSchedulers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tpl := w.template("Many", recurring.TemplatePatch{})
	const n = 30
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = w.schedule(tpl.ID, "FREQ=DAILY", "2026-12-08T09:00", nil).ID
	}
	w.clock.Set(at("2026-12-08T09:00"))

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		total int
	)
	for range 4 { // four instances
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := w.svc.RunDue(context.Background())
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += res.Created
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != n {
		t.Errorf("created %d tickets, want %d", total, n)
	}
	for _, id := range ids {
		if got := len(w.raised(id)); got != 1 {
			t.Errorf("schedule %v raised %d tickets", id, got)
		}
	}
}
