// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sla_test

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tickets"
)

func TestPolicyMatches(t *testing.T) {
	t.Parallel()
	hw, net := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	vip, vpn := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	p := sla.Policy{
		Priorities:  []tickets.Priority{tickets.PriorityCritical, tickets.PriorityHigh},
		CategoryIDs: []uuid.UUID{hw, net},
		TagIDs:      []uuid.UUID{vip},
	}
	for _, tc := range []struct {
		name   string
		policy sla.Policy
		f      tickets.SLAFacts
		want   bool
	}{
		{"no conditions match anything", sla.Policy{}, tickets.SLAFacts{Priority: tickets.PriorityLow}, true},
		{"all groups match", p, tickets.SLAFacts{Priority: tickets.PriorityHigh, Category: &net, Tags: []uuid.UUID{vpn, vip}}, true},
		{"wrong priority", p, tickets.SLAFacts{Priority: tickets.PriorityMedium, Category: &net, Tags: []uuid.UUID{vip}}, false},
		{"no category", p, tickets.SLAFacts{Priority: tickets.PriorityHigh, Tags: []uuid.UUID{vip}}, false},
		{"missing tag", p, tickets.SLAFacts{Priority: tickets.PriorityHigh, Category: &hw, Tags: []uuid.UUID{vpn}}, false},
		{"priority only", sla.Policy{Priorities: []tickets.Priority{tickets.PriorityCritical}}, tickets.SLAFacts{Priority: tickets.PriorityCritical, Category: &hw}, true},
	} {
		if got := tc.policy.Matches(tc.f); got != tc.want {
			t.Errorf("%s: Matches = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// world: IT and Facilities, with tickets wired to SLA policies.
type world struct {
	t       *testing.T
	db      *store.DB
	svc     *sla.Service
	tickets *tickets.Service
	rbac    *rbac.Store
	actor   audit.Actor
	it, fac uuid.UUID
	tech    uuid.UUID
	req     uuid.UUID
	clock   *clock
}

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
func (c *clock) Add(d time.Duration) { c.Set(c.Now().Add(d)) }

func newWorld(t *testing.T) *world {
	t.Helper()
	db := storetest.New(t)
	rs := rbac.NewStore(db)
	if err := rs.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: db, rbac: rs, clock: &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}}
	w.svc, w.tickets = sla.NewService(db, w.clock.Now), tickets.NewService(db, rs, w.clock.Now)
	w.tickets.SetSLA(w.svc)
	w.it, w.fac = w.uuid(), w.uuid()
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'Facilities', 'facilities', 'FAC')`, w.it, w.fac)
	w.tech, w.req = w.user("tech", rbac.RoleTechnician), w.user("req", rbac.RoleRequester)
	w.actor = audit.Actor{UserID: w.tech, Username: "tech"}
	return w
}

func (w *world) uuid() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func (w *world) user(name, role string) uuid.UUID {
	id := w.uuid()
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?1, ?2, ?2)`, id, name)
	w.exec(`INSERT INTO memberships (user_id, department_id, role_id) SELECT ?1, ?2, id FROM roles WHERE key = ?3`, id, w.it, role)
	return id
}

func (w *world) as(user uuid.UUID) tickets.Caller {
	p, err := w.rbac.PermissionsFor(ctx, user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return tickets.Caller{UserID: user, DepartmentID: w.it, Perms: p}
}

func (w *world) row(table string, dept uuid.UUID, name string) uuid.UUID {
	id := w.uuid()
	w.exec(`INSERT INTO `+table+` (id, department_id, name) VALUES (?, ?, ?)`, id, dept, name)
	return id
}

func (w *world) policy(name string, in sla.PolicyInput) sla.Policy {
	w.t.Helper()
	in.Name = &name
	if !in.ResponseMins.Set && !in.ResolveMins.Set {
		in.ResolveMins = tickets.Field[int]{Set: true, Value: ptr(480)}
	}
	p, err := w.svc.CreatePolicy(ctx, w.actor, w.it, in)
	if err != nil {
		w.t.Fatalf("CreatePolicy(%s): %v", name, err)
	}
	return p
}

func policyName(t tickets.Ticket) string {
	if t.SLAPolicy == nil {
		return ""
	}
	return t.SLAPolicy.Name
}

func TestPolicies(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	facCat := w.row("categories", w.fac, "Boilers")
	facTag := w.row("tags", w.fac, "urgent")
	cal := w.uuid()
	w.exec(`INSERT INTO business_calendars (id, name, timezone, hours) VALUES (?, 'Office', 'Europe/London', '[[],[[540,1050]],[],[],[],[],[]]')`, cal)

	crit := w.policy("Critical", sla.PolicyInput{Priorities: &[]tickets.Priority{tickets.PriorityCritical}, ResponseMins: tickets.Field[int]{Set: true, Value: ptr(30)}})
	def := w.policy("Default", sla.PolicyInput{Calendar: tickets.Field[uuid.UUID]{Set: true, Value: &cal}})
	if crit.Position != 0 || def.Position != 1 || !def.Active || def.CalendarName != "Office" {
		t.Errorf("created: %+v / %+v", crit, def)
	}

	t.Run("rejects", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			in    sla.PolicyInput
			field string
		}{
			{"no targets", sla.PolicyInput{Name: ptr("x")}, "response_mins"},
			{"duplicate name", sla.PolicyInput{Name: ptr("critical"), ResolveMins: tickets.Field[int]{Set: true, Value: ptr(5)}}, "name"},
			{"zero minutes", sla.PolicyInput{Name: ptr("x"), ResolveMins: tickets.Field[int]{Set: true, Value: ptr(0)}}, "resolve_mins"},
			{"bad priority", sla.PolicyInput{Name: ptr("x"), ResolveMins: tickets.Field[int]{Set: true, Value: ptr(5)}, Priorities: &[]tickets.Priority{"urgent"}}, "priorities"},
			{"another department's category", sla.PolicyInput{Name: ptr("x"), ResolveMins: tickets.Field[int]{Set: true, Value: ptr(5)}, CategoryIDs: &[]uuid.UUID{facCat}}, "category_ids"},
			{"another department's tag", sla.PolicyInput{Name: ptr("x"), ResolveMins: tickets.Field[int]{Set: true, Value: ptr(5)}, TagIDs: &[]uuid.UUID{facTag}}, "tag_ids"},
			{"unknown calendar", sla.PolicyInput{Name: ptr("x"), ResolveMins: tickets.Field[int]{Set: true, Value: ptr(5)}, Calendar: tickets.Field[uuid.UUID]{Set: true, Value: ptr(w.uuid())}}, "calendar_id"},
		} {
			_, err := w.svc.CreatePolicy(ctx, w.actor, w.it, tc.in)
			t.Run(tc.name, func(t *testing.T) { fieldErr(t, err, tc.field) })
		}
		if ps, _ := w.svc.Policies(ctx, w.it); len(ps) != 2 {
			t.Errorf("a rejected policy was saved: %d policies", len(ps))
		}
	})

	t.Run("departments are isolated", func(t *testing.T) {
		if _, err := w.svc.GetPolicy(ctx, w.fac, crit.ID); !errors.Is(err, sla.ErrNotFound) {
			t.Errorf("get via Facilities: %v", err)
		}
		if _, err := w.svc.UpdatePolicy(ctx, w.actor, w.fac, crit.ID, sla.PolicyInput{Name: ptr("x")}); !errors.Is(err, sla.ErrNotFound) {
			t.Errorf("update via Facilities: %v", err)
		}
		if ps, _ := w.svc.Policies(ctx, w.fac); len(ps) != 0 {
			t.Errorf("Facilities sees %d policies", len(ps))
		}
	})

	t.Run("a calendar a policy uses can't be deleted", func(t *testing.T) {
		if err := w.svc.DeleteCalendar(ctx, w.actor, cal); !errors.Is(err, sla.ErrInUse) {
			t.Errorf("delete: %v", err)
		}
	})

	t.Run("reorder", func(t *testing.T) {
		fieldErr(t, w.svc.ReorderPolicies(ctx, w.actor, w.it, []uuid.UUID{def.ID}), "ids")
		fieldErr(t, w.svc.ReorderPolicies(ctx, w.actor, w.it, []uuid.UUID{def.ID, def.ID}), "ids")
		fieldErr(t, w.svc.ReorderPolicies(ctx, w.actor, w.it, []uuid.UUID{def.ID, w.uuid()}), "ids")
		if err := w.svc.ReorderPolicies(ctx, w.actor, w.it, []uuid.UUID{def.ID, crit.ID}); err != nil {
			t.Fatal(err)
		}
		ps, _ := w.svc.Policies(ctx, w.it)
		if ps[0].ID != def.ID || ps[1].ID != crit.ID {
			t.Errorf("order = %s, %s", ps[0].Name, ps[1].Name)
		}
		if err := w.svc.ReorderPolicies(ctx, w.actor, w.it, []uuid.UUID{crit.ID, def.ID}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPickingPolicies(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tech, req := w.as(w.tech), w.as(w.req)
	hw := w.row("categories", w.it, "Hardware")
	vip := w.row("tags", w.it, "VIP")

	crit := w.policy("Critical", sla.PolicyInput{Priorities: &[]tickets.Priority{tickets.PriorityCritical}})
	vipP := w.policy("VIP", sla.PolicyInput{TagIDs: &[]uuid.UUID{vip}})
	hwP := w.policy("Hardware", sla.PolicyInput{CategoryIDs: &[]uuid.UUID{hw}, Active: ptr(false)})
	w.policy("Default", sla.PolicyInput{})

	tk, err := w.tickets.Create(ctx, tech, tickets.CreateInput{Title: "Laptop", Requester: &w.req, Category: &hw})
	if err != nil {
		t.Fatal(err)
	}
	if got := policyName(tk); got != "Default" {
		t.Fatalf("on creation: %q, want Default (Hardware is inactive)", got)
	}
	update := func(p tickets.Patch) tickets.Ticket {
		t.Helper()
		got, err := w.tickets.Update(ctx, tech, tk.Number, p)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := update(tickets.Patch{Priority: ptr(tickets.PriorityCritical)}); policyName(got) != "Critical" {
		t.Errorf("made critical: %q", policyName(got))
	}
	// First match wins: Critical is above VIP.
	if got := update(tickets.Patch{Tags: &[]uuid.UUID{vip}}); policyName(got) != "Critical" {
		t.Errorf("tagged VIP while critical: %q", policyName(got))
	}
	if got := update(tickets.Patch{ResetPriority: true}); policyName(got) != "VIP" {
		t.Errorf("back to the matrix: %q", policyName(got))
	}
	// A change to policies applies at the ticket's next triage change.
	if _, err := w.svc.UpdatePolicy(ctx, w.actor, w.it, hwP.ID, sla.PolicyInput{Active: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.ReorderPolicies(ctx, w.actor, w.it, []uuid.UUID{hwP.ID, crit.ID, vipP.ID, mustPolicy(t, w, "Default")}); err != nil {
		t.Fatal(err)
	}
	if got := update(tickets.Patch{Title: ptr("Laptop!")}); policyName(got) != "VIP" {
		t.Errorf("unrelated change re-picked: %q", policyName(got))
	}
	if got := update(tickets.Patch{Urgency: ptr(tickets.LevelLow)}); policyName(got) != "Hardware" {
		t.Errorf("after reordering: %q", policyName(got))
	}

	t.Run("history and outbox", func(t *testing.T) {
		evs, _ := w.tickets.Events(ctx, tech, tk.Number)
		var changes []string
		for _, e := range evs {
			if e.Type == tickets.EventSLAPolicyChanged {
				if e.Visibility != tickets.Internal {
					t.Errorf("visibility = %s", e.Visibility)
				}
				changes = append(changes, e.After["name"].(string))
			}
		}
		if want := []string{"Default", "Critical", "VIP", "Hardware"}; !slices.Equal(changes, want) {
			t.Errorf("changes = %v, want %v", changes, want)
		}
		var n int
		if err := w.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox_events WHERE visibility = 'public' AND payload LIKE '%sla_policy%'`).Scan(&n); err != nil || n != 0 {
			t.Errorf("public outbox events mention the policy: %d, %v", n, err)
		}
	})

	t.Run("staff-only", func(t *testing.T) {
		got, _ := w.tickets.Get(ctx, req, tk.Number)
		if got.SLAPolicy != nil {
			t.Errorf("requester sees %v", got.SLAPolicy)
		}
		evs, _ := w.tickets.Events(ctx, req, tk.Number)
		for _, e := range evs {
			if e.Type == tickets.EventSLAPolicyChanged {
				t.Error("requester sees policy changes")
			}
		}
		list, _, _ := w.tickets.List(ctx, tech, tickets.Filter{Limit: 10})
		if len(list) != 1 || policyName(list[0]) != "Hardware" {
			t.Errorf("list = %+v", list)
		}
	})

	t.Run("frozen once resolved", func(t *testing.T) {
		update(tickets.Patch{Status: ptr(tickets.StatusResolved)})
		if got := update(tickets.Patch{Priority: ptr(tickets.PriorityCritical)}); policyName(got) != "Hardware" {
			t.Errorf("re-picked after resolving: %q", policyName(got))
		}
	})

	t.Run("deleting", func(t *testing.T) {
		other, err := w.tickets.Create(ctx, tech, tickets.CreateInput{Title: "Printer", Category: &hw})
		if err != nil || policyName(other) != "Hardware" {
			t.Fatalf("other = %q, %v", policyName(other), err)
		}
		if err := w.svc.DeletePolicy(ctx, w.actor, w.it, hwP.ID); !errors.Is(err, sla.ErrPolicyInUse) {
			t.Errorf("delete in use: %v", err)
		}
		if _, err := w.tickets.Update(ctx, tech, other.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
			t.Fatal(err)
		}
		if err := w.svc.DeletePolicy(ctx, w.actor, w.it, hwP.ID); err != nil {
			t.Errorf("delete: %v", err)
		}
		if got, _ := w.tickets.Get(ctx, tech, tk.Number); got.SLAPolicy != nil {
			t.Errorf("resolved ticket still links %v", got.SLAPolicy)
		}
	})
}

func mustPolicy(t *testing.T, w *world, name string) uuid.UUID {
	t.Helper()
	ps, err := w.svc.Policies(ctx, w.it)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Name == name {
			return p.ID
		}
	}
	t.Fatalf("no policy %q", name)
	return uuid.Nil
}
