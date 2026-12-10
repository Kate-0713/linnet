// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
)

// member signs in a new user who holds roleKey in the first department
// (or no department when roleKey is empty) and returns their client.
func (h *harness) member(username, roleKey string) *harness {
	h.t.Helper()
	resp, body := h.do("POST", "/api/v1/users", map[string]string{"username": username, "display_name": username}, h.withCSRF())
	expect(h.t, resp, 201)
	token := linkToken(h.t, body)
	id := body["user"].(map[string]any)["id"].(string)
	c := h.newClient()
	resp, _ = c.do("POST", "/api/v1/auth/links/redeem", map[string]string{"token": token, "password": testPassword}, nil)
	expect(h.t, resp, 204)
	if roleKey != "" {
		if _, err := h.pool.ExecContext(h.t.Context(), `INSERT INTO memberships (user_id, department_id, role_id)
			SELECT ?1, d.id, r.id FROM departments d, roles r WHERE d.slug = 'it' AND r.key = ?2`, id, roleKey); err != nil {
			h.t.Fatal(err)
		}
	}
	resp, _ = c.do("POST", "/api/v1/auth/login", map[string]string{"username": username, "password": testPassword}, nil)
	expect(h.t, resp, 200)
	return c
}

func TestTicketsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	req := admin.member("req", "requester")
	tech := admin.member("tech", "technician")
	outsider := admin.member("outsider", "")

	resp, body := req.do("GET", "/api/v1/departments", nil, nil)
	expect(t, resp, 200)
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("departments = %v", body)
	}
	it := items[0].(map[string]any)
	if it["name"] != "IT" || it["ticket_prefix"] != "IT" {
		t.Errorf("department = %v", it)
	}
	base := "/api/v1/departments/" + it["id"].(string) + "/tickets"
	if _, body := outsider.do("GET", "/api/v1/departments", nil, nil); len(body["items"].([]any)) != 0 {
		t.Errorf("outsider departments = %v", body)
	}

	// Requester raises a ticket; Markdown is rendered safely.
	resp, body = req.do("POST", base, map[string]string{
		"title": "Printer on fire", "description_md": "**Help** <script>alert(1)</script>", "urgency": "high",
	}, req.withCSRF())
	expect(t, resp, 201)
	if body["key"] != "IT-1" || body["status"] != "new" || body["priority"] != "high" || resp.Header.Get("Location") != base+"/1" {
		t.Fatalf("ticket = %v (Location %q)", body, resp.Header.Get("Location"))
	}
	if html, _ := body["description_html"].(string); !strings.Contains(html, "<strong>Help</strong>") || strings.Contains(html, "<script") {
		t.Errorf("description_html = %q", html)
	}

	t.Run("outsiders get 404 for the whole department", func(t *testing.T) {
		for _, p := range []string{base, base + "/1", base + "/1/messages"} {
			resp, _ := outsider.do("GET", p, nil, nil)
			expect(t, resp, 404)
		}
	})

	// Technician adds an internal note and a public reply.
	const secret = "requester's manager says ignore this"
	resp, _ = tech.do("POST", base+"/1/messages", map[string]string{"body_md": secret, "visibility": "internal"}, tech.withCSRF())
	expect(t, resp, 201)
	resp, body = tech.do("POST", base+"/1/messages", map[string]string{"body_md": "On my way", "status": "waiting_requester"}, tech.withCSRF())
	expect(t, resp, 201)
	if tk, _ := body["ticket"].(map[string]any); tk["status"] != "waiting_requester" {
		t.Errorf("status after reply = %v", tk["status"])
	}

	t.Run("internal notes never reach the requester", func(t *testing.T) {
		for _, p := range []string{base + "/1", base + "/1/messages", base + "/1/events", base} {
			resp, _ := req.do("GET", p, nil, nil)
			expect(t, resp, 200)
			if strings.Contains(req.lastRaw, secret) || strings.Contains(req.lastRaw, `"internal"`) {
				t.Errorf("GET %s leaks internal content: %s", p, req.lastRaw)
			}
		}
		resp, body := tech.do("GET", base+"/1/messages", nil, nil)
		expect(t, resp, 200)
		if items, _ := body["items"].([]any); len(items) != 2 {
			t.Errorf("technician sees %d messages, want 2", len(items))
		}
	})

	t.Run("requester permissions", func(t *testing.T) {
		resp, _ := req.do("POST", base+"/1/messages", map[string]string{"body_md": "x", "visibility": "internal"}, req.withCSRF())
		expect(t, resp, 403)
		resp, _ = req.do("PATCH", base+"/1", map[string]string{"title": "x"}, req.withCSRF())
		expect(t, resp, 403)
		resp, body := req.do("POST", base+"/1/messages", map[string]string{"body_md": "here's the info"}, req.withCSRF())
		expect(t, resp, 201)
		if tk, _ := body["ticket"].(map[string]any); tk["status"] != "open" {
			t.Errorf("requester reply should reopen: %v", tk["status"])
		}
	})

	t.Run("PATCH null semantics", func(t *testing.T) {
		techID := func() string {
			_, b := tech.do("GET", "/api/v1/auth/session", nil, nil)
			return b["user"].(map[string]any)["id"].(string)
		}()
		resp, body := tech.do("PATCH", base+"/1", map[string]any{
			"assignee_id": techID, "due_at": "2026-12-24T17:00:00Z", "priority": "planning",
		}, tech.withCSRF())
		expect(t, resp, 200)
		if body["assignee"] == nil || body["due_at"] != "2026-12-24T17:00:00Z" || body["priority"] != "planning" || body["priority_overridden"] != true {
			t.Fatalf("after set = %v", body)
		}
		resp, body = tech.do("PATCH", base+"/1", map[string]any{"assignee_id": nil, "due_at": nil, "priority": nil}, tech.withCSRF())
		expect(t, resp, 200)
		if body["assignee"] != nil || body["due_at"] != nil || body["priority"] != "high" || body["priority_overridden"] != false {
			t.Fatalf("after clear = %v", body)
		}
		resp, body = tech.do("PATCH", base+"/1", map[string]any{"title": "Printer still on fire"}, tech.withCSRF())
		expect(t, resp, 200)
		if body["due_at"] != nil || body["title"] != "Printer still on fire" {
			t.Errorf("absent fields changed: %v", body)
		}
	})

	t.Run("errors", func(t *testing.T) {
		cases := []struct {
			method, path string
			body         any
			want         int
		}{
			{"GET", base + "/999", nil, 404},
			{"GET", base + "/abc", nil, 404},
			{"GET", base + "?status=bogus", nil, 422},
			{"GET", base + "?assignee=someone", nil, 400},
			{"PATCH", base + "/1", map[string]string{"status": "new"}, 409},
			{"PATCH", base + "/1", map[string]string{"impact": "enormous"}, 422},
			{"POST", base, map[string]string{"title": ""}, 422},
		}
		for _, c := range cases {
			resp, _ := tech.do(c.method, c.path, c.body, tech.withCSRF())
			if resp.StatusCode != c.want {
				t.Errorf("%s %s: %d, want %d", c.method, c.path, resp.StatusCode, c.want)
			}
		}
	})

	t.Run("list filters", func(t *testing.T) {
		resp, body := tech.do("GET", base+"?assignee=none&status=open,new", nil, nil)
		expect(t, resp, 200)
		if items, _ := body["items"].([]any); len(items) != 1 {
			t.Errorf("unassigned open = %v", body)
		}
		resp, body = tech.do("GET", base+"?assignee=me", nil, nil)
		expect(t, resp, 200)
		if items, _ := body["items"].([]any); len(items) != 0 {
			t.Errorf("assigned to me = %v", body)
		}
	})
}
