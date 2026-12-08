// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func linkToken(t *testing.T, body map[string]any) string {
	t.Helper()
	link, _ := body["link"].(map[string]any)
	raw, _ := link["url"].(string)
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Fragment, "token=") {
		t.Fatalf("link = %v", link)
	}
	return strings.TrimPrefix(u.Fragment, "token=")
}

func TestUserManagementOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, body := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	adminID := body["user"].(map[string]any)["id"].(string)

	// Invite Sam.
	resp, _ = admin.do("POST", "/api/v1/users", map[string]string{"username": "sam", "display_name": "Sam"}, nil)
	expect(t, resp, 403) // CSRF
	resp, body = admin.do("POST", "/api/v1/users", map[string]string{"username": "kate", "display_name": "Dup"}, admin.withCSRF())
	expect(t, resp, 422)
	if errs, _ := body["errors"].(map[string]any); errs["username"] != "is already taken" {
		t.Errorf("errors = %v", body["errors"])
	}
	resp, body = admin.do("POST", "/api/v1/users", map[string]string{"username": "sam", "display_name": "Sam"}, admin.withCSRF())
	expect(t, resp, 201)
	user, _ := body["user"].(map[string]any)
	samID, _ := user["id"].(string)
	if user["status"] != "invited" || user["source"] != "local" || resp.Header.Get("Location") != "/api/v1/users/"+samID {
		t.Fatalf("invite = %v (Location %q)", body, resp.Header.Get("Location"))
	}
	token := linkToken(t, body)

	// Sam redeems the link in their own browser.
	sam := admin.newClient()
	resp, body = sam.do("POST", "/api/v1/auth/links/inspect", map[string]string{"token": token}, nil)
	expect(t, resp, 200)
	if body["username"] != "sam" || body["kind"] != "invite" {
		t.Errorf("inspect = %v", body)
	}
	resp, _ = sam.do("POST", "/api/v1/auth/links/redeem", map[string]string{"token": token, "password": "short"}, nil)
	expect(t, resp, 422)
	resp, _ = sam.do("POST", "/api/v1/auth/links/redeem", map[string]string{"token": token, "password": testPassword}, nil)
	expect(t, resp, 204)
	resp, _ = sam.do("POST", "/api/v1/auth/links/redeem", map[string]string{"token": token, "password": testPassword}, nil)
	expect(t, resp, 400) // single use
	resp, _ = sam.do("POST", "/api/v1/auth/login", map[string]string{"username": "sam", "password": testPassword}, nil)
	expect(t, resp, 200)

	t.Run("non-admins can't reach user management", func(t *testing.T) {
		for _, c := range []struct{ method, path string }{
			{"GET", "/api/v1/users"},
			{"GET", "/api/v1/users/" + adminID},
			{"POST", "/api/v1/users"},
			{"POST", "/api/v1/users/" + adminID + "/password-reset"},
			{"POST", "/api/v1/users/" + adminID + "/mfa-reset"},
			{"POST", "/api/v1/users/" + adminID + "/deactivate"},
			{"POST", "/api/v1/users/" + adminID + "/activate"},
			{"POST", "/api/v1/users/" + adminID + "/invite"},
		} {
			var body any
			if c.method == "POST" && c.path == "/api/v1/users" {
				body = map[string]string{"username": "x", "display_name": "x"}
			}
			resp, _ := sam.do(c.method, c.path, body, sam.withCSRF())
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s: %d, want 403", c.method, c.path, resp.StatusCode)
			}
		}
		anon := admin.newClient()
		resp, _ := anon.do("GET", "/api/v1/users", nil, nil)
		expect(t, resp, 401)
	})

	t.Run("list and get", func(t *testing.T) {
		resp, body := admin.do("GET", "/api/v1/users?limit=1", nil, nil)
		expect(t, resp, 200)
		items, _ := body["items"].([]any)
		cursor, _ := body["next_cursor"].(string)
		if len(items) != 1 || cursor == "" {
			t.Fatalf("page 1 = %v", body)
		}
		resp, body = admin.do("GET", "/api/v1/users?limit=1&cursor="+cursor, nil, nil)
		expect(t, resp, 200)
		if items, _ := body["items"].([]any); len(items) != 1 || body["next_cursor"] != nil {
			t.Errorf("page 2 = %v", body)
		}
		for _, bad := range []string{"?limit=0", "?limit=999", "?cursor=nope"} {
			resp, _ := admin.do("GET", "/api/v1/users"+bad, nil, nil)
			expect(t, resp, 400)
		}
		resp, body = admin.do("GET", "/api/v1/users/"+samID, nil, nil)
		expect(t, resp, 200)
		if body["status"] != "active" {
			t.Errorf("sam = %v", body)
		}
		resp, _ = admin.do("GET", "/api/v1/users/not-a-uuid", nil, nil)
		expect(t, resp, 404)
	})

	t.Run("guards", func(t *testing.T) {
		resp, body := admin.do("POST", "/api/v1/users/"+adminID+"/deactivate", nil, admin.withCSRF())
		expect(t, resp, 409)
		if body["detail"] == nil {
			t.Error("no explanation")
		}
		resp, _ = admin.do("POST", "/api/v1/users/"+samID+"/invite", nil, admin.withCSRF())
		expect(t, resp, 409) // already accepted
	})

	t.Run("deactivation signs Sam out", func(t *testing.T) {
		resp, _ := admin.do("POST", "/api/v1/users/"+samID+"/deactivate", nil, admin.withCSRF())
		expect(t, resp, 204)
		resp, _ = sam.do("GET", "/api/v1/auth/session", nil, nil)
		expect(t, resp, 401)
		resp, _ = admin.do("POST", "/api/v1/users/"+samID+"/activate", nil, admin.withCSRF())
		expect(t, resp, 204)
	})

	t.Run("password reset", func(t *testing.T) {
		resp, body := admin.do("POST", "/api/v1/users/"+samID+"/password-reset", nil, admin.withCSRF())
		expect(t, resp, 200)
		tok := linkToken(t, body)
		resp, body = sam.do("POST", "/api/v1/auth/links/inspect", map[string]string{"token": tok}, nil)
		expect(t, resp, 200)
		if body["kind"] != "password_reset" {
			t.Errorf("kind = %v", body["kind"])
		}
		resp, _ = sam.do("POST", "/api/v1/auth/links/redeem", map[string]string{"token": tok, "password": "a brand new password"}, nil)
		expect(t, resp, 204)
		resp, _ = sam.do("POST", "/api/v1/auth/login", map[string]string{"username": "sam", "password": "a brand new password"}, nil)
		expect(t, resp, 200)
	})
}
