// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

type world struct {
	t        *testing.T
	db       *store.DB
	svc      *notify.Service
	disp     *outbox.Dispatcher
	pub      *outbox.Publisher
	actor    audit.Actor
	it, fac  uuid.UUID
	now      time.Time
	mu       sync.Mutex
	allowLAN bool
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := storetest.New(t)
	box, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: db, now: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), allowLAN: true}
	clock := func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
	// httptest listens on 127.0.0.1: tests allow loopback unless told not to.
	allow := func(context.Context) ([]netip.Prefix, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if !w.allowLAN {
			return nil, nil
		}
		return []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, nil
	}
	w.svc = notify.NewService(db, box, allow, clock)
	w.disp = outbox.NewDispatcher(db, outbox.Config{Now: clock, Jitter: func() float64 { return 0 }}, nil)
	for _, s := range w.svc.Sinks() {
		w.disp.Register(s)
	}
	w.pub = outbox.NewPublisher(clock)
	w.it, w.fac = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := db.ExecContext(ctx, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'Facilities', 'facilities', 'FAC')`, w.it, w.fac); err != nil {
		t.Fatal(err)
	}
	w.actor = audit.Actor{Username: "admin"}
	return w
}

func (w *world) advance(d time.Duration) { w.mu.Lock(); w.now = w.now.Add(d); w.mu.Unlock() }

func (w *world) publish(dept uuid.UUID, typ string, vis outbox.Visibility) uuid.UUID {
	w.t.Helper()
	var id uuid.UUID
	err := w.db.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = w.pub.Publish(ctx, tx, dept, typ, vis, map[string]any{"ticket": map[string]any{"key": "IT-1", "number": 1, "title": "Printer jammed"}})
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) run() outbox.Result {
	w.t.Helper()
	r, err := w.disp.RunOnce(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) create(dept uuid.UUID, name, url string, internal bool, events ...string) (notify.Webhook, string) {
	w.t.Helper()
	h, secret, err := w.svc.CreateWebhook(ctx, w.actor, dept, notify.WebhookInput{Name: &name, URL: &url, Events: &events, Internal: &internal})
	if err != nil {
		w.t.Fatalf("CreateWebhook(%s): %v", name, err)
	}
	return h, secret
}

// receiver records requests and answers with status.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	got    []*http.Request
	bodies [][]byte
	status int
}

func newReceiver(t *testing.T, status int) *receiver {
	r := &receiver{status: status}
	r.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.got, r.bodies = append(r.got, req), append(r.bodies, b)
		st := r.status
		r.mu.Unlock()
		if st >= 300 && st < 400 {
			rw.Header().Set("Location", "http://127.0.0.1:1/elsewhere")
		}
		rw.WriteHeader(st)
		_, _ = rw.Write([]byte("nope"))
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.got) }

func ptr[T any](v T) *T { return &v }

func TestValidation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.mu.Lock()
	w.allowLAN = false
	w.mu.Unlock()
	ok := "https://hooks.example.com/in"
	for _, tc := range []struct {
		name  string
		in    notify.WebhookInput
		field string
	}{
		{"blank name", notify.WebhookInput{Name: ptr(" "), URL: &ok, Events: ptr([]string{"ticket.created"})}, "name"},
		{"ftp", notify.WebhookInput{Name: ptr("a"), URL: ptr("ftp://x.example"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"relative", notify.WebhookInput{Name: ptr("a"), URL: ptr("/hook"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"userinfo", notify.WebhookInput{Name: ptr("a"), URL: ptr("https://u:p@x.example/"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"loopback", notify.WebhookInput{Name: ptr("a"), URL: ptr("http://127.0.0.1:8080/"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"metadata", notify.WebhookInput{Name: ptr("a"), URL: ptr("http://169.254.169.254/latest"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"localhost", notify.WebhookInput{Name: ptr("a"), URL: ptr("http://localhost/"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"v6 loopback", notify.WebhookInput{Name: ptr("a"), URL: ptr("http://[::1]/"), Events: ptr([]string{"ticket.created"})}, "url"},
		{"no events", notify.WebhookInput{Name: ptr("a"), URL: &ok, Events: ptr([]string{})}, "events"},
		{"unknown event", notify.WebhookInput{Name: ptr("a"), URL: &ok, Events: ptr([]string{"ticket.deleted"})}, "events"},
		{"sla on public", notify.WebhookInput{Name: ptr("a"), URL: &ok, Events: ptr([]string{"sla.breached"})}, "events"},
	} {
		_, _, err := w.svc.CreateWebhook(ctx, w.actor, w.it, tc.in)
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe[tc.field] == "" {
			t.Errorf("%s: err = %v, want a %s error", tc.name, err, tc.field)
		}
	}
	// SLA events are fine on an internal webhook; names are unique per
	// department, case-insensitively, but not across departments.
	w.create(w.it, "Ops", ok, true, "sla.breached", "sla.breached")
	if _, _, err := w.svc.CreateWebhook(ctx, w.actor, w.it, notify.WebhookInput{Name: ptr("ops"), URL: &ok, Events: ptr([]string{"ticket.created"})}); err == nil {
		t.Error("duplicate name accepted")
	}
	w.create(w.fac, "ops", ok, false, "ticket.created")
}

func TestDepartmentIsolation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h, _ := w.create(w.it, "Chat", "https://hooks.example.com/a", false, "ticket.created")
	if _, err := w.svc.GetWebhook(ctx, w.fac, h.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("get from other dept: %v", err)
	}
	if _, err := w.svc.UpdateWebhook(ctx, w.actor, w.fac, h.ID, notify.WebhookInput{Name: ptr("x")}); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("update from other dept: %v", err)
	}
	if _, err := w.svc.RotateSecret(ctx, w.actor, w.fac, h.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("rotate from other dept: %v", err)
	}
	if err := w.svc.DeleteWebhook(ctx, w.actor, w.fac, h.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("delete from other dept: %v", err)
	}
	if _, err := w.svc.Deliveries(ctx, w.fac, h.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("deliveries from other dept: %v", err)
	}
	if _, err := w.svc.Test(ctx, w.fac, h.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("test from other dept: %v", err)
	}
	if ws, _ := w.svc.Webhooks(ctx, w.fac); len(ws) != 0 {
		t.Errorf("other dept lists %d webhooks", len(ws))
	}
}

func TestDelivery(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rcv := newReceiver(t, http.StatusNoContent)
	other := newReceiver(t, http.StatusOK)
	pub, secret := w.create(w.it, "Public", rcv.URL+"/hook?token=abc", false, "ticket.created", "ticket.message_added")
	w.create(w.it, "Internal", rcv.URL+"/internal", true, "ticket.created")
	w.create(w.fac, "Facilities", other.URL, true, "ticket.created")
	w.create(w.it, "Unsubscribed", other.URL, true, "ticket.assigned")

	pubEvent := w.publish(w.it, "ticket.created", outbox.Public)
	w.publish(w.it, "ticket.message_added", outbox.Internal) // a private note
	w.run()

	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	paths := map[string]int{}
	for _, r := range rcv.got {
		paths[r.URL.Path]++
	}
	// public event → both IT hooks; internal note → only the internal
	// hook, which doesn't subscribe to messages: so nowhere.
	if paths["/hook"] != 1 || paths["/internal"] != 1 || len(rcv.got) != 2 {
		t.Fatalf("deliveries = %v", paths)
	}
	if other.count() != 0 {
		t.Errorf("other department or unsubscribed hook got %d requests", other.count())
	}
	var req *http.Request
	var body []byte
	for i, r := range rcv.got {
		if r.URL.Path == "/hook" {
			req, body = r, rcv.bodies[i]
		}
	}
	h := req.Header
	if h.Get("X-Linnet-Event") != "ticket.created" || h.Get("X-Linnet-Delivery") != pubEvent.String() ||
		h.Get("Content-Type") != "application/json" || h.Get("User-Agent") != "Linnet-Webhook/1" || req.URL.RawQuery != "token=abc" {
		t.Errorf("headers %v query %q", h, req.URL.RawQuery)
	}
	ts, _ := strconv.ParseInt(h.Get("X-Linnet-Timestamp"), 10, 64)
	if !notify.Verify([]byte(secret), ts, body, h.Get("X-Signature")) {
		t.Error("signature doesn't verify")
	}
	var env map[string]any
	if json.Unmarshal(body, &env) != nil || env["type"] != "ticket.created" || env["visibility"] != "public" {
		t.Errorf("body %s", body)
	}
	ds, err := w.svc.Deliveries(ctx, w.it, pub.ID)
	if err != nil || len(ds) != 1 || ds[0].State != "delivered" || ds[0].EventType != "ticket.created" {
		t.Errorf("delivery log %+v, %v", ds, err)
	}
}

// A webhook that turns public after an internal event was queued for it
// must not receive that event.
func TestVisibilityRecheckedAtDelivery(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rcv := newReceiver(t, http.StatusServiceUnavailable)
	h, _ := w.create(w.it, "Ops", rcv.URL, true, "ticket.updated")
	w.publish(w.it, "ticket.updated", outbox.Internal)
	if r := w.run(); r.Retrying != 1 {
		t.Fatalf("first pass %+v", r)
	}
	if _, err := w.svc.UpdateWebhook(ctx, w.actor, w.it, h.ID, notify.WebhookInput{Internal: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	rcv.mu.Lock()
	rcv.status = http.StatusOK
	rcv.mu.Unlock()
	w.advance(time.Hour)
	w.run()
	if n := rcv.count(); n != 1 {
		t.Errorf("internal event reached a now-public webhook: %d requests", n)
	}
}

func TestResponses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status int
		want   string // state after one attempt
	}{
		{200, "delivered"},
		{202, "delivered"},
		{302, "failed"}, // redirects aren't followed
		{400, "failed"},
		{410, "failed"},
		{408, "pending"},
		{429, "pending"},
		{500, "pending"},
		{503, "pending"},
	} {
		w := newWorld(t)
		rcv := newReceiver(t, tc.status)
		h, _ := w.create(w.it, "Hook", rcv.URL, false, "ticket.created")
		w.publish(w.it, "ticket.created", outbox.Public)
		w.run()
		ds, err := w.svc.Deliveries(ctx, w.it, h.ID)
		if err != nil || len(ds) != 1 {
			t.Fatalf("%d: %v %v", tc.status, ds, err)
		}
		if ds[0].State != tc.want {
			t.Errorf("HTTP %d: state %s (%s), want %s", tc.status, ds[0].State, ds[0].LastError, tc.want)
		}
		if tc.status == 302 && rcv.count() != 1 {
			t.Errorf("redirect followed: %d requests", rcv.count())
		}
	}
}

// Names are checked when dialled, not when saved, so DNS rebinding can't
// reach the internal network: "localhost." resolves to loopback.
func TestBlockedAtDial(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rcv := newReceiver(t, http.StatusOK)
	h, _ := w.create(w.it, "Hook", rcv.URL, false, "ticket.created")
	if _, err := w.db.ExecContext(ctx, `UPDATE webhooks SET url = ? WHERE id = ?`, strings.Replace(rcv.URL, "127.0.0.1", "localhost", 1), h.ID); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.allowLAN = false
	w.mu.Unlock()
	if _, err := w.svc.Test(ctx, w.it, h.ID); err == nil || !strings.Contains(err.Error(), "isn't allowed") || rcv.count() != 0 {
		t.Errorf("err %v, requests %d", err, rcv.count())
	}
}

func TestBlockedAfterAllowlistChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rcv := newReceiver(t, http.StatusOK)
	h, _ := w.create(w.it, "Hook", rcv.URL, false, "ticket.created")
	w.mu.Lock()
	w.allowLAN = false
	w.mu.Unlock()
	w.publish(w.it, "ticket.created", outbox.Public)
	w.run()
	ds, _ := w.svc.Deliveries(ctx, w.it, h.ID)
	if rcv.count() != 0 || len(ds) != 1 || ds[0].State != "failed" || !strings.Contains(ds[0].LastError, "isn't allowed") {
		t.Errorf("requests %d, log %+v", rcv.count(), ds)
	}
	if _, err := w.svc.Test(ctx, w.it, h.ID); err == nil || rcv.count() != 0 {
		t.Errorf("test send reached a blocked address: %v", err)
	}
}

func TestDeletedOrInactiveIsGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rcv := newReceiver(t, http.StatusServiceUnavailable)
	a, _ := w.create(w.it, "A", rcv.URL, false, "ticket.created")
	b, _ := w.create(w.it, "B", rcv.URL, false, "ticket.created")
	w.publish(w.it, "ticket.created", outbox.Public)
	w.run()
	if err := w.svc.DeleteWebhook(ctx, w.actor, w.it, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.UpdateWebhook(ctx, w.actor, w.it, b.ID, notify.WebhookInput{Active: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Hour)
	w.run()
	if n := rcv.count(); n != 2 {
		t.Errorf("requests %d, want only the first 2 attempts", n)
	}
	// And an inactive webhook gets no new events.
	w.publish(w.it, "ticket.created", outbox.Public)
	w.run()
	if ds, _ := w.svc.Deliveries(ctx, w.it, b.ID); len(ds) != 1 {
		t.Errorf("inactive webhook routed a new event: %+v", ds)
	}
}

func TestTestAndRotate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rcv := newReceiver(t, http.StatusOK)
	h, old := w.create(w.it, "Hook", rcv.URL, false, "ticket.created")
	secret, err := w.svc.RotateSecret(ctx, w.actor, w.it, h.ID)
	if err != nil || secret == old {
		t.Fatal(err)
	}
	if status, err := w.svc.Test(ctx, w.it, h.ID); err != nil || status != 200 {
		t.Fatalf("Test = %d, %v", status, err)
	}
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	r, body := rcv.got[0], rcv.bodies[0]
	ts, _ := strconv.ParseInt(r.Header.Get("X-Linnet-Timestamp"), 10, 64)
	if r.Header.Get("X-Linnet-Event") != "webhook.test" || !notify.Verify([]byte(secret), ts, body, r.Header.Get("X-Signature")) {
		t.Errorf("test request %v", r.Header)
	}
	if notify.Verify([]byte(old), ts, body, r.Header.Get("X-Signature")) {
		t.Error("old secret still signs")
	}
}
