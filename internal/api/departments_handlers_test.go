// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func (h *harness) roleID(key string) string {
	h.t.Helper()
	_, body := h.do("GET", "/api/v1/roles", nil, nil)
	for _, r := range body["items"].([]any) {
		if r := r.(map[string]any); r["key"] == key {
			return r["id"].(string)
		}
	}
	h.t.Fatalf("no role %s", key)
	return ""
}

func TestDepartmentAdminOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dana := admin.member("dana", "") // will be Client A's department admin
	carl := admin.member("carl", "") // will be a requester there
	_ = admin.member("ivy", "technician")

	// System admin creates the side-work department.
	resp, body := admin.do("POST", "/api/v1/departments", map[string]string{"name": "Side work – Client A", "slug": "client-a", "ticket_prefix": "CA"}, admin.withCSRF())
	expect(t, resp, 201)
	ca := "/api/v1/departments/" + body["id"].(string)
	resp, _ = dana.do("POST", "/api/v1/departments", map[string]string{"name": "x", "slug": "x", "ticket_prefix": "X"}, dana.withCSRF())
	expect(t, resp, 403)

	resp, _ = admin.do("POST", ca+"/members", map[string]string{"username": "dana", "role_id": admin.roleID("department_admin")}, admin.withCSRF())
	expect(t, resp, 201)

	t.Run("department admin's view", func(t *testing.T) {
		resp, body := dana.do("GET", ca, nil, nil)
		expect(t, resp, 200)
		perms, _ := body["my_permissions"].([]any)
		if !slices.Contains(perms, any("dept.admin")) || slices.Contains(perms, any("system.admin")) {
			t.Errorf("my_permissions = %v", perms)
		}
		// Dana isn't in IT, so it doesn't exist as far as she can tell.
		resp, body = dana.do("GET", "/api/v1/departments", nil, nil)
		expect(t, resp, 200)
		if items := body["items"].([]any); len(items) != 1 {
			t.Errorf("dana's departments = %v", items)
		}
	})

	t.Run("settings vs core fields", func(t *testing.T) {
		resp, body := dana.do("PATCH", ca, map[string]any{"auto_close_days": 3}, dana.withCSRF())
		expect(t, resp, 200)
		if body["auto_close_days"] != float64(3) {
			t.Errorf("auto_close_days = %v", body["auto_close_days"])
		}
		resp, _ = dana.do("PATCH", ca, map[string]any{"name": "Client A Ltd"}, dana.withCSRF())
		expect(t, resp, 403)
		resp, body = admin.do("PATCH", ca, map[string]any{"name": "Client A Ltd"}, admin.withCSRF())
		expect(t, resp, 200)
		if body["name"] != "Client A Ltd" {
			t.Errorf("name = %v", body["name"])
		}
	})

	var hardware string
	t.Run("members and categories", func(t *testing.T) {
		resp, _ := dana.do("POST", ca+"/members", map[string]string{"username": "carl", "role_id": dana.roleID("requester")}, dana.withCSRF())
		expect(t, resp, 201)
		resp, _ = dana.do("POST", ca+"/members", map[string]string{"username": "nobody", "role_id": dana.roleID("requester")}, dana.withCSRF())
		expect(t, resp, 422)
		resp, _ = dana.do("POST", ca+"/members", map[string]string{"username": "ivy", "role_id": dana.roleID("system.admin")}, dana.withCSRF())
		expect(t, resp, 422) // global roles can't be handed out here
		resp, body := dana.do("GET", ca+"/members", nil, nil)
		expect(t, resp, 200)
		if items := body["items"].([]any); len(items) != 2 {
			t.Errorf("members = %v", items)
		}
		_, me := dana.do("GET", "/api/v1/auth/session", nil, nil)
		resp, _ = dana.do("DELETE", ca+"/members/"+me["user"].(map[string]any)["id"].(string), nil, dana.withCSRF())
		expect(t, resp, 409)

		resp, body = dana.do("POST", ca+"/categories", map[string]string{"name": "Hardware"}, dana.withCSRF())
		expect(t, resp, 201)
		hardware = body["id"].(string)
	})

	t.Run("requester", func(t *testing.T) {
		resp, body := carl.do("GET", ca+"/categories", nil, nil)
		expect(t, resp, 200)
		if items := body["items"].([]any); len(items) != 1 {
			t.Errorf("categories = %v", items)
		}
		for _, c := range []struct{ method, path string }{
			{"GET", ca + "/members"}, {"POST", ca + "/categories"}, {"GET", ca + "/group-mappings"}, {"PATCH", ca},
			{"GET", ca + "/group-mappings/providers"}, {"PUT", ca + "/group-mappings/order"},
		} {
			resp, _ := carl.do(c.method, c.path, map[string]any{}, carl.withCSRF())
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s: %d, want 403", c.method, c.path, resp.StatusCode)
			}
		}
		resp, body = carl.do("POST", ca+"/tickets", map[string]string{"title": "Laptop won't boot", "category_id": hardware}, carl.withCSRF())
		expect(t, resp, 201)
		if body["key"] != "CA-1" || body["category"].(map[string]any)["name"] != "Hardware" {
			t.Errorf("ticket = %v", body)
		}
	})

	t.Run("prefix locked once tickets exist", func(t *testing.T) {
		resp, _ := admin.do("PATCH", ca, map[string]any{"ticket_prefix": "CLA"}, admin.withCSRF())
		expect(t, resp, 409)
	})

	t.Run("group mappings", func(t *testing.T) {
		provider := uuid.Must(uuid.NewV7())
		if _, err := admin.pool.ExecContext(t.Context(), `INSERT INTO auth_providers (id, kind, name) VALUES (?1, 'ldap', 'Client A AD')`, provider); err != nil {
			t.Fatal(err)
		}
		in := map[string]any{"provider_id": provider, "group_name": "Staff", "role_id": dana.roleID("requester"), "precedence": 1}
		resp, _ := dana.do("POST", ca+"/group-mappings", in, dana.withCSRF())
		expect(t, resp, 201)
		resp, _ = dana.do("POST", ca+"/group-mappings", map[string]any{"provider_id": provider, "group_name": "Other", "role_id": dana.roleID("requester"), "precedence": 1}, dana.withCSRF())
		expect(t, resp, 422)

		// A department admin can pick providers but not read their settings.
		resp, body := dana.do("GET", ca+"/group-mappings/providers", nil, nil)
		expect(t, resp, 200)
		items := body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("providers = %v", items)
		}
		if p := items[0].(map[string]any); p["name"] != "Client A AD" || p["kind"] != "ldap" || len(p) != 4 {
			t.Errorf("provider = %v (want id, name, kind and enabled only)", p)
		}
		resp, _ = dana.do("GET", "/api/v1/auth-providers", nil, nil)
		expect(t, resp, 403)

		resp, body = dana.do("POST", ca+"/group-mappings", map[string]any{"provider_id": provider, "group_name": "IT", "role_id": dana.roleID("technician"), "precedence": 2}, dana.withCSRF())
		expect(t, resp, 201)
		itID := body["id"]
		_, body = dana.do("GET", ca+"/group-mappings", nil, nil)
		var staffID any
		for _, it := range body["items"].([]any) {
			if m := it.(map[string]any); m["group_name"] == "Staff" {
				staffID = m["id"]
			}
		}
		resp, _ = dana.do("PUT", ca+"/group-mappings/order", map[string]any{"provider_id": provider, "ids": []any{staffID, itID}}, dana.withCSRF())
		expect(t, resp, 204)
		_, body = dana.do("GET", ca+"/group-mappings", nil, nil)
		if first := body["items"].([]any)[0].(map[string]any); first["group_name"] != "Staff" || first["precedence"] != float64(2) {
			t.Errorf("after reorder, first = %v", first)
		}
		resp, _ = dana.do("PUT", ca+"/group-mappings/order", map[string]any{"provider_id": provider, "ids": []any{staffID}}, dana.withCSRF())
		expect(t, resp, 422)
	})

	t.Run("archive", func(t *testing.T) {
		resp, _ := dana.do("POST", ca+"/archive", nil, dana.withCSRF())
		expect(t, resp, 403)
		resp, _ = admin.do("POST", ca+"/archive", nil, admin.withCSRF())
		expect(t, resp, 204)
		resp, _ = dana.do("GET", ca, nil, nil)
		expect(t, resp, 404)
		resp, body := admin.do("GET", ca, nil, nil)
		expect(t, resp, 200)
		if body["archived"] != true {
			t.Errorf("archived = %v", body["archived"])
		}
		resp, _ = dana.do("GET", "/api/v1/departments?archived=true", nil, nil)
		expect(t, resp, 403)
		resp, body = admin.do("GET", "/api/v1/departments?archived=true", nil, nil)
		expect(t, resp, 200)
		if items := body["items"].([]any); len(items) != 2 {
			t.Errorf("all departments = %v", items)
		}
		resp, _ = admin.do("POST", ca+"/restore", nil, admin.withCSRF())
		expect(t, resp, 204)
		resp, _ = dana.do("GET", ca, nil, nil)
		expect(t, resp, 200)
	})
}
