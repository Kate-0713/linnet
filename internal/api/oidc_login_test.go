// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kate-0713/linnet/internal/testutil/oidctest"
)

type oidcWorld struct {
	t        *testing.T
	admin    *harness
	idp      *oidctest.Provider
	provider string
	dept     string
}

func newOIDCWorld(t *testing.T, preset string) *oidcWorld {
	t.Helper()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	idp := oidctest.Start(t)
	idp.Now = admin.clock.Now
	c := idp.Client()
	c.Timeout = 10 * time.Second
	admin.sso.SetHTTPClient(c)

	resp, p := admin.do("POST", "/api/v1/auth-providers", map[string]any{
		"kind": "oidc", "name": "Example SSO", "preset": preset, "client_secret": idp.ClientSecret,
		"config": map[string]any{"issuer": idp.Issuer, "client_id": idp.ClientID},
	}, admin.withCSRF())
	expect(t, resp, 201)
	if strings.Contains(admin.lastRaw, idp.ClientSecret) || p["redirect_uri"] != admin.srv.URL+"/api/v1/auth/oidc/callback" {
		t.Fatalf("provider response = %s", admin.lastRaw)
	}
	_, body := admin.do("GET", "/api/v1/departments", nil, nil)
	w := &oidcWorld{t: t, admin: admin, idp: idp, provider: p["id"].(string),
		dept: body["items"].([]any)[0].(map[string]any)["id"].(string)}
	for _, m := range []struct {
		group, role string
		prec        int
	}{{"Helpdesk", "technician", 10}, {"Staff", "requester", 0}} {
		resp, _ := admin.do("POST", "/api/v1/departments/"+w.dept+"/group-mappings", map[string]any{
			"provider_id": w.provider, "group_name": m.group, "role_id": admin.roleID(m.role), "precedence": m.prec,
		}, admin.withCSRF())
		expect(t, resp, 201)
	}
	return w
}

// browser is a client that doesn't follow redirects, so each hop can be
// checked.
func (w *oidcWorld) browser() *harness {
	c := w.admin.newClient()
	c.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

func (w *oidcWorld) get(c *http.Client, u string) *http.Response {
	w.t.Helper()
	req, _ := http.NewRequestWithContext(w.t.Context(), http.MethodGet, u, nil)
	resp, err := c.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

// start begins a sign-in and returns the provider URL the browser is sent to.
func (w *oidcWorld) start(b *harness, returnTo string) string {
	w.t.Helper()
	resp := w.get(b.client, w.admin.srv.URL+"/api/v1/auth/oidc/"+w.provider+"/start?return_to="+url.QueryEscape(returnTo))
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), w.idp.Issuer+"/authorize?") {
		w.t.Fatalf("start = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	return resp.Header.Get("Location")
}

// atProvider follows the authorize redirect and returns the callback URL.
func (w *oidcWorld) atProvider(authorize string) string {
	w.t.Helper()
	c := *w.idp.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp := w.get(&c, authorize)
	if resp.StatusCode != http.StatusFound {
		w.t.Fatalf("authorize = %d", resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

// signIn runs the whole flow as user and returns the browser and where
// the callback sent it.
func (w *oidcWorld) signIn(user map[string]any, returnTo string) (*harness, string) {
	w.t.Helper()
	w.idp.User = user
	b := w.browser()
	cb := w.atProvider(w.start(b, returnTo))
	resp := w.get(b.client, cb)
	if resp.StatusCode != http.StatusFound {
		w.t.Fatalf("callback = %d", resp.StatusCode)
	}
	return b, resp.Header.Get("Location")
}

func ssoError(loc string) string {
	u, err := url.Parse(loc)
	if err != nil || u.Path != "/login" {
		return "(not an error: " + loc + ")"
	}
	return u.Query().Get("sso_error")
}

func alice(groups ...any) map[string]any {
	return map[string]any{"sub": "alice-sub", "preferred_username": "alice", "name": "Alice Smith",
		"email": "alice@example.org", "groups": groups}
}

func (w *oidcWorld) count(sql string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.admin.pool.QueryRowContext(w.t.Context(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *oidcWorld) role(username string) string {
	var key string
	_ = w.admin.pool.QueryRowContext(w.t.Context(), `
		SELECT r.key FROM memberships m JOIN users u ON u.id = m.user_id JOIN roles r ON r.id = m.role_id
		WHERE u.username = ?1 AND m.department_id = ?2`, username, w.dept).Scan(&key)
	return key
}

func TestOIDCSignIn(t *testing.T) {
	t.Parallel()
	w := newOIDCWorld(t, "authentik")
	// Technicians must use MFA: the provider's sign-in counts.
	if _, err := w.admin.pool.ExecContext(t.Context(), `UPDATE roles SET require_mfa = true WHERE key = 'technician'`); err != nil {
		t.Fatal(err)
	}

	b, loc := w.signIn(alice("Helpdesk"), "/tickets/IT-1")
	if loc != "/tickets/IT-1" {
		t.Fatalf("redirected to %s", loc)
	}
	resp, sess := b.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 200)
	if user(sess)["username"] != "alice" || sess["mfa_enrolment_required"] != false {
		t.Errorf("session = %v", sess)
	}
	resp, _ = b.do("GET", "/api/v1/departments/"+w.dept+"/tickets", nil, nil)
	expect(t, resp, 200)
	if w.role("alice") != "technician" {
		t.Errorf("role = %s", w.role("alice"))
	}

	t.Run("groups from userinfo", func(t *testing.T) {
		w.idp.UserinfoOnly["groups"] = true
		defer delete(w.idp.UserinfoOnly, "groups")
		w.signIn(alice("Staff"), "/")
		if w.role("alice") != "requester" {
			t.Errorf("role = %s", w.role("alice"))
		}
	})

	t.Run("too many groups to list leaves memberships alone", func(t *testing.T) {
		over := alice()
		delete(over, "groups")
		// As Entra ID sends it.
		over["_claim_names"] = map[string]any{"groups": "src1"}
		over["_claim_sources"] = map[string]any{"src1": map[string]any{
			"endpoint": "https://graph.microsoft.com/v1.0/users/alice/getMemberObjects"}}
		if _, loc := w.signIn(over, "/"); loc != "/" {
			t.Fatalf("sign-in = %s", loc)
		}
		if w.role("alice") != "requester" {
			t.Errorf("overage changed the role: %q", w.role("alice"))
		}
	})

	t.Run("no groups claim means no groups", func(t *testing.T) {
		none := alice()
		delete(none, "groups")
		w.signIn(none, "/")
		if r := w.role("alice"); r != "" {
			t.Errorf("membership kept: %s", r)
		}
	})

	t.Run("public sign-in options show names only", func(t *testing.T) {
		resp, body := w.browser().do("GET", "/api/v1/auth/oidc/providers", nil, nil)
		expect(t, resp, 200)
		items := body["items"].([]any)
		if len(items) != 1 || len(items[0].(map[string]any)) != 2 {
			t.Errorf("options = %v", items)
		}
	})
}

func TestOIDCRejections(t *testing.T) {
	t.Parallel()
	w := newOIDCWorld(t, "authentik")
	ok := alice("Helpdesk")

	run := func(t *testing.T, want string, setup func(), teardown func()) {
		t.Helper()
		if setup != nil {
			setup()
		}
		if teardown != nil {
			defer teardown()
		}
		_, loc := w.signIn(ok, "/")
		if got := ssoError(loc); got != want {
			t.Errorf("sso_error = %q, want %q (%s)", got, want, loc)
		}
	}
	tests := []struct {
		name     string
		want     string
		setup    func()
		teardown func()
	}{
		{"cancelled at the provider", "denied", func() { w.idp.Deny = true }, func() { w.idp.Deny = false }},
		{"token for another client", "provider_error",
			func() { w.idp.Tamper = func(c map[string]any) { c["aud"] = "someone-else" } }, func() { w.idp.Tamper = nil }},
		{"wrong nonce", "provider_error",
			func() { w.idp.Tamper = func(c map[string]any) { c["nonce"] = "replayed" } }, func() { w.idp.Tamper = nil }},
		{"wrong issuer", "provider_error",
			func() { w.idp.Tamper = func(c map[string]any) { c["iss"] = "https://evil.example" } }, func() { w.idp.Tamper = nil }},
		{"expired token", "provider_error",
			func() {
				w.idp.Tamper = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }
			}, func() { w.idp.Tamper = nil }},
		{"signed with an unknown key", "provider_error",
			func() { w.idp.SignWithOtherKey = true }, func() { w.idp.SignWithOtherKey = false }},
		{"wrong client secret", "provider_error",
			func() { w.idp.ClientSecret = "rotated" }, func() { w.idp.ClientSecret = "client-secret" }},
		{"unmapped person", "no_access",
			func() { w.idp.Tamper = nil; ok = alice("Nobody") }, func() { ok = alice("Helpdesk") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { run(t, tt.want, tt.setup, tt.teardown) })
	}
	if n := w.count(`SELECT count(*) FROM users WHERE username = 'alice'`); n != 0 {
		t.Errorf("rejected sign-ins created %d accounts", n)
	}

	t.Run("callback in another browser (login CSRF)", func(t *testing.T) {
		w.idp.User = ok
		cb := w.atProvider(w.start(w.browser(), "/"))
		resp := w.get(w.browser().client, cb) // victim's browser: no state cookie
		if got := ssoError(resp.Header.Get("Location")); got != "expired" {
			t.Errorf("sso_error = %q", got)
		}
	})

	t.Run("callback replayed", func(t *testing.T) {
		w.idp.User = ok
		b := w.browser()
		cb := w.atProvider(w.start(b, "/"))
		w.get(b.client, cb)
		b2 := w.browser()
		u, _ := url.Parse(cb)
		b2.client.Jar.SetCookies(u, []*http.Cookie{{Name: "linnet_oidc_state", Value: u.Query().Get("state"), Path: "/"}})
		if got := ssoError(w.get(b2.client, cb).Header.Get("Location")); got != "expired" {
			t.Errorf("replay: sso_error = %q", got)
		}
	})

	t.Run("too slow", func(t *testing.T) {
		w.idp.User = ok
		b := w.browser()
		cb := w.atProvider(w.start(b, "/"))
		w.admin.clock.Add(11 * time.Minute)
		if got := ssoError(w.get(b.client, cb).Header.Get("Location")); got != "expired" {
			t.Errorf("sso_error = %q", got)
		}
	})

	t.Run("return_to stays on this site", func(t *testing.T) {
		for _, rt := range []string{"//evil.example/x", "https://evil.example", `/\evil.example`, "javascript:alert(1)"} {
			if _, loc := w.signIn(ok, rt); loc != "/" {
				t.Errorf("return_to %q -> %s", rt, loc)
			}
		}
	})

	t.Run("disabled provider", func(t *testing.T) {
		resp, _ := w.admin.do("PATCH", "/api/v1/auth-providers/"+w.provider, map[string]any{"enabled": false}, w.admin.withCSRF())
		expect(t, resp, 200)
		resp = w.get(w.browser().client, w.admin.srv.URL+"/api/v1/auth/oidc/"+w.provider+"/start")
		if got := ssoError(resp.Header.Get("Location")); got != "unavailable" {
			t.Errorf("sso_error = %q", got)
		}
		_, body := w.browser().do("GET", "/api/v1/auth/oidc/providers", nil, nil)
		if len(body["items"].([]any)) != 0 {
			t.Errorf("disabled provider listed: %v", body)
		}
	})
}

func TestOIDCEntraAndLinking(t *testing.T) {
	t.Parallel()
	w := newOIDCWorld(t, "entra")
	// Setup's local admin is "kate"; Entra knows her as kate@example.org.
	kate := map[string]any{"sub": "entra-kate", "preferred_username": "kate@example.org", "name": "Kate O'Grady",
		"groups": []any{"Helpdesk"}}

	if _, loc := w.signIn(kate, "/"); ssoError(loc) != "username_taken" {
		t.Fatalf("without linking: %s", loc)
	}
	resp, _ := w.admin.do("PATCH", "/api/v1/auth-providers/"+w.provider, map[string]any{"link_by_username": true}, w.admin.withCSRF())
	expect(t, resp, 200)
	b, loc := w.signIn(kate, "/")
	if loc != "/" {
		t.Fatalf("with linking: %s", loc)
	}
	_, sess := b.do("GET", "/api/v1/auth/session", nil, nil)
	if user(sess)["username"] != "kate" {
		t.Errorf("session = %v", sess)
	}
	// Still the same account (System admin), and the local password is gone.
	resp, _ = b.do("GET", "/api/v1/auth-providers", nil, nil)
	expect(t, resp, 200)
	resp, _ = w.admin.newClient().do("POST", "/api/v1/auth/login", map[string]string{"username": "kate", "password": testPassword}, nil)
	expect(t, resp, 401)

	// A new Entra user gets their domain stripped.
	dave := map[string]any{"sub": "entra-dave", "preferred_username": "Dave.Lee@example.org", "groups": []any{"Staff"}}
	if _, loc := w.signIn(dave, "/"); loc != "/" {
		t.Fatalf("dave: %s", loc)
	}
	if w.role("Dave.Lee") != "requester" {
		t.Errorf("dave's role = %q", w.role("Dave.Lee"))
	}

	t.Run("OIDC accounts can't enrol Linnet TOTP", func(t *testing.T) {
		resp, _ := b.do("POST", "/api/v1/auth/mfa/totp", map[string]string{"password": "x"}, b.withCSRF())
		// Kate was local, so she has a (password-less) local identity: still refused.
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusConflict {
			t.Errorf("status = %d", resp.StatusCode)
		}
	})

	t.Run("test endpoint fetches discovery", func(t *testing.T) {
		resp, body := w.admin.do("POST", "/api/v1/auth-providers/"+w.provider+"/test", map[string]any{}, w.admin.withCSRF())
		expect(t, resp, 200)
		if body["ok"] != true {
			t.Errorf("test = %v", body)
		}
	})
}
