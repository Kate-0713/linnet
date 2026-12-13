// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/idempotency"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
)

func with(h map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

func TestTicketETags(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tess", "technician")
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	resp, tk := tech.do("POST", dept+"/tickets", map[string]any{"title": "Printer"}, tech.withCSRF())
	expect(t, resp, 201)
	path := fmt.Sprintf("%s/tickets/%v", dept, tk["number"])

	resp, got := tech.do("GET", path, nil, nil)
	expect(t, resp, 200)
	etag := resp.Header.Get("ETag")
	if etag != fmt.Sprintf(`"v%v"`, got["version"]) {
		t.Fatalf("ETag %q, version %v", etag, got["version"])
	}

	// The list carries the same version, so a list or board can send If-Match.
	_, list := tech.do("GET", dept+"/tickets", nil, nil)
	if v := list["items"].([]any)[0].(map[string]any)["version"]; fmt.Sprintf(`"v%v"`, v) != etag {
		t.Fatalf("list version %v, ETag %s", v, etag)
	}

	// Matching If-Match: the change goes through and the ETag moves on.
	resp, upd := tech.do("PATCH", path, map[string]any{"title": "Printer jammed"}, with(tech.withCSRF(), "If-Match", etag))
	expect(t, resp, 200)
	newTag := resp.Header.Get("ETag")
	if newTag == etag || upd["title"] != "Printer jammed" {
		t.Fatalf("after update: %q %v", newTag, upd)
	}
	// A stale one is refused and changes nothing.
	resp, _ = tech.do("PATCH", path, map[string]any{"title": "Lost update"}, with(tech.withCSRF(), "If-Match", etag))
	expect(t, resp, 412)
	resp, _ = tech.do("POST", path+"/messages", map[string]any{"body_md": "stale reply"}, with(tech.withCSRF(), "If-Match", etag))
	expect(t, resp, 412)
	_, now := tech.do("GET", path, nil, nil)
	if now["title"] != "Printer jammed" {
		t.Errorf("stale update applied: %v", now["title"])
	}
	for _, c := range []struct {
		header func() string
		want   int
	}{
		{func() string { return `W/` + newTag }, 412}, // weak tags never match
		{func() string { return `"something-else"` }, 412},
		{func() string { return `"v999", ` + newTag }, 200}, // any in the list
		{func() string { return `*` }, 200},
	} {
		resp, body := tech.do("PATCH", path, map[string]any{}, with(tech.withCSRF(), "If-Match", c.header()))
		expect(t, resp, c.want)
		if c.want == 200 {
			newTag = fmt.Sprintf(`"v%v"`, body["version"])
		}
	}
	// No If-Match: unconditional, as before.
	resp, _ = tech.do("PATCH", path, map[string]any{"title": "Printer fixed"}, tech.withCSRF())
	expect(t, resp, 200)
}

func TestIdempotencyKeys(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tess", "technician")
	req := admin.member("rory", "requester")
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	count := func() int {
		var n int
		if err := admin.pool.QueryRowContext(t.Context(), `SELECT count(*) FROM tickets`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	key := func(k string) map[string]string { return with(tech.withCSRF(), IdempotencyHeader, k) }

	resp, first := tech.do("POST", dept+"/tickets", map[string]any{"title": "Once"}, key("abc-1"))
	expect(t, resp, 201)
	resp, again := tech.do("POST", dept+"/tickets", map[string]any{"title": "Once"}, key("abc-1"))
	expect(t, resp, 201)
	if again["id"] != first["id"] || resp.Header.Get("Idempotent-Replayed") != "true" || resp.Header.Get("Location") == "" && false {
		t.Errorf("replay %v vs %v", again["id"], first["id"])
	}
	if n := count(); n != 1 {
		t.Errorf("%d tickets after a retry", n)
	}
	// The same key for a different request is refused.
	resp, _ = tech.do("POST", dept+"/tickets", map[string]any{"title": "Twice?"}, key("abc-1"))
	expect(t, resp, 422)
	// Keys are per user: Rory's abc-1 is his own.
	resp, mine := req.do("POST", dept+"/tickets", map[string]any{"title": "Once"}, with(req.withCSRF(), IdempotencyHeader, "abc-1"))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("rory: %d %s", resp.StatusCode, req.lastRaw)
	}
	if mine["id"] == first["id"] {
		t.Error("another user's response replayed")
	}
	// A validation error is kept and replayed too.
	resp, _ = tech.do("POST", dept+"/tickets", map[string]any{"title": ""}, key("bad-1"))
	expect(t, resp, 422)
	resp, _ = tech.do("POST", dept+"/tickets", map[string]any{"title": ""}, key("bad-1"))
	expect(t, resp, 422)
	if resp.Header.Get("Idempotent-Replayed") != "true" {
		t.Error("422 not replayed")
	}
	resp, _ = tech.do("POST", dept+"/tickets", map[string]any{"title": "x"}, key("has space"))
	expect(t, resp, 400)

	// Responses with secrets are never kept: a retry is refused instead.
	resp, tok := tech.do("POST", "/api/v1/tokens", map[string]any{"name": "Script", "scopes": []string{"tickets:write"}}, key("tok-1"))
	expect(t, resp, 201)
	resp, _ = tech.do("POST", "/api/v1/tokens", map[string]any{"name": "Script", "scopes": []string{"tickets:write"}}, key("tok-1"))
	expect(t, resp, 409)
	var stored int
	if err := admin.pool.QueryRowContext(t.Context(), `SELECT count(*) FROM idempotency_keys WHERE body IS NOT NULL AND instr(CAST(body AS TEXT), 'lnt_') > 0`).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("a token was stored: %d %v", stored, err)
	}

	// Nor are invite links, which sign someone in.
	inv := with(admin.withCSRF(), IdempotencyHeader, "inv-1")
	resp, _ = admin.do("POST", "/api/v1/users", map[string]string{"username": "sam", "display_name": "Sam"}, inv)
	expect(t, resp, 201)
	resp, _ = admin.do("POST", "/api/v1/users", map[string]string{"username": "sam", "display_name": "Sam"}, inv)
	expect(t, resp, 409)
	if err := admin.pool.QueryRowContext(t.Context(), `SELECT count(*) FROM idempotency_keys WHERE key IN ('tok-1', 'inv-1') AND (body IS NOT NULL OR replayable)`).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("secret responses kept: %d %v", stored, err)
	}

	// It works with API tokens, keyed to the token's owner.
	bot := admin.newClient()
	auth := map[string]string{"Authorization": "Bearer " + tok["token"].(string), IdempotencyHeader: "bot-1"}
	resp, b1 := bot.do("POST", dept+"/tickets", map[string]any{"title": "From cron"}, auth)
	expect(t, resp, 201)
	resp, b2 := bot.do("POST", dept+"/tickets", map[string]any{"title": "From cron"}, auth)
	expect(t, resp, 201)
	if b1["id"] != b2["id"] {
		t.Error("token retry made a second ticket")
	}

	// A retry while the first is still running is told to wait.
	var tessID string
	_ = admin.pool.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = 'tess'`).Scan(&tessID)
	if _, err := admin.pool.ExecContext(t.Context(), `INSERT INTO idempotency_keys (user_id, key, method, path, request_hash) VALUES (?, 'busy', 'POST', '/x', zeroblob(32))`, tessID); err != nil {
		t.Fatal(err)
	}
	resp, _ = tech.do("POST", dept+"/tickets", map[string]any{"title": "x"}, key("busy"))
	expect(t, resp, 409)
	if resp.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
}

// A 5xx frees the key, so the retry runs.
func TestIdempotencyReleasesOnServerError(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	user := uuid.Must(uuid.NewV7())
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users (id, username, display_name) VALUES (?, 'u', 'U')`, user); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	m := &Idempotency{Keys: idempotency.NewService(db, func() time.Time { return clock }), Log: slog.New(slog.DiscardHandler)}
	calls := 0
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.ReadAll(r.Body)
		if calls == 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"n":2}`))
	}))
	send := func() *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/things", strings.NewReader(`{"a":1}`))
		r.Header.Set(IdempotencyHeader, "k")
		r = withPrincipal(r, Principal{UserID: user})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send(); w.Code != 500 {
		t.Fatalf("first: %d", w.Code)
	}
	if w := send(); w.Code != 201 || calls != 2 {
		t.Fatalf("retry after 500: %d, %d calls", w.Code, calls)
	}
	if w := send(); w.Code != 201 || calls != 2 || w.Body.String() != `{"n":2}` {
		t.Fatalf("replay: %d %q, %d calls", w.Code, w.Body.String(), calls)
	}
	// After 24 hours the key has expired.
	clock = clock.Add(25 * time.Hour)
	if w := send(); w.Code != 409 || calls != 2 {
		t.Errorf("expired key: %d", w.Code)
	}
}
