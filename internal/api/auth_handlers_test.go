// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/alerts"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/backupjob"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/idempotency"
	"github.com/kate-0713/linnet/internal/inbound"
	"github.com/kate-0713/linnet/internal/kb"
	"github.com/kate-0713/linnet/internal/metrics"
	"github.com/kate-0713/linnet/internal/metrics/metricsdb"
	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/release"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/sso"
	"github.com/kate-0713/linnet/internal/storage"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/tokens"
	"github.com/kate-0713/linnet/internal/update"
)

const testPassword = "correct horse battery staple"

// testClock is a settable clock shared by the service and the test.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type harness struct {
	t      *testing.T
	clock  *testClock
	srv    *httptest.Server
	client *http.Client
	svc    *auth.Service
	rbac   *rbac.Store
	pool   *store.DB
	csrf   string
	// lastRaw is the last response body, for checks on the raw bytes.
	lastRaw string
	// attDir is the attachments directory.
	attDir string
	rec    *recurring.Service
	sso    *sso.Service
}

func newHarness(t *testing.T, tls bool, extra func(mux *http.ServeMux, s *Sessions, store *rbac.Store)) *harness {
	t.Helper()
	pool := storetest.New(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	clock := &testClock{t: time.Now().Truncate(time.Second)}
	now := clock.Now
	hasher := auth.NewHasher(auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}, 4)
	svc, err := auth.NewService(pool, hasher, []byte("0123456789abcdef0123456789abcdef"), auth.Config{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://help.example.org")
	acc := accounts.NewService(pool, hasher, base, accounts.Config{Now: now})

	ts := tickets.NewService(pool, store, now)
	st := settings.NewService(pool)
	reg := metrics.New("test")
	// A stand-in for GitHub's releases API.
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"tag_name":"v1.1.0","html_url":"https://github.com/kate-0713/linnet/releases/tag/v1.1.0","published_at":"2026-12-01T00:00:00Z"}`)
	}))
	t.Cleanup(gh.Close)
	rel := release.NewChecker("v1.0.0", st.ReleaseCheck, log)
	rel.API = gh.URL
	// In a container, as far as updates go: the API reports why not.
	upd := update.New("v1.0.0", rel, t.TempDir(), nil, func() {}, log)
	upd.Install = "container"
	ts.SetTimezone(st.Location)
	ssoSvc, err := sso.NewService(pool, []byte("0123456789abcdef0123456789abcdef"), log)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetDirectory(ssoSvc)
	slaSvc := sla.NewService(pool, now)
	box, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	notifySvc := notify.NewService(pool, box, st.PrivateDestinations, now)
	// Attachments go through the storage service, as in main (ADR 31).
	dataDir := t.TempDir()
	attDir := filepath.Join(dataDir, "attachments")
	storageSvc := storage.New(pool, box, []byte("0123456789abcdef0123456789abcdef0123456789abcdef"), dataDir, log)
	attStore, err := storageSvc.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storageSvc.Close)
	ts.SetStore(attStore)
	kbs := kb.NewService(pool, now)
	kbs.SetStore(attStore)
	chs := changes.NewService(pool, store, now)
	chs.SetStore(attStore)
	ts.SetSLA(slaSvc)
	rec := recurring.NewService(pool, ts, store, now, log)
	rec.SetDefaultTimezone(st.Location)
	inb := inbound.NewService(pool, box, st.PrivateDestinations, inbound.Deps{Tickets: ts, Accounts: acc, Members: departments.NewService(pool, now), Perms: store}, now)
	h := NewHandler(Deps{DB: pool, Inbound: inb, Alerts: alerts.NewService(pool, ts, now), Auth: svc, RBAC: store, Accounts: acc, Tickets: ts, KB: kbs, Changes: chs,
		Departments: departments.NewService(pool, now), Settings: st, Recurring: rec, SSO: ssoSvc, SLA: slaSvc, Notify: notifySvc, Tokens: tokens.NewService(pool, now), Idempotency: idempotency.NewService(pool, now), SecureCookies: tls, Log: log,
		Release: rel, Updater: upd, Storage: storageSvc,
		Backups: backupjob.NewService(pool, box, backupjob.Config{DataDir: filepath.Dir(pool.Path()), Version: "v1.0.0", SecretKey: []byte("0123456789abcdef0123456789abcdef0123456789abcdef"), Location: st.Location, Log: log}),
		Metrics: reg, MetricsHandler: &metrics.Handler{Registry: reg, Queries: metricsdb.New(pool), DBSize: pool.Size, Check: st.MetricsCheck, Log: log}})
	if extra != nil {
		// Mount test-only routes behind the same session middleware.
		mux := http.NewServeMux()
		mux.Handle("/", h)
		s := &Sessions{Auth: svc, Secure: tls, Log: log}
		extra(mux, s, store)
		h = mux
	}
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(h)
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)
	ssoSvc.SetBaseURL(srv.URL)
	ssoSvc.SetClock(now)
	jar, _ := cookiejar.New(nil)
	client := srv.Client()
	client.Jar = jar
	return &harness{t: t, clock: clock, srv: srv, client: client, svc: svc, rbac: store, pool: pool, attDir: attDir, rec: rec, sso: ssoSvc}
}

// do sends a request; body may be a string (sent raw) or a value (JSON).
func (h *harness) do(method, path string, body any, hdr map[string]string) (*http.Response, map[string]any) {
	h.t.Helper()
	var r io.Reader
	ct := "application/json"
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		buf, _ := json.Marshal(b)
		r = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.srv.URL+path, r)
	if err != nil {
		h.t.Fatal(err)
	}
	if r != nil {
		req.Header.Set("Content-Type", ct)
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	raw, _ := io.ReadAll(resp.Body)
	h.lastRaw = string(raw)
	_ = json.Unmarshal(raw, &out)
	if tok, ok := out["csrf_token"].(string); ok {
		h.csrf = tok
	}
	return resp, out
}

// relaxAdminMFA stops System admin requiring MFA, for tests about other
// things. MFA enforcement has its own tests.
func (h *harness) relaxAdminMFA() {
	h.t.Helper()
	if _, err := h.pool.ExecContext(h.t.Context(), `UPDATE roles SET require_mfa = false WHERE key = 'system.admin'`); err != nil {
		h.t.Fatal(err)
	}
}

// newClient returns a second, independent browser for the same server.
func (h *harness) newClient() *harness {
	jar, _ := cookiejar.New(nil)
	c := *h.srv.Client()
	c.Jar = jar
	return &harness{t: h.t, clock: h.clock, srv: h.srv, client: &c, svc: h.svc, rbac: h.rbac, pool: h.pool, attDir: h.attDir, rec: h.rec, sso: h.sso}
}

func (h *harness) withCSRF() map[string]string { return map[string]string{CSRFHeader: h.csrf} }

func setupBody(token string) map[string]any {
	return map[string]any{
		"setup_token": token, "username": "kate", "email": "kate@example.org", "display_name": "Kate", "password": testPassword,
		"department": map[string]string{"name": "IT", "slug": "it", "ticket_prefix": "IT"},
	}
}

func expect(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want)
	}
}

func sessionCookie(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if strings.HasSuffix(c.Name, "linnet_session") {
			return c
		}
	}
	return nil
}

func TestAuthFlow(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false, nil)
	h.relaxAdminMFA()

	resp, body := h.do("GET", "/api/v1/setup", nil, nil)
	expect(t, resp, 200)
	if body["needed"] != true {
		t.Fatalf("setup needed = %v", body["needed"])
	}

	resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 401)

	resp, _ = h.do("POST", "/api/v1/setup", setupBody("wrong-token"), nil)
	expect(t, resp, 403)

	bad := setupBody(h.svc.SetupToken())
	bad["email"], bad["password"] = "nope", "short"
	resp, body = h.do("POST", "/api/v1/setup", bad, nil)
	expect(t, resp, 422)
	errs, _ := body["errors"].(map[string]any)
	if errs["email"] == nil || errs["password"] == nil || len(errs) != 2 {
		t.Errorf("errors = %v", body["errors"])
	}

	resp, body = h.do("POST", "/api/v1/setup", setupBody(h.svc.SetupToken()), nil)
	expect(t, resp, 201)
	c := sessionCookie(resp)
	if c == nil || c.Name != "linnet_session" || !c.HttpOnly || c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("session cookie = %+v", c)
	}
	if user, _ := body["user"].(map[string]any); user["username"] != "kate" || user["email"] != "kate@example.org" {
		t.Errorf("body = %v", body)
	}
	if strings.Contains(resp.Header.Get("Set-Cookie"), h.csrf) {
		t.Error("CSRF token leaked into the cookie")
	}

	resp, body = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 200)
	if body["csrf_token"] != h.csrf {
		t.Error("session endpoint returned a different CSRF token")
	}

	resp, _ = h.do("POST", "/api/v1/setup", setupBody(h.svc.SetupToken()), h.withCSRF())
	expect(t, resp, 409)

	t.Run("unsafe request with session but no CSRF token", func(t *testing.T) {
		resp, _ := h.do("POST", "/api/v1/auth/logout", nil, nil)
		expect(t, resp, 403)
		resp, _ = h.do("POST", "/api/v1/auth/logout", nil, map[string]string{CSRFHeader: "wrong"})
		expect(t, resp, 403)
		resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
		expect(t, resp, 200) // still logged in
	})

	resp, _ = h.do("POST", "/api/v1/auth/logout", nil, h.withCSRF())
	expect(t, resp, 204)
	if c := sessionCookie(resp); c == nil || c.MaxAge >= 0 {
		t.Errorf("logout did not clear the cookie: %+v", c)
	}
	resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 401)

	resp, body = h.do("POST", "/api/v1/auth/login", map[string]string{"username": "kate", "password": "wrong password!"}, nil)
	expect(t, resp, 401)
	if body["detail"] != "invalid username or password" {
		t.Errorf("detail = %v", body["detail"])
	}
	resp, _ = h.do("POST", "/api/v1/auth/login", map[string]string{"username": "nobody", "password": testPassword}, nil)
	expect(t, resp, 401)

	resp, _ = h.do("POST", "/api/v1/auth/login", map[string]string{"username": "KATE", "password": testPassword}, nil)
	expect(t, resp, 200)
	first := sessionCookie(resp)

	// Logging in again replaces the old session rather than adding one.
	resp, _ = h.do("POST", "/api/v1/auth/login", map[string]string{"username": "kate", "password": testPassword}, h.withCSRF())
	expect(t, resp, 200)
	if _, err := h.svc.Authenticate(t.Context(), first.Value); err == nil {
		t.Error("previous session still valid after re-login")
	}
}

func TestSecureCookie(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true, nil)
	resp, _ := h.do("POST", "/api/v1/setup", setupBody(h.svc.SetupToken()), nil)
	expect(t, resp, 201)
	c := sessionCookie(resp)
	if c == nil || c.Name != "__Host-linnet_session" || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie = %+v", c)
	}
	resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 200)
}

func TestRequestHardening(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false, nil)
	login := func(body any, hdr map[string]string) int {
		resp, _ := h.do("POST", "/api/v1/auth/login", body, hdr)
		return resp.StatusCode
	}
	creds := map[string]string{"username": "kate", "password": testPassword}
	tests := []struct {
		name string
		body any
		hdr  map[string]string
		want int
	}{
		{"cross-site browser request", creds, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"foreign Origin", creds, map[string]string{"Origin": "https://evil.example"}, 403},
		{"form post content type", `email=kate%40example.org`, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		{"text/plain content type", `{"username":"kate","password":"x"}`, map[string]string{"Content-Type": "text/plain"}, 415},
		{"unknown field", `{"username":"kate","password":"x","admin":true}`, nil, 400},
		{"two JSON objects", `{"username":"kate","password":"x"}{}`, nil, 400},
		{"oversized body", `{"username":"` + strings.Repeat("a", maxJSONBody) + `"}`, nil, 400},
		{"same-origin browser request reaches the handler", creds, map[string]string{"Sec-Fetch-Site": "same-origin"}, 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := login(tt.body, tt.hdr); got != tt.want {
				t.Errorf("status = %d, want %d", got, tt.want)
			}
		})
	}

	t.Run("bogus session cookie is cleared", func(t *testing.T) {
		u := h.srv.URL
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, u+"/api/v1/auth/session", nil)
		req.AddCookie(&http.Cookie{Name: "linnet_session", Value: "forged"})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		expect(t, resp, 401)
		if c := sessionCookie(resp); c == nil || c.MaxAge >= 0 {
			t.Errorf("cookie not cleared: %+v", c)
		}
	})
}

// The session feeds Authz: department access works end to end.
func TestSessionDrivesAuthz(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false, func(mux *http.ServeMux, s *Sessions, store *rbac.Store) {
		a := &Authz{Resolver: store, User: UserFromSession, Log: slog.New(slog.DiscardHandler)}
		mux.Handle("GET /api/v1/departments/{dept}/probe", s.Middleware(a.Department(rbac.TicketNote,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sc, _ := ScopeFrom(r.Context())
				_, _ = w.Write([]byte(sc.UserID.String()))
			}))))
	})
	h.relaxAdminMFA()
	resp, _ := h.do("POST", "/api/v1/setup", setupBody(h.svc.SetupToken()), nil)
	expect(t, resp, 201)

	var dept uuid.UUID
	if err := h.pool.QueryRowContext(t.Context(), `SELECT id FROM departments WHERE slug = 'it'`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	resp, _ = h.do("GET", "/api/v1/departments/"+dept.String()+"/probe", nil, nil)
	expect(t, resp, 200)

	h.do("POST", "/api/v1/auth/logout", nil, h.withCSRF())
	resp, _ = h.do("GET", "/api/v1/departments/"+dept.String()+"/probe", nil, nil)
	expect(t, resp, 401)
}
