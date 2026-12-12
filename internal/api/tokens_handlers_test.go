// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
	"time"
)

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func TestAPITokens(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tess", "technician")
	req := admin.member("rory", "requester")
	bot := admin.newClient() // no session at all
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	userID := func(name string) string {
		var id string
		if err := admin.pool.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = ?`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	// Making tokens takes a signed-in session with its CSRF token.
	resp, _ = tech.do("POST", "/api/v1/tokens", map[string]any{"name": "x", "scopes": []string{"tickets:read"}}, nil)
	expect(t, resp, 403)
	resp, _ = tech.do("POST", "/api/v1/tokens", map[string]any{"name": "x", "scopes": []string{"tickets:delete"}}, tech.withCSRF())
	expect(t, resp, 422)
	resp, _ = tech.do("POST", "/api/v1/tokens", map[string]any{"name": "x", "scopes": []string{"tickets:read"}, "expires_in_days": 400}, tech.withCSRF())
	expect(t, resp, 422)
	resp, ro := tech.do("POST", "/api/v1/tokens", map[string]any{"name": "Dashboard", "scopes": []string{"tickets:read"}}, tech.withCSRF())
	expect(t, resp, 201)
	read := ro["token"].(string)
	if !strings.HasPrefix(read, "lnt_") || resp.Header.Get("Cache-Control") != "no-store" || ro["expires_at"] == nil {
		t.Fatalf("created %v", ro)
	}
	resp, rw := tech.do("POST", "/api/v1/tokens", map[string]any{"name": "Script", "scopes": []string{"tickets:write"}, "expires_in_days": 0}, tech.withCSRF())
	expect(t, resp, 201)
	write := rw["token"].(string)
	if rw["expires_at"] != nil {
		t.Errorf("never-expiring token has expiry %v", rw["expires_at"])
	}
	_, list := tech.do("GET", "/api/v1/tokens", nil, nil)
	if items := list["items"].([]any); len(items) != 2 || strings.Contains(tech.lastRaw, read) {
		t.Errorf("list %s", tech.lastRaw)
	}

	// A read token reads, and nothing more; no CSRF token is needed.
	resp, _ = bot.do("GET", dept+"/tickets", nil, bearer(read))
	expect(t, resp, 200)
	resp, _ = bot.do("POST", dept+"/tickets", map[string]any{"title": "x"}, bearer(read))
	expect(t, resp, 403)
	if !strings.Contains(bot.lastRaw, "scopes") {
		t.Errorf("403 body %s", bot.lastRaw)
	}
	resp, made := bot.do("POST", dept+"/tickets", map[string]any{"title": "From a script"}, bearer(write))
	expect(t, resp, 201)
	_ = made

	// The token alone counts: a session cookie alongside it adds nothing,
	// and its missing CSRF token doesn't matter.
	resp, _ = tech.do("POST", dept+"/tickets", map[string]any{"title": "x"}, bearer(read))
	expect(t, resp, 403)

	// Not for signing in, the account, or making more tokens.
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/auth/session"}, {"POST", "/api/v1/auth/logout"}, {"POST", "/api/v1/auth/mfa/totp"},
		{"GET", "/api/v1/tokens"}, {"POST", "/api/v1/tokens"}, {"POST", "/api/v1/setup"},
	} {
		resp, _ = bot.do(c.method, c.path, map[string]any{}, bearer(write))
		expect(t, resp, 403)
	}

	// Bad credentials are 401 with a challenge.
	for _, h := range []map[string]string{
		bearer("lnt_nope"), bearer("not-a-token"), {"Authorization": "Basic dGVzczpwYXNz"}, {"Authorization": "Bearer "},
	} {
		resp, _ = bot.do("GET", dept+"/tickets", nil, h)
		expect(t, resp, 401)
		if !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("challenge %q", resp.Header.Get("WWW-Authenticate"))
		}
	}

	// Never more than the owner: a requester's write token sees only
	// their own tickets.
	resp, rt := req.do("POST", "/api/v1/tokens", map[string]any{"name": "Mine", "scopes": []string{"tickets:write", "admin", "departments:admin"}}, req.withCSRF())
	expect(t, resp, 201)
	resp, list = bot.do("GET", dept+"/tickets", nil, bearer(rt["token"].(string)))
	expect(t, resp, 200)
	if n := len(list["items"].([]any)); n != 0 {
		t.Errorf("requester token sees %d tickets", n)
	}
	resp, _ = bot.do("GET", "/api/v1/users", nil, bearer(rt["token"].(string)))
	expect(t, resp, 403)
	resp, _ = bot.do("GET", dept+"/members", nil, bearer(rt["token"].(string)))
	expect(t, resp, 403)

	// An admin-scoped token runs global routes but reads no tickets.
	resp, at := admin.do("POST", "/api/v1/tokens", map[string]any{"name": "Provisioning", "scopes": []string{"admin"}}, admin.withCSRF())
	expect(t, resp, 201)
	resp, _ = bot.do("GET", "/api/v1/users", nil, bearer(at["token"].(string)))
	expect(t, resp, 200)
	resp, _ = bot.do("GET", dept+"/tickets", nil, bearer(at["token"].(string)))
	expect(t, resp, 403)
	resp, _ = bot.do("GET", "/api/v1/departments?archived=true", nil, bearer(read))
	expect(t, resp, 403)

	// What a token does is audited as its owner, with the token named.
	resp, _ = bot.do("DELETE", "/api/v1/users/"+userID("rory")+"/tokens/"+rt["id"].(string), nil, bearer(at["token"].(string)))
	expect(t, resp, 204)
	var actor, details string
	if err := admin.pool.QueryRowContext(t.Context(), `SELECT actor_username, details FROM audit_log WHERE action = 'token.revoked' ORDER BY rowid DESC LIMIT 1`).Scan(&actor, &details); err != nil {
		t.Fatal(err)
	}
	if actor != "kate" || !strings.Contains(details, `"via_token":"`+at["id"].(string)+`"`) {
		t.Errorf("audit %s %s", actor, details)
	}

	// System admins see and revoke anyone's tokens.
	tessID := userID("tess")
	_, ul := admin.do("GET", "/api/v1/users/"+tessID+"/tokens", nil, nil)
	if len(ul["items"].([]any)) != 2 {
		t.Errorf("admin sees %v", ul)
	}
	resp, _ = admin.do("DELETE", "/api/v1/users/"+tessID+"/tokens/"+ro["id"].(string), nil, admin.withCSRF())
	expect(t, resp, 204)
	resp, _ = bot.do("GET", dept+"/tickets", nil, bearer(read))
	expect(t, resp, 401)
	// Someone else's token can't be revoked through your own list.
	resp, _ = req.do("DELETE", "/api/v1/tokens/"+rw["id"].(string), nil, req.withCSRF())
	expect(t, resp, 404)

	// Deactivating the owner stops their tokens at once.
	resp, _ = admin.do("POST", "/api/v1/users/"+tessID+"/deactivate", nil, admin.withCSRF())
	expect(t, resp, 204)
	resp, _ = bot.do("GET", dept+"/tickets", nil, bearer(write))
	expect(t, resp, 401)

	// Expiry.
	resp, short := req.do("POST", "/api/v1/tokens", map[string]any{"name": "Short", "scopes": []string{"tickets:read"}, "expires_in_days": 1}, req.withCSRF())
	expect(t, resp, 201)
	resp, _ = bot.do("GET", dept+"/tickets", nil, bearer(short["token"].(string)))
	expect(t, resp, 200)
	admin.clock.Add(25 * time.Hour)
	resp, _ = bot.do("GET", dept+"/tickets", nil, bearer(short["token"].(string)))
	expect(t, resp, 401)
}
