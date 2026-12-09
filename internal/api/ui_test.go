// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"slices"
	"strings"
	"testing"
)

func TestUISupport(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)

	t.Run("unknown API paths are JSON 404s", func(t *testing.T) {
		resp, _ := admin.do("GET", "/api/v1/nope", nil, nil)
		expect(t, resp, 404)
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Errorf("Content-Type = %q", ct)
		}
	})

	t.Run("session lists global permissions", func(t *testing.T) {
		_, body := admin.do("GET", "/api/v1/auth/session", nil, nil)
		perms, _ := body["global_permissions"].([]any)
		if !slices.Contains(perms, any("system.admin")) {
			t.Errorf("admin global_permissions = %v", perms)
		}
		req := admin.member("req", "requester")
		_, body = req.do("GET", "/api/v1/auth/session", nil, nil)
		if perms, ok := body["global_permissions"].([]any); !ok || len(perms) != 0 {
			t.Errorf("requester global_permissions = %v", body["global_permissions"])
		}
	})
}

func TestPreferences(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	req := admin.member("req", "requester")

	_, sess := req.do("GET", "/api/v1/auth/session", nil, nil)
	if p := sess["preferences"].(map[string]any); p["theme"] != "standard" || p["mode"] != "system" {
		t.Errorf("defaults = %v", p)
	}
	resp, body := req.do("PATCH", "/api/v1/auth/preferences", map[string]string{"theme": "rosepine"}, req.withCSRF())
	expect(t, resp, 200)
	if body["theme"] != "rosepine" || body["mode"] != "system" {
		t.Errorf("after theme change = %v", body)
	}
	resp, _ = req.do("PATCH", "/api/v1/auth/preferences", map[string]string{"mode": "dark"}, req.withCSRF())
	expect(t, resp, 200)
	resp, body = req.do("PATCH", "/api/v1/auth/preferences", map[string]string{"mode": "sepia"}, req.withCSRF())
	expect(t, resp, 422)
	if body["errors"].(map[string]any)["mode"] == nil {
		t.Errorf("errors = %v", body)
	}

	// They follow the account to a new sign-in, and are only the user's own.
	c := admin.newClient()
	resp, _ = c.do("POST", "/api/v1/auth/login", map[string]string{"username": "req", "password": testPassword}, nil)
	expect(t, resp, 200)
	_, sess = c.do("GET", "/api/v1/auth/session", nil, nil)
	if p := sess["preferences"].(map[string]any); p["theme"] != "rosepine" || p["mode"] != "dark" {
		t.Errorf("new session = %v", p)
	}
	_, sess = admin.do("GET", "/api/v1/auth/session", nil, nil)
	if p := sess["preferences"].(map[string]any); p["theme"] != "standard" {
		t.Errorf("admin's preferences changed: %v", p)
	}

	resp, _ = admin.newClient().do("PATCH", "/api/v1/auth/preferences", map[string]string{"theme": "rosepine"}, nil)
	expect(t, resp, 401)
	resp, _ = req.do("PATCH", "/api/v1/auth/preferences", map[string]string{"theme": "rosepine"}, nil)
	expect(t, resp, 403) // no CSRF token
}

func TestPeople(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")
	req := admin.member("req", "requester")
	outsider := admin.member("outsider", "")
	_, body := admin.do("GET", "/api/v1/departments", nil, nil)
	path := "/api/v1/departments/" + body["items"].([]any)[0].(map[string]any)["id"].(string) + "/people"

	resp, body = tech.do("GET", path, nil, nil)
	expect(t, resp, 200)
	got := map[string]bool{}
	for _, p := range body["items"].([]any) {
		m := p.(map[string]any)
		got[m["username"].(string)] = m["technician"].(bool)
	}
	if !got["tech"] || got["req"] {
		t.Errorf("people = %v", got)
	}
	if _, listed := got["outsider"]; listed {
		t.Error("non-member listed")
	}
	resp, _ = req.do("GET", path, nil, nil)
	expect(t, resp, 403)
	resp, _ = outsider.do("GET", path, nil, nil)
	expect(t, resp, 404)

	// Someone who only manages recurring tickets picks requesters and
	// assignees for templates.
	resp, body = admin.do("POST", "/api/v1/roles", map[string]any{
		"name": "Scheduler", "scope": "department", "permissions": []string{"recurring.manage"},
	}, admin.withCSRF())
	expect(t, resp, 201)
	resp, _ = admin.do("POST", strings.TrimSuffix(path, "/people")+"/members", map[string]any{"username": "outsider", "role_id": body["id"]}, admin.withCSRF())
	expect(t, resp, 201)
	resp, _ = outsider.do("GET", path, nil, nil)
	expect(t, resp, 200)
}
