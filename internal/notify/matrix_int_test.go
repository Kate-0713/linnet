// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify_test

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/validate"
)

// homeserver is a fake Matrix client-server API.
type homeserver struct {
	*httptest.Server
	mu     sync.Mutex
	paths  []string
	auths  []string
	bodies []map[string]any
	status []int // answers in turn; the last repeats
	reply  string
}

var trustOnce sync.Once

func newHomeserver(t *testing.T, status ...int) *homeserver {
	h := &homeserver{status: status}
	h.Server = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		h.mu.Lock()
		h.paths = append(h.paths, r.Method+" "+r.URL.EscapedPath())
		h.auths = append(h.auths, r.Header.Get("Authorization"))
		h.bodies = append(h.bodies, body)
		st := h.status[min(len(h.paths)-1, len(h.status)-1)]
		reply := h.reply
		h.mu.Unlock()
		rw.WriteHeader(st)
		if reply == "" {
			reply = `{"event_id":"$x"}`
		}
		_, _ = rw.Write([]byte(reply))
	}))
	t.Cleanup(h.Close)
	// Every test server's certificate is the same httptest one.
	trustOnce.Do(func() {
		pool := x509.NewCertPool()
		pool.AddCert(h.Certificate())
		notify.TrustForTests(pool)
	})
	return h
}

func (w *world) room(name, hs string, internal bool, events ...string) notify.Webhook {
	w.t.Helper()
	h, secret, err := w.svc.CreateWebhook(ctx, w.actor, w.it, notify.WebhookInput{
		Kind: ptr(notify.KindMatrix), Name: &name, URL: &hs, Room: ptr("!ops:example.org"),
		AccessToken: ptr("syt_bot_token"), Events: &events, Internal: &internal,
	})
	if err != nil {
		w.t.Fatalf("create room: %v", err)
	}
	if secret != "" {
		w.t.Error("a Matrix room returned a secret")
	}
	return h
}

func fieldErr(err error, field string) bool {
	var fe validate.FieldErrors
	return errors.As(err, &fe) && fe[field] != ""
}

func TestMatrixValidation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	base := notify.WebhookInput{Kind: ptr(notify.KindMatrix), Name: ptr("Ops"), URL: ptr("https://matrix.example.org"),
		Room: ptr("!ops:example.org"), AccessToken: ptr("syt_x"), Events: ptr([]string{"ticket.created"})}
	with := func(f func(*notify.WebhookInput)) notify.WebhookInput { in := base; f(&in); return in }
	for _, tc := range []struct {
		name  string
		in    notify.WebhookInput
		field string
	}{
		{"http", with(func(i *notify.WebhookInput) { i.URL = ptr("http://matrix.example.org") }), "url"},
		{"api path", with(func(i *notify.WebhookInput) { i.URL = ptr("https://m.example.org/_matrix/client/v3") }), "url"},
		{"alias", with(func(i *notify.WebhookInput) { i.Room = ptr("#ops:example.org") }), "room"},
		{"no room", with(func(i *notify.WebhookInput) { i.Room = nil }), "room"},
		{"no token", with(func(i *notify.WebhookInput) { i.AccessToken = nil }), "access_token"},
		{"bad token", with(func(i *notify.WebhookInput) { i.AccessToken = ptr("a b") }), "access_token"},
		{"bad kind", with(func(i *notify.WebhookInput) { i.Kind = ptr("slack") }), "kind"},
		{"token on generic", with(func(i *notify.WebhookInput) { i.Kind = nil }), "access_token"},
	} {
		if _, _, err := w.svc.CreateWebhook(ctx, w.actor, w.it, tc.in); !fieldErr(err, tc.field) {
			t.Errorf("%s: err = %v, want a %s error", tc.name, err, tc.field)
		}
	}
	h, _, err := w.svc.CreateWebhook(ctx, w.actor, w.it, with(func(i *notify.WebhookInput) { i.URL = ptr("https://matrix.example.org/") }))
	if err != nil || h.URL != "https://matrix.example.org" || h.Room != "!ops:example.org" {
		t.Fatalf("create: %+v, %v", h, err)
	}
	// A stored token never goes to a host it wasn't entered for.
	if _, err := w.svc.UpdateWebhook(ctx, w.actor, w.it, h.ID, notify.WebhookInput{URL: ptr("https://evil.example.net")}); !fieldErr(err, "access_token") {
		t.Errorf("homeserver change without token: %v", err)
	}
	if _, err := w.svc.UpdateWebhook(ctx, w.actor, w.it, h.ID, notify.WebhookInput{URL: ptr("https://m2.example.org"), AccessToken: ptr("syt_new")}); err != nil {
		t.Errorf("homeserver change with token: %v", err)
	}
	if _, err := w.svc.UpdateWebhook(ctx, w.actor, w.it, h.ID, notify.WebhookInput{Kind: ptr(notify.KindGeneric)}); !fieldErr(err, "kind") {
		t.Errorf("kind change: %v", err)
	}
	if _, err := w.svc.RotateSecret(ctx, w.actor, w.it, h.ID); !fieldErr(err, "access_token") {
		t.Errorf("rotate on Matrix: %v", err)
	}
	// The database refuses a Matrix row without a room, or over http.
	if _, err := w.db.ExecContext(ctx, `UPDATE webhooks SET matrix_room = NULL WHERE id = ?`, h.ID); err == nil {
		t.Error("matrix row without a room accepted")
	}
	if _, err := w.db.ExecContext(ctx, `UPDATE webhooks SET url = 'http://m.example.org' WHERE id = ?`, h.ID); err == nil {
		t.Error("matrix row over http accepted")
	}
}

func TestMatrixDelivery(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.svc.SetBaseURL(&url.URL{Scheme: "https", Host: "help.example.org"})
	hs := newHomeserver(t, http.StatusServiceUnavailable, http.StatusOK)
	room := w.room("Ops", hs.URL, false, "ticket.created", "ticket.message_added")
	rcv := newReceiver(t, http.StatusOK)
	w.create(w.it, "Generic", rcv.URL, false, "ticket.created")

	ev := w.publish(w.it, "ticket.created", outbox.Public)
	w.publish(w.it, "ticket.message_added", outbox.Internal) // a private note: public room mustn't get it
	if r := w.run(); r.Retrying != 1 {
		t.Fatalf("first pass %+v", r)
	}
	w.advance(time.Hour)
	w.run()

	hs.mu.Lock()
	defer hs.mu.Unlock()
	want := "PUT /_matrix/client/v3/rooms/%21ops:example.org/send/m.room.message/linnet-" + ev.String()
	if len(hs.paths) != 2 || hs.paths[0] != want || hs.paths[1] != want {
		t.Fatalf("requests %v, want the same transaction twice: %s", hs.paths, want)
	}
	if hs.auths[1] != "Bearer syt_bot_token" {
		t.Errorf("auth %q", hs.auths[1])
	}
	b := hs.bodies[1]
	if b["msgtype"] != "m.notice" || b["format"] != "org.matrix.custom.html" || b["m.mentions"] == nil {
		t.Errorf("body %v", b)
	}
	if !strings.Contains(b["formatted_body"].(string), `href="https://help.example.org/it/tickets/IT-1"`) {
		t.Errorf("no ticket link: %v", b["formatted_body"])
	}
	if rcv.count() != 1 {
		t.Errorf("generic webhook got %d requests", rcv.count())
	}
	ds, _ := w.svc.Deliveries(ctx, w.it, room.ID)
	if len(ds) != 1 || ds[0].State != "delivered" || ds[0].Attempts != 2 {
		t.Errorf("log %+v", ds)
	}
}

func TestMatrixErrors(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	hs := newHomeserver(t, http.StatusForbidden)
	hs.reply = `{"errcode":"M_FORBIDDEN","error":"User not in room"}`
	room := w.room("Ops", hs.URL, true, "sla.breached")
	w.publish(w.it, "sla.breached", outbox.Internal)
	w.run()
	ds, _ := w.svc.Deliveries(ctx, w.it, room.ID)
	if len(ds) != 1 || ds[0].State != "failed" || !strings.Contains(ds[0].LastError, "member of the room") {
		t.Errorf("log %+v", ds)
	}
	if strings.Contains(ds[0].LastError, "syt_") {
		t.Error("token in the delivery log")
	}
	status, err := w.svc.Test(ctx, w.it, room.ID)
	if status != 403 || err == nil || !outbox.IsPermanent(err) {
		t.Errorf("Test = %d, %v", status, err)
	}
	hs.mu.Lock()
	last := hs.paths[len(hs.paths)-1]
	hs.mu.Unlock()
	if !strings.Contains(last, "/send/m.room.message/linnet-test-") {
		t.Errorf("test path %s", last)
	}

	// Blocked addresses: the same guard as webhooks.
	w.mu.Lock()
	w.allowLAN = false
	w.mu.Unlock()
	if _, err := w.svc.Test(ctx, w.it, room.ID); err == nil || !strings.Contains(err.Error(), "isn't allowed") {
		t.Errorf("blocked test: %v", err)
	}
}

func isPermanent(err error) bool { return outbox.IsPermanent(err) }
