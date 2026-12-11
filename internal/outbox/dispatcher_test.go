// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package outbox_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
)

var ctx = context.Background()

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

// fakeSink routes every event to its targets and records deliveries.
type fakeSink struct {
	kind string

	mu        sync.Mutex
	targets   map[string]bool  // target → internal; missing: gone
	errs      map[string]error // target → error to return from Deliver
	panics    bool
	onDeliver func()
	got       []string // "target:event type"
	routeErr  error
}

func newSink(kind string, targets map[string]bool) *fakeSink {
	return &fakeSink{kind: kind, targets: targets, errs: map[string]error{}}
}

func (s *fakeSink) Kind() string { return s.kind }

func (s *fakeSink) Routes(_ context.Context, _ outbox.Event) ([]outbox.Route, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routeErr != nil {
		return nil, s.routeErr
	}
	var out []outbox.Route
	for t, internal := range s.targets {
		out = append(out, outbox.Route{Target: t, Internal: internal})
	}
	return out, nil
}

func (s *fakeSink) Lookup(_ context.Context, target string) (outbox.Route, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	internal, ok := s.targets[target]
	if !ok {
		return outbox.Route{}, outbox.ErrGone
	}
	return outbox.Route{Target: target, Internal: internal}, nil
}

func (s *fakeSink) Deliver(_ context.Context, target string, e outbox.Event) error {
	s.mu.Lock()
	f, panics, err := s.onDeliver, s.panics, s.errs[target]
	s.mu.Unlock()
	if f != nil {
		f()
	}
	if panics {
		panic("boom")
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, target+":"+e.Type)
	return nil
}

func (s *fakeSink) delivered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.got)
	slices.Sort(out)
	return out
}

func (s *fakeSink) set(f func(*fakeSink)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

type env struct {
	t     *testing.T
	db    *store.DB
	clock *clock
	pub   *outbox.Publisher
	it    uuid.UUID
	fac   uuid.UUID
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, db: storetest.New(t), clock: &clock{t: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}}
	e.pub = outbox.NewPublisher(e.clock.Now)
	e.it, e.fac = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'Facilities', 'facilities', 'FAC')`, e.it, e.fac)
	return e
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(ctx, q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) dispatcher(sinks ...outbox.Sink) *outbox.Dispatcher {
	d := outbox.NewDispatcher(e.db, outbox.Config{Now: e.clock.Now, Jitter: func() float64 { return 0 }}, nil)
	for _, s := range sinks {
		d.Register(s)
	}
	return d
}

func (e *env) publish(typ string, vis outbox.Visibility) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.db.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = e.pub.Publish(ctx, tx, e.it, typ, vis, map[string]any{"hello": "world"})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

type delivery struct {
	Target        string
	Attempts      int
	NextAttemptAt time.Time
	LastError     sql.NullString
	Delivered     bool
	Failed        bool
}

func (e *env) deliveries() map[string]delivery {
	e.t.Helper()
	rows, err := e.db.QueryContext(ctx, `SELECT target, attempts, next_attempt_at, last_error, delivered_at IS NOT NULL, failed_at IS NOT NULL FROM outbox_deliveries`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]delivery{}
	for rows.Next() {
		var d delivery
		if err := rows.Scan(&d.Target, &d.Attempts, &d.NextAttemptAt, &d.LastError, &d.Delivered, &d.Failed); err != nil {
			e.t.Fatal(err)
		}
		out[d.Target] = d
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) eventIDs() []uuid.UUID {
	e.t.Helper()
	rows, err := e.db.QueryContext(ctx, `SELECT id FROM outbox_events ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) run(d *outbox.Dispatcher) outbox.Result {
	e.t.Helper()
	res, err := d.RunOnce(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func TestPublish(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	t.Run("writes the envelope", func(t *testing.T) {
		id := e.publish("ticket.created", outbox.Internal)
		var typ, vis, payload string
		var dept uuid.UUID
		if err := e.db.QueryRowContext(ctx, `SELECT type, visibility, department_id, payload FROM outbox_events WHERE id = ?`, id).Scan(&typ, &vis, &dept, &payload); err != nil {
			t.Fatal(err)
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"version": float64(1), "id": id.String(), "type": "ticket.created",
			"occurred_at": "2026-12-10T09:00:00.000000Z", "department_id": e.it.String(),
			"visibility": "internal", "data": map[string]any{"hello": "world"},
		}
		for k, v := range want {
			if got := env[k]; !jsonEqual(got, v) {
				t.Errorf("%s = %v, want %v", k, got, v)
			}
		}
		if typ != "ticket.created" || vis != "internal" || dept != e.it {
			t.Errorf("row = %s %s %s", typ, vis, dept)
		}
	})

	t.Run("nothing survives a rollback", func(t *testing.T) {
		var id uuid.UUID
		boom := errors.New("boom")
		err := e.db.InTx(ctx, func(tx *sql.Tx) error {
			id, _ = e.pub.Publish(ctx, tx, e.it, "ticket.updated", outbox.Public, map[string]any{})
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		var n int
		if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox_events WHERE id = ?`, id).Scan(&n); err != nil || n != 0 {
			t.Errorf("rolled-back event exists: %d, %v", n, err)
		}
	})

	t.Run("rejects bad input", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			dept uuid.UUID
			typ  string
			vis  outbox.Visibility
			data any
		}{
			{"no department", uuid.Nil, "ticket.created", outbox.Public, map[string]any{}},
			{"bad type", e.it, "Ticket Created", outbox.Public, map[string]any{}},
			{"no visibility", e.it, "ticket.created", "", map[string]any{}},
			{"unknown visibility", e.it, "ticket.created", "everyone", map[string]any{}},
			{"unencodable data", e.it, "ticket.created", outbox.Public, map[string]any{"f": func() {}}},
			{"unknown department", uuid.Must(uuid.NewV7()), "ticket.created", outbox.Public, map[string]any{}},
		} {
			err := e.db.InTx(ctx, func(tx *sql.Tx) error {
				_, err := e.pub.Publish(ctx, tx, tc.dept, tc.typ, tc.vis, tc.data)
				return err
			})
			if err == nil {
				t.Errorf("%s: published", tc.name)
			}
		}
		if _, err := e.pub.Publish(ctx, nil, e.it, "ticket.created", outbox.Public, nil); err == nil {
			t.Error("published without a transaction")
		}
	})
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// The project's hard rule: internal events never reach a non-internal
// target.
func TestInternalEventsOnlyReachInternalTargets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		vis  outbox.Visibility
		want []string
	}{
		{outbox.Public, []string{"client-channel:ticket.message_added", "tech-room:ticket.message_added"}},
		{outbox.Internal, []string{"tech-room:ticket.message_added"}},
	} {
		t.Run(string(tc.vis), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			sink := newSink("webhook", map[string]bool{"tech-room": true, "client-channel": false})
			d := e.dispatcher(sink)
			e.publish("ticket.message_added", tc.vis)
			res := e.run(d)
			if res.Dispatched != 1 || res.Delivered != len(tc.want) {
				t.Errorf("result = %+v", res)
			}
			if got := sink.delivered(); !slices.Equal(got, tc.want) {
				t.Errorf("delivered %v, want %v", got, tc.want)
			}
			if tc.vis == outbox.Internal {
				if _, ok := e.deliveries()["client-channel"]; ok {
					t.Error("internal event has a delivery row for a public target")
				}
			}
		})
	}
}

func TestTargetThatStopsBeingInternalGetsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("matrix", map[string]bool{"room": true})
	sink.errs["room"] = errors.New("503") // first attempt fails, so a retry is pending
	d := e.dispatcher(sink)
	e.publish("ticket.message_added", outbox.Internal)
	e.run(d)

	sink.set(func(s *fakeSink) { s.targets["room"] = false; delete(s.errs, "room") })
	e.clock.Add(time.Hour)
	res := e.run(d)
	if res.Failed != 1 || len(sink.delivered()) != 0 {
		t.Errorf("result = %+v, delivered %v", res, sink.delivered())
	}
	if got := e.deliveries()["room"]; !got.Failed || got.LastError.String != "internal event; target is no longer internal" {
		t.Errorf("delivery = %+v", got)
	}
}

func TestRetries(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"flaky": false, "ok": false})
	sink.errs["flaky"] = errors.New("connection refused")
	d := e.dispatcher(sink)
	start := e.clock.Now()
	e.publish("ticket.created", outbox.Public)

	// One broken target doesn't hold back the others.
	res := e.run(d)
	if res.Delivered != 1 || res.Retrying != 1 {
		t.Fatalf("result = %+v", res)
	}
	got := e.deliveries()["flaky"]
	if got.Attempts != 1 || !got.NextAttemptAt.Equal(start.Add(30*time.Second)) || got.LastError.String != "connection refused" {
		t.Errorf("after 1 attempt: %+v", got)
	}

	// Not due yet.
	e.clock.Add(29 * time.Second)
	if res := e.run(d); res.Retrying+res.Delivered+res.Failed != 0 {
		t.Errorf("retried early: %+v", res)
	}
	e.clock.Add(time.Second)
	e.run(d)
	if got := e.deliveries()["flaky"]; got.Attempts != 2 || !got.NextAttemptAt.Equal(e.clock.Now().Add(time.Minute)) {
		t.Errorf("after 2 attempts: %+v", got)
	}

	// Recovers.
	sink.set(func(s *fakeSink) { delete(s.errs, "flaky") })
	e.clock.Add(time.Minute)
	if res := e.run(d); res.Delivered != 1 {
		t.Errorf("result = %+v", res)
	}
	if got := e.deliveries()["flaky"]; !got.Delivered || got.LastError.Valid || got.Attempts != 3 {
		t.Errorf("after recovery: %+v", got)
	}
	if got := sink.delivered(); !slices.Equal(got, []string{"flaky:ticket.created", "ok:ticket.created"}) {
		t.Errorf("delivered %v", got)
	}
}

func TestGivesUpAfter24Hours(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"down": false})
	sink.errs["down"] = errors.New("timeout")
	d := e.dispatcher(sink)
	start := e.clock.Now()
	e.publish("ticket.created", outbox.Public)

	attempts := 0
	for i := 0; i < 100; i++ {
		res := e.run(d)
		attempts += res.Retrying + res.Failed
		if res.Failed == 1 {
			break
		}
		e.clock.Add(time.Hour) // the backoff never exceeds an hour
	}
	got := e.deliveries()["down"]
	if !got.Failed || got.Attempts != attempts {
		t.Fatalf("delivery = %+v after %d attempts", got, attempts)
	}
	if elapsed := e.clock.Now().Sub(start); elapsed > 24*time.Hour {
		t.Errorf("kept trying for %v", elapsed)
	}
	if attempts < 20 {
		t.Errorf("gave up after only %d attempts", attempts)
	}
	if want := "gave up after"; len(got.LastError.String) < len(want) || got.LastError.String[:len(want)] != want {
		t.Errorf("last_error = %q", got.LastError.String)
	}
}

func TestFailsAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		setup   func(*fakeSink)
		wantErr string
	}{
		{"permanent error", func(s *fakeSink) { s.errs["t"] = outbox.Permanent(errors.New("404 not found")) }, "404 not found"},
		{"target removed", func(s *fakeSink) { delete(s.targets, "t") }, "target removed or disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			sink := newSink("webhook", map[string]bool{"t": false})
			d := e.dispatcher(sink)
			e.publish("ticket.created", outbox.Public)
			if _, err := d.FanOut(ctx); err != nil {
				t.Fatal(err)
			}
			sink.set(tc.setup)
			res := e.run(d)
			if res.Failed != 1 {
				t.Errorf("result = %+v", res)
			}
			if got := e.deliveries()["t"]; !got.Failed || got.Attempts != 1 || got.LastError.String != tc.wantErr {
				t.Errorf("delivery = %+v", got)
			}
		})
	}
}

func TestUnregisteredSinkFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.publish("ticket.created", outbox.Public)
	if _, err := e.dispatcher(newSink("email", map[string]bool{"req": false})).FanOut(ctx); err != nil {
		t.Fatal(err)
	}
	// Restarted without the email sink (disabled, or a downgrade).
	res := e.run(e.dispatcher())
	if got := e.deliveries()["req"]; res.Failed != 1 || !got.Failed || got.LastError.String != `no "email" sink is registered` {
		t.Errorf("result %+v, delivery %+v", res, got)
	}
}

func TestPanickingSinkIsRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"t": false})
	sink.panics = true
	d := e.dispatcher(sink)
	e.publish("ticket.created", outbox.Public)
	if res := e.run(d); res.Retrying != 1 {
		t.Errorf("result = %+v", res)
	}
	if got := e.deliveries()["t"]; got.LastError.String != "sink panicked: boom" {
		t.Errorf("delivery = %+v", got)
	}
}

// Shutting down mid-delivery leaves the delivery leased; it's retried
// once the lease runs out (at least once).
func TestInterruptedDeliveryIsRetriedAfterTheLease(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"t": false})
	d := e.dispatcher(sink)
	e.publish("ticket.created", outbox.Public)

	runCtx, cancel := context.WithCancel(ctx)
	sink.onDeliver = cancel
	sink.errs["t"] = context.Canceled
	if _, err := d.RunOnce(runCtx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	got := e.deliveries()["t"]
	if got.Attempts != 1 || got.Delivered || got.Failed || got.LastError.Valid {
		t.Fatalf("after interruption: %+v", got)
	}
	sink.set(func(s *fakeSink) { s.onDeliver = nil; delete(s.errs, "t") })

	e.clock.Add(time.Minute) // still leased
	if res := e.run(d); res.Delivered != 0 {
		t.Errorf("delivered during the lease: %+v", res)
	}
	e.clock.Add(time.Minute)
	if res := e.run(d); res.Delivered != 1 {
		t.Errorf("not delivered after the lease: %+v", res)
	}
}

func TestFanOutWaitsWhenRoutingFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"t": false})
	sink.routeErr = errors.New("database is locked")
	d := e.dispatcher(sink)
	e.publish("ticket.created", outbox.Public)
	if _, err := d.RunOnce(ctx); err == nil {
		t.Error("no error")
	}
	sink.set(func(s *fakeSink) { s.routeErr = nil })
	if res := e.run(d); res.Dispatched != 1 || res.Delivered != 1 {
		t.Errorf("result = %+v", res)
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"t": false})
	d := e.dispatcher(sink)

	done := e.publish("ticket.created", outbox.Public)
	e.run(d)
	sink.set(func(s *fakeSink) { s.errs["t"] = errors.New("down") })
	stuck := e.publish("ticket.updated", outbox.Public)
	e.run(d)
	// Keep the stuck delivery pending past retention (as if MaxAge were
	// longer), so only "finished" decides.
	far := store.FormatTime(e.clock.Now().Add(365 * 24 * time.Hour))
	e.exec(`UPDATE outbox_deliveries SET next_attempt_at = ?, expires_at = ? WHERE event_id = ?`, far, far, stuck)
	e.clock.Add(29 * 24 * time.Hour)
	recent := e.publish("ticket.updated", outbox.Public)
	e.run(d)
	e.clock.Add(2 * 24 * time.Hour)
	n, err := d.Prune(ctx)
	if err != nil {
		t.Fatal(err)
	}
	left := e.eventIDs()
	if n != 1 || !slices.Equal(left, []uuid.UUID{stuck, recent}) {
		t.Errorf("pruned %d; left %v, want %v (pruned %v)", n, left, []uuid.UUID{stuck, recent}, done)
	}
	var orphans int
	if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox_deliveries WHERE event_id = ?`, done).Scan(&orphans); err != nil || orphans != 0 {
		t.Errorf("deliveries of a pruned event: %d, %v", orphans, err)
	}
}

func TestStats(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sink := newSink("webhook", map[string]bool{"a": false, "b": false, "c": false})
	sink.errs["b"] = errors.New("down")
	sink.errs["c"] = outbox.Permanent(errors.New("gone"))
	d := e.dispatcher(sink)
	e.publish("ticket.created", outbox.Public)
	e.run(d)
	s, err := d.Stats(ctx)
	if err != nil || s != (outbox.Stats{Pending: 1, Failed: 1}) {
		t.Errorf("stats = %+v, %v", s, err)
	}
}

func TestSchema(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.publish("ticket.created", outbox.Public)

	for _, tc := range []struct {
		name string
		q    string
		args []any
		want store.Constraint
	}{
		{"payload is immutable", `UPDATE outbox_events SET payload = '{}' WHERE id = ?`, []any{id}, store.Trigger},
		{"visibility is immutable", `UPDATE outbox_events SET visibility = 'public' WHERE id = ?`, []any{id}, store.Trigger},
		{"delivery in another department", `INSERT INTO outbox_deliveries (id, event_id, department_id, sink, target, next_attempt_at, expires_at) VALUES (?, ?, ?, 'webhook', 't', ?, ?)`,
			[]any{uuid.Must(uuid.NewV7()), id, e.fac, store.FormatTime(e.clock.Now()), store.FormatTime(e.clock.Now())}, store.ForeignKey},
		{"bad sink kind", `INSERT INTO outbox_deliveries (id, event_id, department_id, sink, target, next_attempt_at, expires_at) VALUES (?, ?, ?, 'Web Hook', 't', ?, ?)`,
			[]any{uuid.Must(uuid.NewV7()), id, e.it, store.FormatTime(e.clock.Now()), store.FormatTime(e.clock.Now())}, store.Check},
		{"bad visibility", `INSERT INTO outbox_events (id, department_id, type, visibility, payload) VALUES (?, ?, 'ticket.created', 'everyone', '{}')`,
			[]any{uuid.Must(uuid.NewV7()), e.it}, store.Check},
		{"bad type", `INSERT INTO outbox_events (id, department_id, type, visibility, payload) VALUES (?, ?, 'ticket..created', 'public', '{}')`,
			[]any{uuid.Must(uuid.NewV7()), e.it}, store.Check},
		{"payload not an object", `INSERT INTO outbox_events (id, department_id, type, visibility, payload) VALUES (?, ?, 'ticket.created', 'public', '[]')`,
			[]any{uuid.Must(uuid.NewV7()), e.it}, store.Check},
	} {
		_, err := e.db.ExecContext(ctx, tc.q, tc.args...)
		if got := store.ConstraintOf(err); got != tc.want {
			t.Errorf("%s: %v (kind %d), want kind %d", tc.name, err, got, tc.want)
		}
	}
	// Dispatching is the one allowed change.
	e.exec(`UPDATE outbox_events SET dispatched_at = ? WHERE id = ?`, store.FormatTime(e.clock.Now()), id)
}

func TestRegisterRejectsBadSinks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tc := range []struct {
		name  string
		sinks []outbox.Sink
	}{
		{"bad kind", []outbox.Sink{newSink("Web-Hook", nil)}},
		{"duplicate", []outbox.Sink{newSink("webhook", nil), newSink("webhook", nil)}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", tc.name)
				}
			}()
			e.dispatcher(tc.sinks...)
		}()
	}
}
