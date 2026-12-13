// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package alerts_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/alerts"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

type world struct {
	t        *testing.T
	db       *store.DB
	svc      *alerts.Service
	tickets  *tickets.Service
	rbac     *rbac.Store
	it, hr   uuid.UUID
	monitor  uuid.UUID // the requester account
	tech     uuid.UUID
	outsider uuid.UUID // in HR only
	admin    audit.Actor
	mu       sync.Mutex
	now      time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := storetest.New(t)
	w := &world{t: t, db: db, rbac: rbac.NewStore(db), admin: audit.Actor{Username: "admin"}, now: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)}
	if err := w.rbac.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
	w.tickets = tickets.NewService(db, w.rbac, clock)
	w.svc = alerts.NewService(db, w.tickets, clock)
	w.it, w.hr = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'HR', 'hr', 'HR')`, w.it, w.hr)
	w.monitor = w.user("monitoring", w.it, rbac.RoleRequester)
	w.tech = w.user("tess", w.it, rbac.RoleTechnician)
	w.outsider = w.user("olly", w.hr, rbac.RoleRequester)
	return w
}

func (w *world) advance(d time.Duration) { w.mu.Lock(); w.now = w.now.Add(d); w.mu.Unlock() }

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) user(name string, dept uuid.UUID, role string) uuid.UUID {
	w.t.Helper()
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?, ?, ?)`, id, name, name)
	w.exec(`INSERT INTO memberships (user_id, department_id, role_id) SELECT ?, ?, id FROM roles WHERE key = ?`, id, dept, role)
	return id
}

func (w *world) caller(user uuid.UUID) tickets.Caller {
	w.t.Helper()
	p, err := w.rbac.PermissionsFor(ctx, user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return tickets.Caller{UserID: user, DepartmentID: w.it, Perms: p}
}

func (w *world) source(format string) (alerts.Source, string) {
	w.t.Helper()
	src, tok, err := w.svc.Create(ctx, w.admin, w.it, alerts.Input{Name: format + " alerts", Format: format, Requester: w.monitor, Active: true, Impact: tickets.LevelHigh})
	if err != nil {
		w.t.Fatal(err)
	}
	return src, tok
}

func (w *world) send(tok, body string) []alerts.Result {
	w.t.Helper()
	r, err := w.svc.Receive(ctx, tok, []byte(body))
	if err != nil {
		w.t.Fatalf("Receive(%s): %v", body, err)
	}
	return r
}

func (w *world) ticket(n int64) tickets.Ticket {
	w.t.Helper()
	t, err := w.tickets.Get(ctx, w.caller(w.tech), n)
	if err != nil {
		w.t.Fatal(err)
	}
	return t
}

func kuma(status int, msg string) string {
	return fmt.Sprintf(`{"heartbeat":{"status":%d,"msg":%q},"monitor":{"id":3,"name":"Intranet","url":"https://intranet.example"}}`, status, msg)
}

func outcomes(rs []alerts.Result) string {
	var o []string
	for _, r := range rs {
		o = append(o, r.Outcome+":"+r.TicketKey)
	}
	return strings.Join(o, ",")
}

func TestAlertLifecycle(t *testing.T) {
	w := newWorld(t)
	_, tok := w.source(alerts.FormatUptimeKuma)

	if got := outcomes(w.send(tok, kuma(0, "timeout"))); got != "created:IT-1" {
		t.Fatalf("down: %s", got)
	}
	tk := w.ticket(1)
	if tk.Title != "Intranet is down" || tk.Requester.ID != w.monitor || tk.Status != tickets.StatusNew ||
		tk.Impact != tickets.LevelHigh || !strings.Contains(tk.DescriptionMD, "timeout") || !strings.Contains(tk.DescriptionMD, "`monitor:3`") {
		t.Errorf("ticket %+v", tk)
	}
	// Repeats only count.
	if got := outcomes(w.send(tok, kuma(0, "still down"))); got != "repeat:" {
		t.Errorf("repeat: %s", got)
	}
	// Recovery with nobody working on it resolves the ticket.
	if got := outcomes(w.send(tok, kuma(1, "200 OK"))); got != "resolved:IT-1" {
		t.Errorf("up: %s", got)
	}
	if st := w.ticket(1).Status; st != tickets.StatusResolved {
		t.Errorf("status %s", st)
	}
	// Down again: reopened, not a new ticket.
	if got := outcomes(w.send(tok, kuma(0, "timeout again"))); got != "reopened:IT-1" {
		t.Errorf("down again: %s", got)
	}
	if st := w.ticket(1).Status; st != tickets.StatusOpen {
		t.Errorf("status %s", st)
	}
	// A technician picks it up: recovery is only noted now.
	if _, _, err := w.tickets.AddMessage(ctx, w.caller(w.tech), 1, tickets.MessageInput{Body: "Looking", Visibility: tickets.Internal}); err != nil {
		t.Fatal(err)
	}
	if got := outcomes(w.send(tok, kuma(1, "200 OK"))); got != "noted:IT-1" {
		t.Errorf("up after staff: %s", got)
	}
	if st := w.ticket(1).Status; st != tickets.StatusOpen {
		t.Errorf("status %s: staff are working on it", st)
	}
	// The history has system events; the requester can't see them.
	evs, err := w.tickets.Events(ctx, w.caller(w.tech), 1)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, e := range evs {
		if e.Type == tickets.EventAlertFired || e.Type == tickets.EventAlertRecovered || e.Type == tickets.EventStatusChanged {
			types = append(types, e.Type+fmt.Sprint(e.Actor == nil))
		}
	}
	if strings.Join(types, " ") != "alert_recoveredtrue status_changedtrue alert_firedtrue status_changedtrue alert_recoveredtrue" {
		t.Errorf("events %v", types)
	}
	reqEvs, _ := w.tickets.Events(ctx, w.caller(w.monitor), 1)
	for _, e := range reqEvs {
		if e.Type == tickets.EventAlertFired || e.Type == tickets.EventAlertRecovered {
			t.Errorf("requester sees %s", e.Type)
		}
	}

	// Closed ticket: the next firing opens a new one.
	resolved := tickets.StatusResolved
	closed := tickets.StatusClosed
	for _, st := range []*tickets.Status{&resolved, &closed} {
		if _, err := w.tickets.Update(ctx, w.caller(w.tech), 1, tickets.Patch{Status: st}); err != nil {
			t.Fatal(err)
		}
	}
	if got := outcomes(w.send(tok, kuma(1, "ok"))); got != "repeat:" {
		t.Errorf("up on closed: %s", got)
	}
	if got := outcomes(w.send(tok, kuma(0, "down"))); got != "created:IT-2" {
		t.Errorf("down after close: %s", got)
	}
	as, err := w.svc.Alerts(ctx, w.it, mustSource(t, w).ID)
	if err != nil || len(as) != 1 || as[0].TicketKey != "IT-2" || as[0].State != "firing" || as[0].Count != 1 {
		t.Errorf("alerts %+v %v", as, err)
	}
}

func mustSource(t *testing.T, w *world) alerts.Source {
	t.Helper()
	ss, err := w.svc.List(ctx, w.it)
	if err != nil || len(ss) == 0 {
		t.Fatalf("sources %v %v", ss, err)
	}
	return ss[0]
}

func TestAlertUnknownRecoveryTestsAndGroups(t *testing.T) {
	w := newWorld(t)
	_, tok := w.source(alerts.FormatGrafana)
	if got := outcomes(w.send(tok, `{"alerts":[{"status":"resolved","fingerprint":"aa","labels":{"alertname":"A"}}]}`)); got != "unknown:" {
		t.Errorf("unknown recovery: %s", got)
	}
	if got := outcomes(w.send(tok, `{"alerts":[]}`)); got != "test:" {
		t.Errorf("test: %s", got)
	}
	got := outcomes(w.send(tok, `{"alerts":[
		{"status":"firing","fingerprint":"aa","labels":{"alertname":"A"}},
		{"status":"firing","fingerprint":"bb","labels":{"alertname":"B"}},
		{"status":"firing","fingerprint":"aa","labels":{"alertname":"A"}}]}`))
	if got != "created:IT-1,created:IT-2,repeat:" {
		t.Errorf("group: %s", got)
	}
	src := mustSource(t, w)
	if src.Firing != 2 || src.LastReceivedAt == nil || src.LastError != "" {
		t.Errorf("source %+v", src)
	}
}

func TestAlertRateLimit(t *testing.T) {
	w := newWorld(t)
	_, tok := w.source(alerts.FormatGeneric)
	for i := range alerts.MaxOpenedPerHour {
		w.send(tok, fmt.Sprintf(`{"key":"k%d","title":"t%d"}`, i, i))
	}
	r, err := w.svc.Receive(ctx, tok, []byte(`{"key":"one-more","title":"x"}`))
	if !errors.Is(err, alerts.ErrRateLimited) || outcomes(r) != "rate_limited:" {
		t.Fatalf("over the limit: %v %v", r, err)
	}
	if src := mustSource(t, w); !strings.Contains(src.LastError, "new tickets in an hour") {
		t.Errorf("last error %q", src.LastError)
	}
	// Known alerts still update.
	if got := outcomes(w.send(tok, `{"key":"k0","status":"resolved","title":"t0"}`)); got != "resolved:IT-1" {
		t.Errorf("update while limited: %s", got)
	}
	w.advance(61 * time.Minute)
	if got := outcomes(w.send(tok, `{"key":"one-more","title":"x"}`)); !strings.HasPrefix(got, "created:") {
		t.Errorf("after an hour: %s", got)
	}
}

func TestAlertTokens(t *testing.T) {
	w := newWorld(t)
	src, tok := w.source(alerts.FormatGeneric)
	if !strings.HasPrefix(tok, "lna_") || len(tok) < 40 {
		t.Fatalf("token %q", tok)
	}
	for _, bad := range []string{"", "lna_nope", tok + "x", strings.ToUpper(tok)} {
		if _, err := w.svc.Receive(ctx, bad, []byte(`{"title":"x"}`)); !errors.Is(err, alerts.ErrNotFound) {
			t.Errorf("token %q: %v", bad, err)
		}
	}
	// A body the format can't read is reported, and remembered on the source.
	_, err := w.svc.Receive(ctx, tok, []byte(`{"title":""}`))
	var pe *alerts.ErrPayload
	if !errors.As(err, &pe) {
		t.Errorf("bad body: %v", err)
	}
	if s := mustSource(t, w); s.LastError != "title is required" {
		t.Errorf("last error %q", s.LastError)
	}

	newTok, err := w.svc.RotateToken(ctx, w.admin, w.it, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Receive(ctx, tok, []byte(`{"title":"x"}`)); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("old token after rotate: %v", err)
	}
	w.send(newTok, `{"title":"x"}`)

	// Inactive sources and archived departments don't receive.
	in := alerts.Input{Name: src.Name, Format: src.Format, Requester: w.monitor, Active: false}
	if _, err := w.svc.Update(ctx, w.admin, w.it, src.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Receive(ctx, newTok, []byte(`{"title":"y"}`)); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("inactive: %v", err)
	}
	in.Active = true
	if _, err := w.svc.Update(ctx, w.admin, w.it, src.ID, in); err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE departments SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?`, w.it)
	if _, err := w.svc.Receive(ctx, newTok, []byte(`{"title":"y"}`)); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("archived department: %v", err)
	}
	var tokens int
	_ = w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE details LIKE '%lna_%'`).Scan(&tokens)
	if tokens != 0 {
		t.Error("a token is in the audit log")
	}
}

func TestAlertSourceValidationAndIsolation(t *testing.T) {
	w := newWorld(t)
	for _, tc := range []struct {
		name  string
		in    alerts.Input
		field string
	}{
		{"no name", alerts.Input{Format: "generic", Requester: w.monitor}, "name"},
		{"bad format", alerts.Input{Name: "x", Format: "nagios", Requester: w.monitor}, "format"},
		{"no requester", alerts.Input{Name: "x", Format: "generic"}, "requester_id"},
		{"requester in another department", alerts.Input{Name: "x", Format: "generic", Requester: w.outsider}, "requester_id"},
		{"bad impact", alerts.Input{Name: "x", Format: "generic", Requester: w.monitor, Impact: "huge"}, "impact"},
	} {
		_, _, err := w.svc.Create(ctx, w.admin, w.it, tc.in)
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe[tc.field] == "" {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	src, _ := w.source(alerts.FormatGeneric)
	if _, _, err := w.svc.Create(ctx, w.admin, w.it, alerts.Input{Name: "GENERIC ALERTS", Format: "generic", Requester: w.monitor}); err == nil {
		t.Error("duplicate name accepted")
	}
	// Another department can't see or change it.
	if _, err := w.svc.Get(ctx, w.hr, src.ID); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("Get from HR: %v", err)
	}
	if _, err := w.svc.Alerts(ctx, w.hr, src.ID); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("Alerts from HR: %v", err)
	}
	if _, err := w.svc.RotateToken(ctx, w.admin, w.hr, src.ID); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("Rotate from HR: %v", err)
	}
	if err := w.svc.Delete(ctx, w.admin, w.hr, src.ID); !errors.Is(err, alerts.ErrNotFound) {
		t.Errorf("Delete from HR: %v", err)
	}
	if err := w.svc.Delete(ctx, w.admin, w.it, src.ID); err != nil {
		t.Fatal(err)
	}
}
