// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

type world struct {
	t   *testing.T
	db  *store.DB
	svc *changes.Service
	// In IT. tech and other are two technicians; approver is the built-in
	// Change approver.
	tech, other, admin, auditor, approver, requester changes.Caller
	// An admin in HR.
	outsider changes.Caller
	actor    audit.Actor
	perms    resolver
	seen     int // outbox events already checked
}

// resolver stands in for the RBAC store: who holds what, by user and
// department; department uuid.Nil is their global roles. Removing a user's
// entry is deactivating them.
type resolver map[[2]uuid.UUID]rbac.Set

func (r resolver) PermissionsFor(_ context.Context, user, dept uuid.UUID) (rbac.Set, error) {
	return r[[2]uuid.UUID{user, dept}].Union(r[[2]uuid.UUID{user, uuid.Nil}]), nil
}

func (r resolver) MemberPermissionsFor(_ context.Context, user, dept uuid.UUID) (rbac.Set, error) {
	return r[[2]uuid.UUID{user, dept}], nil
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := storetest.New(t)
	w := &world{t: t, db: db, perms: resolver{}}
	w.svc = changes.NewService(db, w.perms, nil)
	it, hr := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'HR', 'hr', 'HR')`, it, hr)
	caller := func(name string, dept uuid.UUID, perms ...rbac.Permission) changes.Caller {
		id := uuid.Must(uuid.NewV7())
		w.exec(`INSERT INTO users (id, username, display_name) VALUES (?, ?, ?)`, id, name, name)
		set := rbac.NewSet(perms...)
		w.perms[[2]uuid.UUID{id, dept}] = set
		w.join(id, dept)
		return changes.Caller{UserID: id, DepartmentID: dept, Perms: set}
	}
	tech := []rbac.Permission{rbac.ChangeRead, rbac.ChangeCreate, rbac.TicketRead, rbac.TicketReadOwn}
	admin := append(slices.Clone(tech), rbac.ChangeManage, rbac.ChangeApprove)
	w.tech = caller("tess", it, tech...)
	w.other = caller("theo", it, tech...)
	w.admin = caller("ada", it, admin...)
	w.auditor = caller("audrey", it, rbac.ChangeRead)
	w.approver = caller("cleo", it, rbac.ChangeRead, rbac.ChangeApprove, rbac.TicketReadOwn)
	w.requester = caller("rory", it, rbac.TicketReadOwn)
	w.outsider = caller("hana", hr, admin...)
	w.actor = audit.Actor{UserID: w.tech.UserID, Username: "tess"}
	return w
}

// join makes a user a member, which is how the service finds approvers.
// What they may do comes from w.perms.
func (w *world) join(user, dept uuid.UUID) {
	w.t.Helper()
	w.exec(`INSERT INTO roles (id, name, scope) VALUES (?, ?, 'department')`, user, user)
	w.exec(`INSERT INTO memberships (user_id, department_id, role_id) VALUES (?, ?, ?)`, user, dept, user)
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) ticket(c changes.Caller, number int, title string) {
	w.t.Helper()
	w.exec(`INSERT INTO tickets (id, department_id, number, title, requester_id, priority) VALUES (?, ?, ?, ?, ?, 3)`,
		uuid.Must(uuid.NewV7()), c.DepartmentID, number, title, c.UserID)
}

func content(title string, t changes.Type) changes.Content {
	start := time.Date(2027, 1, 9, 9, 0, 0, 0, time.UTC)
	return changes.Content{
		Title: title, Type: t, Risk: changes.RiskMedium, Implementation: "patch it", Rollback: "restore it",
		Planned: &changes.Window{Start: start, End: start.Add(2 * time.Hour)},
	}
}

// set replaces everything a change says.
func set(d changes.Content) func(*changes.Content) error {
	return func(c *changes.Content) error { *c = d; return nil }
}

func (w *world) create(title string, t changes.Type) changes.Change {
	w.t.Helper()
	x, err := w.svc.Create(ctx, w.tech, content(title, t))
	if err != nil {
		w.t.Fatal(err)
	}
	return x
}

func (w *world) move(c changes.Caller, n int64, to changes.Status) (changes.Change, error) {
	return w.svc.Transition(ctx, c, w.actor, n, w.toward(n, to), nil)
}

// toward is a move to a status, naming the Change approver when the move
// submits or starts an emergency change.
func (w *world) toward(n int64, to changes.Status) changes.Move {
	m := changes.Move{To: to}
	x, err := w.svc.Get(ctx, w.auditor, n)
	if err == nil && (to == changes.AwaitingApproval || (to == changes.InProgress && x.Type == changes.Emergency)) {
		m.Approvers = []uuid.UUID{w.approver.UserID}
	}
	return m
}

func (w *world) must(x changes.Change, err error) changes.Change {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
	return x
}

// status puts a change somewhere only approval (step 5) will take it.
func (w *world) status(x changes.Change, s changes.Status) {
	w.t.Helper()
	w.exec(`UPDATE changes SET status = ? WHERE id = ?`, s, x.ID)
}

func TestCreateAndNumbering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a, b := w.create("First", changes.Normal), w.create("Second", changes.Emergency)
	if a.Key != "IT-C1" || b.Key != "IT-C2" {
		t.Errorf("keys = %s, %s", a.Key, b.Key)
	}
	c, err := w.svc.Create(ctx, w.outsider, content("Payroll", changes.Normal))
	if err != nil || c.Key != "HR-C1" {
		t.Errorf("another department: %s, %v", c.Key, err)
	}
	if a.Status != changes.Draft || a.RaisedByName != "tess" || a.Version != 1 || a.PlanVersion != 1 {
		t.Errorf("new change = %+v", a)
	}
}

func TestCreateValidation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, tc := range []struct {
		name  string
		edit  func(*changes.Content)
		field string
	}{
		{"no title", func(d *changes.Content) { d.Title = "  " }, "title"},
		{"long title", func(d *changes.Content) { d.Title = strings.Repeat("x", 301) }, "title"},
		{"standard", func(d *changes.Content) { d.Type = changes.Standard }, "type"},
		{"unknown type", func(d *changes.Content) { d.Type = "quick" }, "type"},
		{"no risk", func(d *changes.Content) { d.Risk = "" }, "risk"},
		{"long plan", func(d *changes.Content) { d.Implementation = strings.Repeat("x", changes.MaxPlanLen+1) }, "implementation_md"},
		{"window backwards", func(d *changes.Content) { d.Planned.End = d.Planned.Start }, "planned_end"},
	} {
		d := content("x", changes.Normal)
		tc.edit(&d)
		_, err := w.svc.Create(ctx, w.tech, d)
		var fields validate.FieldErrors
		if !errors.As(err, &fields) || fields[tc.field] == "" {
			t.Errorf("%s: %v, want an error on %s", tc.name, err, tc.field)
		}
	}
}

func TestWhoMaySeeAndChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Patch", changes.Normal)
	for _, tc := range []struct {
		name      string
		caller    changes.Caller
		see, edit error
	}{
		{"raiser", w.tech, nil, nil},
		{"admin", w.admin, nil, nil},
		{"another technician", w.other, nil, changes.ErrForbidden},
		{"auditor", w.auditor, nil, changes.ErrForbidden},
		{"approver", w.approver, nil, changes.ErrForbidden},
		{"requester", w.requester, changes.ErrNotFound, changes.ErrNotFound},
		{"another department", w.outsider, changes.ErrNotFound, changes.ErrNotFound},
	} {
		got, err := w.svc.Get(ctx, tc.caller, x.Number)
		if !errors.Is(err, tc.see) {
			t.Errorf("%s: get = %v, want %v", tc.name, err, tc.see)
		}
		if err == nil && (got.Editable != (tc.edit == nil) || (len(got.Next) > 0) != (tc.edit == nil)) {
			t.Errorf("%s: editable %v, next %v", tc.name, got.Editable, got.Next)
		}
		if _, _, err := w.svc.Events(ctx, tc.caller, x.Number, page.Request{}); !errors.Is(err, tc.see) {
			t.Errorf("%s: events = %v, want %v", tc.name, err, tc.see)
		}
		if _, err := w.svc.Update(ctx, tc.caller, x.Number, set(content("Patch", changes.Normal)), nil); !errors.Is(err, tc.edit) {
			t.Errorf("%s: update = %v, want %v", tc.name, err, tc.edit)
		}
		if tc.edit != nil {
			if _, err := w.move(tc.caller, x.Number, changes.AwaitingApproval); !errors.Is(err, tc.edit) {
				t.Errorf("%s: submit = %v, want %v", tc.name, err, tc.edit)
			}
		}
	}
	if _, err := w.svc.Create(ctx, w.auditor, content("x", changes.Normal)); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("create without change.create: %v", err)
	}
}

func TestStatusFlow(t *testing.T) {
	t.Parallel()
	all := []changes.Status{
		changes.Draft, changes.AwaitingApproval, changes.Scheduled, changes.InProgress,
		changes.Completed, changes.Failed, changes.RolledBack, changes.Reviewed,
	}
	for _, typ := range []changes.Type{changes.Normal, changes.Emergency} {
		allowed := map[changes.Status][]changes.Status{
			changes.Draft:            {changes.AwaitingApproval},
			changes.AwaitingApproval: {changes.Draft},
			changes.Scheduled:        {changes.InProgress, changes.Draft},
			changes.InProgress:       {changes.Completed, changes.Failed, changes.RolledBack},
			changes.Completed:        {changes.Reviewed},
			changes.Failed:           {changes.Reviewed},
			changes.RolledBack:       {changes.Reviewed},
		}
		if typ == changes.Emergency {
			allowed[changes.Draft] = []changes.Status{changes.InProgress}
		}
		t.Run(string(typ), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			x := w.create("Patch", typ)
			for _, from := range all {
				for _, to := range all {
					w.status(x, from)
					_, err := w.move(w.admin, x.Number, to)
					var want error
					switch {
					case !slices.Contains(allowed[from], to):
						want = changes.ErrTransition
					case to == changes.Reviewed && typ == changes.Emergency:
						want = changes.ErrNeedsApproval
					}
					if !errors.Is(err, want) {
						t.Errorf("%s to %s: %v, want %v", from, to, err, want)
					}
				}
			}
		})
	}
}

func TestLifecycle(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Patch", changes.Normal)
	w.status(x, changes.Scheduled)
	got := w.must(w.move(w.tech, x.Number, changes.InProgress))
	if !got.StartedBy.Valid || got.StartedBy.UUID != w.tech.UserID || got.StartedAt == nil || got.Editable {
		t.Errorf("started = %+v", got)
	}
	got = w.must(w.svc.Transition(ctx, w.tech, w.actor, x.Number, changes.Move{To: changes.Failed, Note: " disk full "}, nil))
	if got.FinishedAt == nil || len(got.Next) != 0 {
		t.Errorf("finished = %+v", got)
	}
	// The raiser doesn't review their own change without change.manage.
	if _, err := w.move(w.tech, x.Number, changes.Reviewed); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("review by the raiser: %v", err)
	}
	got = w.must(w.move(w.admin, x.Number, changes.Reviewed))
	if got.ReviewedAt == nil {
		t.Error("no reviewed_at")
	}
	events, _, err := w.svc.Events(ctx, w.auditor, x.Number, page.Request{})
	if err != nil {
		t.Fatal(err)
	}
	var trail []string
	for _, e := range events {
		trail = append(trail, e.Type+" "+string(e.After))
	}
	if len(trail) != 4 || !strings.Contains(trail[2], `"note":"disk full"`) {
		t.Errorf("trail = %q", trail)
	}
	if _, err := w.db.ExecContext(ctx, `UPDATE change_events SET type = 'x'`); err == nil {
		t.Error("events can be rewritten")
	}
}

func (w *world) audited(action string) int {
	w.t.Helper()
	var n int
	if err := w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = ?`, action).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestEmergencyStartsUnapprovedAndIsAudited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// Nothing but a title: the write-up can follow.
	x := w.must(w.svc.Create(ctx, w.tech, changes.Content{Title: "Mail is down", Type: changes.Emergency, Risk: changes.RiskHigh}))
	x = w.must(w.move(w.tech, x.Number, changes.InProgress))
	if w.audited("change.emergency_started") != 1 {
		t.Error("the emergency start isn't in the audit log")
	}
	w.must(w.move(w.tech, x.Number, changes.Completed))
	d := content("Mail is down", changes.Emergency)
	got := w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	if got.Implementation != "patch it" || got.PlanVersion != 2 || got.Status != changes.Completed {
		t.Errorf("written up = %+v", got)
	}
	d.Type = changes.Normal
	if _, err := w.svc.Update(ctx, w.tech, x.Number, set(d), nil); err == nil {
		t.Error("the type changed after the draft")
	}
}

func TestSubmitNeedsAPlan(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.must(w.svc.Create(ctx, w.tech, changes.Content{Title: "Patch", Type: changes.Normal, Risk: changes.RiskLow}))
	_, err := w.move(w.tech, x.Number, changes.AwaitingApproval)
	var fields validate.FieldErrors
	if !errors.As(err, &fields) || len(fields) != 3 {
		t.Errorf("submit with no plan: %v", err)
	}
	w.must(w.svc.Update(ctx, w.tech, x.Number, set(content("Patch", changes.Normal)), nil))
	w.must(w.move(w.tech, x.Number, changes.AwaitingApproval))
	// Nor can the plan be emptied while it waits.
	d := content("Patch", changes.Normal)
	d.Rollback = ""
	if _, err := w.svc.Update(ctx, w.tech, x.Number, set(d), nil); !errors.As(err, &fields) {
		t.Errorf("emptied while waiting: %v", err)
	}
}

// What an approver approves can't change under them.
func TestPlanVersion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		edit     func(*changes.Content)
		material bool
	}{
		{"nothing", func(*changes.Content) {}, false},
		{"title", func(d *changes.Content) { d.Title = "Patch the server" }, false},
		{"risk", func(d *changes.Content) { d.Risk = changes.RiskHigh }, true},
		{"implementation", func(d *changes.Content) { d.Implementation = "reboot" }, true},
		{"rollback", func(d *changes.Content) { d.Rollback = "snapshot" }, true},
		{"window start", func(d *changes.Content) { d.Planned.Start = d.Planned.Start.Add(time.Hour) }, true},
		{"window end", func(d *changes.Content) { d.Planned.End = d.Planned.End.Add(time.Hour) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			x := w.create("Patch", changes.Normal)
			w.status(x, changes.Scheduled)
			d := content("Patch", changes.Normal)
			tc.edit(&d)
			got := w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
			status, plan := changes.Scheduled, int64(1)
			if tc.material {
				status, plan = changes.AwaitingApproval, 2
			}
			if got.Status != status || got.PlanVersion != plan {
				t.Errorf("status %s, plan version %d; want %s, %d", got.Status, got.PlanVersion, status, plan)
			}
		})
	}
}

func TestStaleVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Patch", changes.Normal)
	old := changes.IfMatch(&[]int64{x.Version})
	got := w.must(w.svc.Update(ctx, w.tech, x.Number, set(content("Patch 2", changes.Normal)), old))
	if got.Version != x.Version+1 {
		t.Errorf("version = %d", got.Version)
	}
	if _, err := w.svc.Update(ctx, w.admin, x.Number, set(content("Patch 3", changes.Normal)), old); !errors.Is(err, changes.ErrStale) {
		t.Errorf("update: %v", err)
	}
	if _, err := w.svc.Transition(ctx, w.tech, w.actor, x.Number, w.toward(x.Number, changes.AwaitingApproval), old); !errors.Is(err, changes.ErrStale) {
		t.Errorf("transition: %v", err)
	}
}

func (w *world) linked(c changes.Caller, n int64) string {
	w.t.Helper()
	list, err := w.svc.Tickets(ctx, c, n)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, t := range list {
		out = append(out, t.Key)
	}
	return strings.Join(out, ",")
}

func TestLinkedTickets(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Patch", changes.Normal)
	w.ticket(w.requester, 1, "Printer")
	w.ticket(w.approver, 2, "Cleo's laptop")
	w.ticket(w.outsider, 7, "Payroll")
	link := func(c changes.Caller, ticket int64) error { return w.svc.LinkTicket(ctx, c, w.actor, x.Number, ticket) }
	for _, n := range []int64{1, 2, 2} {
		if err := link(w.tech, n); err != nil {
			t.Fatal(err)
		}
	}
	if w.audited("change.ticket_linked") != 2 {
		t.Error("linking twice was recorded twice")
	}
	// HR's ticket number means nothing here.
	if err := link(w.tech, 7); !errors.Is(err, changes.ErrNotFound) {
		t.Errorf("another department's ticket: %v", err)
	}
	if err := link(w.other, 1); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("someone else's change: %v", err)
	}
	for who, tc := range map[string]struct {
		c    changes.Caller
		want string
	}{
		"technician": {w.other, "IT-1,IT-2"},
		"approver":   {w.approver, "IT-2"},
		"no tickets": {w.auditor, ""},
	} {
		if got := w.linked(tc.c, x.Number); got != tc.want {
			t.Errorf("%s sees %q, want %q", who, got, tc.want)
		}
	}
	// Raising changes doesn't let someone link a ticket they can't see.
	own := w.approver
	own.Perms = rbac.NewSet(rbac.ChangeRead, rbac.ChangeManage, rbac.TicketReadOwn)
	if err := w.svc.UnlinkTicket(ctx, own, w.actor, x.Number, 1); !errors.Is(err, changes.ErrNotFound) {
		t.Errorf("unlinking an unseen ticket: %v", err)
	}
	if err := w.svc.UnlinkTicket(ctx, w.tech, w.actor, x.Number, 1); err != nil {
		t.Fatal(err)
	}
	if got := w.linked(w.tech, x.Number); got != "IT-2" {
		t.Errorf("after unlinking: %q", got)
	}
	w.status(x, changes.Reviewed)
	if err := link(w.admin, 1); !errors.Is(err, changes.ErrLocked) {
		t.Errorf("linking a reviewed change: %v", err)
	}
}

func TestLinkLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Patch", changes.Normal)
	for n := 1; n <= changes.MaxTicketsPerChange+1; n++ {
		w.ticket(w.requester, n, "t"+strconv.Itoa(n))
		err := w.svc.LinkTicket(ctx, w.tech, w.actor, x.Number, int64(n))
		if (err == nil) != (n <= changes.MaxTicketsPerChange) {
			t.Fatalf("ticket %d: %v", n, err)
		}
	}
}

func (w *world) titles(c changes.Caller, f changes.Filter) string {
	w.t.Helper()
	items, _, err := w.svc.List(ctx, c, f)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, i := range items {
		out = append(out, i.Title)
	}
	return strings.Join(out, ",")
}

func TestList(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.create("Patch mail server", changes.Normal)
	w.create("Replace switch 1", changes.Emergency)
	x := w.create("Renew certificate", changes.Normal)
	w.status(x, changes.Scheduled)
	if _, err := w.svc.Create(ctx, w.outsider, content("Payroll", changes.Normal)); err != nil {
		t.Fatal(err)
	}
	const all = "Renew certificate,Replace switch 1,Patch mail server"
	for _, tc := range []struct {
		name string
		f    changes.Filter
		want string
	}{
		{"newest first", changes.Filter{}, all},
		{"status", changes.Filter{Statuses: []changes.Status{changes.Scheduled}}, "Renew certificate"},
		{"two statuses", changes.Filter{Statuses: []changes.Status{changes.Scheduled, changes.Draft}}, all},
		{"type", changes.Filter{Type: changes.Emergency}, "Replace switch 1"},
		{"risk", changes.Filter{Risk: changes.RiskLow}, ""},
		{"title, any case", changes.Filter{Text: "MAIL"}, "Patch mail server"},
		{"key", changes.Filter{Text: "it-c3"}, "Renew certificate"},
		{"short key", changes.Filter{Text: "C2"}, "Replace switch 1"},
		{"a number is also a word", changes.Filter{Text: "1"}, "Replace switch 1,Patch mail server"},
		{"plans aren't searched", changes.Filter{Text: "restore"}, ""},
		{"wildcards are literal", changes.Filter{Text: "%"}, ""},
	} {
		if got := w.titles(w.auditor, tc.f); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	first, next, err := w.svc.List(ctx, w.tech, changes.Filter{Page: page.Request{Limit: 2}})
	if err != nil || len(first) != 2 || next == "" {
		t.Fatalf("first page: %d, %q, %v", len(first), next, err)
	}
	if got := w.titles(w.tech, changes.Filter{Page: page.Request{Limit: 2, Cursor: next}}); got != "Patch mail server" {
		t.Errorf("second page: %q", got)
	}
	if _, _, err := w.svc.List(ctx, w.requester, changes.Filter{}); !errors.Is(err, changes.ErrNotFound) {
		t.Errorf("requester: %v", err)
	}
}
