// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kate-0713/linnet/internal/database"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/testutil/pgtest"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// world is two departments and the people in them:
//
//	tech, tech2  technicians in IT
//	req, req2    requesters in IT
//	facTech      technician in Facilities only
//	auditor      global auditor
type world struct {
	t                                        *testing.T
	pool                                     *pgxpool.Pool
	svc                                      *tickets.Service
	rbac                                     *rbac.Store
	clock                                    *clock
	it, fac                                  uuid.UUID
	tech, tech2, req, req2, facTech, auditor uuid.UUID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pool := pgtest.New(t)
	ctx := context.Background()
	if err := database.Migrate(ctx, pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
	w := &world{t: t, pool: pool, rbac: store, clock: c, svc: tickets.NewService(pool, store, c.Now)}
	w.it, w.fac = w.dept("it", "IT"), w.dept("facilities", "FAC")
	w.tech, w.tech2 = w.user("tech", w.it, rbac.RoleTechnician), w.user("tech2", w.it, rbac.RoleTechnician)
	w.req, w.req2 = w.user("req", w.it, rbac.RoleRequester), w.user("req2", w.it, rbac.RoleRequester)
	w.facTech = w.user("factech", w.fac, rbac.RoleTechnician)
	w.auditor = w.user("auditor", uuid.Nil, "")
	w.exec(`INSERT INTO user_global_roles (user_id, role_id) SELECT $1, id FROM roles WHERE key = 'auditor'`, w.auditor)
	return w
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.Exec(context.Background(), sql, args...); err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
}

func (w *world) dept(slug, prefix string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, $2, $2, $3)`, id, slug, prefix)
	return id
}

func (w *world) user(name string, dept uuid.UUID, roleKey string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO users (id, username, display_name) VALUES ($1, $2, $2)`, id, name)
	if dept != uuid.Nil {
		w.exec(`INSERT INTO memberships (user_id, department_id, role_id) SELECT $1, $2, id FROM roles WHERE key = $3`, id, dept, roleKey)
	}
	return id
}

// as resolves a caller the way the API middleware does.
func (w *world) as(user, dept uuid.UUID) tickets.Caller {
	w.t.Helper()
	p, err := w.rbac.PermissionsFor(context.Background(), user, dept)
	if err != nil {
		w.t.Fatal(err)
	}
	return tickets.Caller{UserID: user, DepartmentID: dept, Perms: p}
}

func (w *world) create(c tickets.Caller, title string) tickets.Ticket {
	w.t.Helper()
	tk, err := w.svc.Create(context.Background(), c, tickets.CreateInput{Title: title})
	if err != nil {
		w.t.Fatal(err)
	}
	return tk
}

func ptr[T any](v T) *T { return &v }

func eventTypes(evs []tickets.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}

func TestCreate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, tech := w.as(w.req, w.it), w.as(w.tech, w.it)

	t.Run("requester raises a ticket", func(t *testing.T) {
		tk, err := w.svc.Create(ctx, req, tickets.CreateInput{Title: "  Printer jammed  ", Description: "**again**", Impact: tickets.LevelLow, Urgency: tickets.LevelHigh})
		if err != nil {
			t.Fatal(err)
		}
		if tk.Key != "IT-1" || tk.Title != "Printer jammed" || tk.Status != tickets.StatusNew || tk.Requester.ID != w.req ||
			tk.Assignee != nil || tk.Priority != tickets.PriorityMedium || tk.PriorityOverridden {
			t.Errorf("ticket = %+v", tk)
		}
	})

	t.Run("numbers are per department", func(t *testing.T) {
		if tk := w.create(req, "second"); tk.Key != "IT-2" {
			t.Errorf("key = %s", tk.Key)
		}
		if tk := w.create(w.as(w.facTech, w.fac), "boiler"); tk.Key != "FAC-1" {
			t.Errorf("key = %s", tk.Key)
		}
	})

	forbidden := []struct {
		name string
		in   tickets.CreateInput
	}{
		{"assignee", tickets.CreateInput{Title: "x", Assignee: &w.tech}},
		{"priority override", tickets.CreateInput{Title: "x", Priority: ptr(tickets.PriorityCritical)}},
		{"due date", tickets.CreateInput{Title: "x", DueAt: ptr(w.clock.Now())}},
		{"on behalf of someone", tickets.CreateInput{Title: "x", Requester: &w.req2}},
	}
	for _, tt := range forbidden {
		t.Run("requester can't set "+tt.name, func(t *testing.T) {
			if _, err := w.svc.Create(ctx, req, tt.in); !errors.Is(err, tickets.ErrForbidden) {
				t.Fatalf("err = %v", err)
			}
		})
	}

	t.Run("technician raises on behalf and assigns", func(t *testing.T) {
		tk, err := w.svc.Create(ctx, tech, tickets.CreateInput{
			Title: "New starter laptop", Requester: &w.req, Assignee: &w.tech2,
			Priority: ptr(tickets.PriorityHigh), DueAt: ptr(w.clock.Now().Add(48 * time.Hour)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if tk.Requester.ID != w.req || tk.Assignee == nil || tk.Assignee.ID != w.tech2 || tk.Status != tickets.StatusOpen ||
			tk.Priority != tickets.PriorityHigh || !tk.PriorityOverridden || tk.DueAt == nil {
			t.Errorf("ticket = %+v", tk)
		}
		evs, _ := w.svc.Events(ctx, tech, tk.Number)
		if got := eventTypes(evs); !slices.Equal(got, []string{tickets.EventCreated, tickets.EventAssigned}) {
			t.Errorf("events = %v", got)
		}
	})

	invalid := []struct {
		name, field string
		in          tickets.CreateInput
	}{
		{"blank title", "title", tickets.CreateInput{Title: "   "}},
		{"requester outside department", "requester_id", tickets.CreateInput{Title: "x", Requester: &w.facTech}},
		{"assignee who can't work tickets", "assignee_id", tickets.CreateInput{Title: "x", Assignee: &w.req}},
		{"assignee from another department", "assignee_id", tickets.CreateInput{Title: "x", Assignee: &w.facTech}},
		{"unknown impact", "impact", tickets.CreateInput{Title: "x", Impact: "huge"}},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			_, err := w.svc.Create(ctx, tech, tt.in)
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe[tt.field] == "" {
				t.Fatalf("err = %v, want field error on %s", err, tt.field)
			}
		})
	}

	t.Run("auditor can't raise tickets", func(t *testing.T) {
		if _, err := w.svc.Create(ctx, w.as(w.auditor, w.it), tickets.CreateInput{Title: "x"}); !errors.Is(err, tickets.ErrForbidden) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestConcurrentNumbering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	c := w.as(w.tech, w.it)
	const n = 20
	keys := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			tk, err := w.svc.Create(context.Background(), c, tickets.CreateInput{Title: "burst"})
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = tk.Key
		})
	}
	wg.Wait()
	slices.Sort(keys)
	if len(slices.Compact(keys)) != n {
		t.Errorf("duplicate numbers: %v", keys)
	}
}

// Who can see which ticket.
func TestVisibility(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	mine := w.create(w.as(w.req, w.it), "mine")      // IT-1
	theirs := w.create(w.as(w.req2, w.it), "theirs") // IT-2
	w.create(w.as(w.facTech, w.fac), "fac 1")
	w.create(w.as(w.facTech, w.fac), "fac 2")
	facOnly := w.create(w.as(w.facTech, w.fac), "fac 3") // FAC-3; IT has no #3

	tests := []struct {
		name   string
		caller tickets.Caller
		number int64
		ok     bool
	}{
		{"requester sees own", w.as(w.req, w.it), mine.Number, true},
		{"requester can't see another's", w.as(w.req, w.it), theirs.Number, false},
		{"technician sees all in department", w.as(w.tech, w.it), theirs.Number, true},
		{"auditor sees all", w.as(w.auditor, w.it), theirs.Number, true},
		{"number from another department doesn't cross over", w.as(w.tech, w.it), facOnly.Number, false},
		{"Facilities tech in IT scope sees nothing", w.as(w.facTech, w.it), mine.Number, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tk, err := w.svc.Get(ctx, tt.caller, tt.number)
			if tt.ok {
				if err != nil || tk.DepartmentID != w.it {
					t.Fatalf("Get = %+v, %v", tk, err)
				}
				return
			}
			if !errors.Is(err, tickets.ErrNotFound) {
				t.Fatalf("err = %v, want ErrNotFound", err)
			}
		})
	}

	t.Run("lists", func(t *testing.T) {
		list := func(c tickets.Caller, f tickets.Filter) []string {
			t.Helper()
			f.Limit = 50
			ts, _, err := w.svc.List(ctx, c, f)
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, tk := range ts {
				keys = append(keys, tk.Key)
			}
			return keys
		}
		if got := list(w.as(w.req, w.it), tickets.Filter{}); !slices.Equal(got, []string{"IT-1"}) {
			t.Errorf("requester list = %v", got)
		}
		// A requester asking for someone else's tickets still gets only their own.
		if got := list(w.as(w.req, w.it), tickets.Filter{Requester: &w.req2}); len(got) != 0 {
			t.Errorf("requester filter by other = %v", got)
		}
		if got := list(w.as(w.tech, w.it), tickets.Filter{}); !slices.Equal(got, []string{"IT-2", "IT-1"}) {
			t.Errorf("technician list = %v", got)
		}
		if got := list(w.as(w.tech, w.it), tickets.Filter{Requester: &w.req2}); !slices.Equal(got, []string{"IT-2"}) {
			t.Errorf("filter by requester = %v", got)
		}
		if got := list(w.as(w.tech, w.it), tickets.Filter{Statuses: []tickets.Status{tickets.StatusOpen}}); len(got) != 0 {
			t.Errorf("filter by status = %v", got)
		}
		if got := list(w.as(w.tech, w.it), tickets.Filter{Unassigned: true}); len(got) != 2 {
			t.Errorf("unassigned = %v", got)
		}
	})

	t.Run("pagination", func(t *testing.T) {
		c := w.as(w.tech, w.it)
		page1, next, err := w.svc.List(ctx, c, tickets.Filter{Limit: 1})
		if err != nil || len(page1) != 1 || next == nil {
			t.Fatalf("page1 = %v next=%v err=%v", page1, next, err)
		}
		page2, next2, err := w.svc.List(ctx, c, tickets.Filter{Limit: 1, Before: next})
		if err != nil || len(page2) != 1 || next2 != nil || page2[0].Key != "IT-1" {
			t.Fatalf("page2 = %v next=%v err=%v", page2, next2, err)
		}
	})
}

// Internal notes and internal events never reach requesters.
func TestInternalNotesStayInternal(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, tech, auditor := w.as(w.req, w.it), w.as(w.tech, w.it), w.as(w.auditor, w.it)
	tk := w.create(req, "VPN down")

	if _, _, err := w.svc.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "Looks like the cert expired", Visibility: tickets.Internal}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "On it!"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Assignee: tickets.Field[uuid.UUID]{Set: true, Value: &w.tech}, Impact: ptr(tickets.LevelHigh)}); err != nil {
		t.Fatal(err)
	}

	msgs := func(c tickets.Caller) []string {
		t.Helper()
		ms, err := w.svc.Messages(ctx, c, tk.Number)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range ms {
			out = append(out, string(m.Visibility)+":"+m.BodyMD)
		}
		return out
	}
	if got := msgs(req); !slices.Equal(got, []string{"public:On it!"}) {
		t.Errorf("requester messages = %v", got)
	}
	if got := msgs(tech); len(got) != 2 {
		t.Errorf("technician messages = %v", got)
	}
	if got := msgs(auditor); len(got) != 2 {
		t.Errorf("auditor messages = %v", got)
	}

	evs, err := w.svc.Events(ctx, req, tk.Number)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Visibility != tickets.Public {
			t.Errorf("requester sees internal event %s", e.Type)
		}
	}
	// The internal note's message_added is the one event they don't get.
	want := []string{tickets.EventCreated, tickets.EventMessageAdded, tickets.EventStatusChanged, tickets.EventPriorityChanged, tickets.EventAssigned}
	if got := eventTypes(evs); !slices.Equal(got, want) {
		t.Errorf("requester events = %v, want %v", got, want)
	}
	all, _ := w.svc.Events(ctx, tech, tk.Number)
	if len(all) != len(evs)+1 || all[1].Type != tickets.EventMessageAdded || all[1].Visibility != tickets.Internal {
		t.Errorf("technician events = %v", eventTypes(all))
	}
}

func TestMessagePermissions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, req2, tech, auditor := w.as(w.req, w.it), w.as(w.req2, w.it), w.as(w.tech, w.it), w.as(w.auditor, w.it)
	tk := w.create(req, "Monitor flickers")

	tests := []struct {
		name   string
		caller tickets.Caller
		in     tickets.MessageInput
		want   error
	}{
		{"requester replies on own ticket", req, tickets.MessageInput{Body: "any news?"}, nil},
		{"requester can't write internal notes", req, tickets.MessageInput{Body: "x", Visibility: tickets.Internal}, tickets.ErrForbidden},
		{"requester can't change status", req, tickets.MessageInput{Body: "x", SetStatus: ptr(tickets.StatusResolved)}, tickets.ErrForbidden},
		{"another requester can't even find it", req2, tickets.MessageInput{Body: "x"}, tickets.ErrNotFound},
		{"auditor is read-only", auditor, tickets.MessageInput{Body: "x"}, tickets.ErrForbidden},
		{"technician writes a note", tech, tickets.MessageInput{Body: "x", Visibility: tickets.Internal}, nil},
		{"blank body", tech, tickets.MessageInput{Body: "  "}, validate.FieldErrors{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := w.svc.AddMessage(ctx, tt.caller, tk.Number, tt.in)
			var fe validate.FieldErrors
			switch {
			case tt.want == nil && err != nil:
				t.Fatalf("err = %v", err)
			case errors.As(tt.want, &fe):
				if !errors.As(err, &fe) {
					t.Fatalf("err = %v, want field error", err)
				}
			case tt.want != nil && !errors.Is(err, tt.want):
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestLifecycle(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, tech := w.as(w.req, w.it), w.as(w.tech, w.it)
	tk := w.create(req, "Email bouncing")
	status := func() tickets.Ticket {
		t.Helper()
		got, err := w.svc.Get(ctx, tech, tk.Number)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	reply := func(c tickets.Caller, in tickets.MessageInput) error {
		_, _, err := w.svc.AddMessage(ctx, c, tk.Number, in)
		return err
	}

	// An internal note doesn't count as the first response.
	if err := reply(tech, tickets.MessageInput{Body: "checking logs", Visibility: tickets.Internal}); err != nil {
		t.Fatal(err)
	}
	if s := status().Status; s != tickets.StatusNew {
		t.Fatalf("after note: %s", s)
	}
	// Technician's public reply: New → Open.
	if err := reply(tech, tickets.MessageInput{Body: "Looking now"}); err != nil {
		t.Fatal(err)
	}
	if s := status().Status; s != tickets.StatusOpen {
		t.Fatalf("after tech reply: %s", s)
	}
	// Reply and wait on the requester in one step.
	if err := reply(tech, tickets.MessageInput{Body: "Which address?", SetStatus: ptr(tickets.StatusWaitingRequester)}); err != nil {
		t.Fatal(err)
	}
	if s := status().Status; s != tickets.StatusWaitingRequester {
		t.Fatalf("after waiting: %s", s)
	}
	// Requester answers: back to Open.
	if err := reply(req, tickets.MessageInput{Body: "kate@example.org"}); err != nil {
		t.Fatal(err)
	}
	if s := status().Status; s != tickets.StatusOpen {
		t.Fatalf("after requester reply: %s", s)
	}
	// Resolve, then the requester reopens by replying.
	got, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)})
	if err != nil || got.ResolvedAt == nil {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	if err := reply(req, tickets.MessageInput{Body: "still bouncing"}); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Status != tickets.StatusOpen || got.ResolvedAt != nil {
		t.Fatalf("after reopen: %s resolved_at=%v", got.Status, got.ResolvedAt)
	}

	invalid := []tickets.Status{tickets.StatusNew, tickets.StatusClosed}
	for _, s := range invalid {
		if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(s)}); !errors.Is(err, tickets.ErrInvalidTransition) {
			t.Errorf("open → %s: err = %v", s, err)
		}
	}

	// Resolved → Closed by hand, then the ticket is read-only.
	if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
		t.Fatal(err)
	}
	closed, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusClosed)})
	if err != nil || closed.ClosedAt == nil || closed.ResolvedAt == nil {
		t.Fatalf("close: %+v %v", closed, err)
	}
	if err := reply(req, tickets.MessageInput{Body: "hello?"}); !errors.Is(err, tickets.ErrClosed) {
		t.Errorf("reply on closed: %v", err)
	}
	if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Title: ptr("renamed")}); !errors.Is(err, tickets.ErrClosed) {
		t.Errorf("update on closed: %v", err)
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, tech := w.as(w.req, w.it), w.as(w.tech, w.it)
	tk := w.create(req, "Slow laptop")
	update := func(c tickets.Caller, p tickets.Patch) (tickets.Ticket, error) {
		return w.svc.Update(ctx, c, tk.Number, p)
	}

	t.Run("requester can't edit", func(t *testing.T) {
		if _, err := update(req, tickets.Patch{Title: ptr("x")}); !errors.Is(err, tickets.ErrForbidden) {
			t.Fatalf("err = %v", err)
		}
		if _, err := update(req, tickets.Patch{Assignee: tickets.Field[uuid.UUID]{Set: true, Value: &w.tech}}); !errors.Is(err, tickets.ErrForbidden) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("priority follows the matrix until overridden", func(t *testing.T) {
		got, err := update(tech, tickets.Patch{Impact: ptr(tickets.LevelHigh), Urgency: ptr(tickets.LevelHigh)})
		if err != nil || got.Priority != tickets.PriorityCritical {
			t.Fatalf("got %s, %v", got.Priority, err)
		}
		got, _ = update(tech, tickets.Patch{Priority: ptr(tickets.PriorityLow)})
		if got.Priority != tickets.PriorityLow || !got.PriorityOverridden {
			t.Fatalf("override: %+v", got)
		}
		got, _ = update(tech, tickets.Patch{Urgency: ptr(tickets.LevelMedium)})
		if got.Priority != tickets.PriorityLow {
			t.Errorf("override lost on urgency change: %s", got.Priority)
		}
		got, _ = update(tech, tickets.Patch{ResetPriority: true})
		if got.Priority != tickets.PriorityHigh || got.PriorityOverridden {
			t.Errorf("reset: %+v", got)
		}
	})

	t.Run("assigning opens a new ticket; unassigning keeps status", func(t *testing.T) {
		got, err := update(tech, tickets.Patch{Assignee: tickets.Field[uuid.UUID]{Set: true, Value: &w.tech2}})
		if err != nil || got.Assignee == nil || got.Assignee.ID != w.tech2 || got.Status != tickets.StatusOpen {
			t.Fatalf("assign: %+v %v", got, err)
		}
		got, err = update(tech, tickets.Patch{Assignee: tickets.Field[uuid.UUID]{Set: true}})
		if err != nil || got.Assignee != nil || got.Status != tickets.StatusOpen {
			t.Fatalf("unassign: %+v %v", got, err)
		}
		_, err = update(tech, tickets.Patch{Assignee: tickets.Field[uuid.UUID]{Set: true, Value: &w.req2}})
		var fe validate.FieldErrors
		if !errors.As(err, &fe) {
			t.Errorf("assign to requester: %v", err)
		}
	})

	t.Run("due date set and cleared", func(t *testing.T) {
		due := w.clock.Now().Add(72 * time.Hour)
		got, _ := update(tech, tickets.Patch{DueAt: tickets.Field[time.Time]{Set: true, Value: &due}})
		if got.DueAt == nil || !got.DueAt.Equal(due) {
			t.Fatalf("due = %v", got.DueAt)
		}
		got, _ = update(tech, tickets.Patch{DueAt: tickets.Field[time.Time]{Set: true}})
		if got.DueAt != nil {
			t.Fatalf("due not cleared: %v", got.DueAt)
		}
	})

	t.Run("no-op patch records nothing", func(t *testing.T) {
		before, _ := w.svc.Events(ctx, tech, tk.Number)
		if _, err := update(tech, tickets.Patch{Title: ptr("Slow laptop")}); err != nil {
			t.Fatal(err)
		}
		after, _ := w.svc.Events(ctx, tech, tk.Number)
		if len(after) != len(before) {
			t.Errorf("events grew from %d to %d", len(before), len(after))
		}
	})

	t.Run("event trail", func(t *testing.T) {
		_, _ = update(tech, tickets.Patch{Title: ptr("Very slow laptop")})
		evs, _ := w.svc.Events(ctx, tech, tk.Number)
		last := evs[len(evs)-1]
		if last.Type != tickets.EventFieldsChanged || last.Before["title"] != "Slow laptop" || last.After["title"] != "Very slow laptop" ||
			last.Actor == nil || last.Actor.ID != w.tech {
			t.Errorf("last event = %+v", last)
		}
	})
}

func TestCloseResolved(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech := w.as(w.tech, w.it)
	old, recent := w.create(tech, "old"), w.create(tech, "recent")
	w.create(tech, "still open") // never resolved: must stay open
	if _, err := w.svc.Update(ctx, tech, old.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
		t.Fatal(err)
	}
	w.clock.Add(6 * 24 * time.Hour)
	if _, err := w.svc.Update(ctx, tech, recent.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
		t.Fatal(err)
	}
	w.clock.Add(24*time.Hour + time.Minute)

	n, err := w.svc.CloseResolved(ctx)
	if err != nil || n != 1 {
		t.Fatalf("closed %d, %v", n, err)
	}
	if got, _ := w.svc.Get(ctx, tech, old.Number); got.Status != tickets.StatusClosed {
		t.Errorf("old: %s", got.Status)
	}
	if got, _ := w.svc.Get(ctx, tech, recent.Number); got.Status != tickets.StatusResolved {
		t.Errorf("recent: %s", got.Status)
	}
	evs, _ := w.svc.Events(ctx, tech, old.Number)
	last := evs[len(evs)-1]
	if last.Type != tickets.EventStatusChanged || last.Actor != nil || last.After["reason"] != "auto_close" {
		t.Errorf("auto-close event = %+v", last)
	}
	if n, _ := w.svc.CloseResolved(ctx); n != 0 {
		t.Errorf("second run closed %d", n)
	}
}

// Database-level guarantees behind the service.
func TestSchemaGuards(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tk := w.create(w.as(w.tech, w.it), "x")
	ctx := context.Background()

	_, err := w.pool.Exec(ctx, `INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES ($1, $2, $3, $4, 'leak', 'public')`,
		uuid.Must(uuid.NewV7()), tk.ID, w.fac, w.tech)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "messages_ticket_fk" {
		t.Errorf("message filed under another department: %v", err)
	}

	_, err = w.pool.Exec(ctx, `UPDATE ticket_events SET type = 'tampered'`)
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Errorf("ticket_events update: %v", err)
	}

	_, err = w.pool.Exec(ctx, `UPDATE tickets SET status = 'resolved' WHERE id = $1`, tk.ID)
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "tickets_resolved_at_matches_status" {
		t.Errorf("resolved without resolved_at: %v", err)
	}
}

func (w *world) category(dept uuid.UUID, name string, archived bool) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	var at *time.Time
	if archived {
		now := w.clock.Now()
		at = &now
	}
	w.exec(`INSERT INTO categories (id, department_id, name, archived_at) VALUES ($1, $2, $3, $4)`, id, dept, name, at)
	return id
}

func TestCategories(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, tech := w.as(w.req, w.it), w.as(w.tech, w.it)
	hardware, software := w.category(w.it, "Hardware", false), w.category(w.it, "Software", false)
	retired := w.category(w.it, "Fax", true)
	facCat := w.category(w.fac, "Plumbing", false)

	t.Run("requester picks a category", func(t *testing.T) {
		tk, err := w.svc.Create(ctx, req, tickets.CreateInput{Title: "Keyboard", Category: &hardware})
		if err != nil || tk.Category == nil || tk.Category.Name != "Hardware" {
			t.Fatalf("ticket = %+v, %v", tk, err)
		}
	})

	for name, id := range map[string]uuid.UUID{"archived category": retired, "another department's": facCat, "unknown": uuid.Must(uuid.NewV7())} {
		t.Run(name+" refused", func(t *testing.T) {
			_, err := w.svc.Create(ctx, tech, tickets.CreateInput{Title: "x", Category: &id})
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe["category_id"] == "" {
				t.Fatalf("err = %v", err)
			}
		})
	}

	t.Run("recategorise, clear, filter", func(t *testing.T) {
		tk := w.create(req, "Excel crashes")
		if _, err := w.svc.Update(ctx, req, tk.Number, tickets.Patch{Category: tickets.Field[uuid.UUID]{Set: true, Value: &software}}); !errors.Is(err, tickets.ErrForbidden) {
			t.Errorf("requester recategorised: %v", err)
		}
		got, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Category: tickets.Field[uuid.UUID]{Set: true, Value: &software}})
		if err != nil || got.Category == nil || got.Category.ID != software {
			t.Fatalf("set: %+v %v", got.Category, err)
		}
		list, _, _ := w.svc.List(ctx, tech, tickets.Filter{Category: &software, Limit: 10})
		if len(list) != 1 || list[0].Number != tk.Number {
			t.Errorf("filter = %v", list)
		}
		got, err = w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Category: tickets.Field[uuid.UUID]{Set: true}})
		if err != nil || got.Category != nil {
			t.Fatalf("clear: %+v %v", got.Category, err)
		}
		evs, _ := w.svc.Events(ctx, req, tk.Number)
		if n := len(evs); n < 2 || evs[n-1].Type != tickets.EventCategoryChanged {
			t.Errorf("events = %v", eventTypes(evs))
		}
	})

	t.Run("archiving keeps the category on existing tickets", func(t *testing.T) {
		tk, _ := w.svc.Create(ctx, req, tickets.CreateInput{Title: "Mouse", Category: &hardware})
		w.exec(`UPDATE categories SET archived_at = now() WHERE id = $1`, hardware)
		got, _ := w.svc.Get(ctx, req, tk.Number)
		if got.Category == nil || got.Category.Name != "Hardware" {
			t.Errorf("category = %+v", got.Category)
		}
	})
}

func TestPerDepartmentAutoClose(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`UPDATE departments SET auto_close_days = 1 WHERE id = $1`, w.fac)
	it, fac := w.as(w.tech, w.it), w.as(w.facTech, w.fac)
	itTicket, facTicket := w.create(it, "it"), w.create(fac, "fac")
	for _, x := range []struct {
		c tickets.Caller
		n int64
	}{{it, itTicket.Number}, {fac, facTicket.Number}} {
		if _, err := w.svc.Update(ctx, x.c, x.n, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
			t.Fatal(err)
		}
	}
	w.clock.Add(25 * time.Hour)
	if n, err := w.svc.CloseResolved(ctx); err != nil || n != 1 {
		t.Fatalf("closed %d, %v", n, err)
	}
	if got, _ := w.svc.Get(ctx, fac, facTicket.Number); got.Status != tickets.StatusClosed {
		t.Errorf("Facilities (1 day): %s", got.Status)
	}
	if got, _ := w.svc.Get(ctx, it, itTicket.Number); got.Status != tickets.StatusResolved {
		t.Errorf("IT (7 days): %s", got.Status)
	}
}
