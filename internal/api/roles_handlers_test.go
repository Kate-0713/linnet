// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"fmt"
	"testing"
)

func TestRolesAndGrantsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, body := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	adminID := body["user"].(map[string]any)["id"].(string)
	sam := admin.member("sam", "")
	_, me := sam.do("GET", "/api/v1/auth/session", nil, nil)
	samID := me["user"].(map[string]any)["id"].(string)
	_, depts := admin.do("GET", "/api/v1/departments", nil, nil)
	itTickets := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string) + "/tickets"
	adminRole, auditor, tech := admin.roleID("system.admin"), admin.roleID("auditor"), admin.roleID("technician")

	t.Run("permission catalogue", func(t *testing.T) {
		resp, _ := sam.do("GET", "/api/v1/permissions", nil, nil)
		expect(t, resp, 403)
		resp, body := admin.do("GET", "/api/v1/permissions", nil, nil)
		expect(t, resp, 200)
		byName := map[string]map[string]any{}
		for _, it := range body["items"].([]any) {
			p := it.(map[string]any)
			byName[p["name"].(string)] = p
		}
		for name, want := range map[string]string{
			"ticket.note":   "department [ticket.read_internal]",
			"ticket.reply":  "department [ticket.read ticket.reply_own]",
			"dept.admin":    "department []",
			"ticket.create": "department []",
		} {
			p := byName[name]
			if got := fmt.Sprint(p["scope"], " ", p["implies"]); got != want {
				t.Errorf("%s = %s, want %s", name, got, want)
			}
		}
		if p := byName["system.admin"]; p["scope"] != "global" || len(p["implies"].([]any)) < 10 {
			t.Errorf("system.admin = %v", p)
		}
	})

	t.Run("reviewing new permissions", func(t *testing.T) {
		resp, body := admin.do("POST", "/api/v1/roles", map[string]any{"name": "Old hand", "scope": "department", "permissions": []string{}}, admin.withCSRF())
		expect(t, resp, 201)
		if n := body["new_permissions"].([]any); len(n) != 0 {
			t.Errorf("a new role offers %v", n)
		}
		id := body["id"].(string)
		review := "/api/v1/roles/" + id + "/review"
		if _, err := admin.pool.ExecContext(context.Background(), `UPDATE roles SET reviewed_permissions = '[]' WHERE id = ?1`, id); err != nil {
			t.Fatal(err)
		}

		in := map[string]any{"add": []string{"kb.write"}, "dismiss": []string{"change.approve"}}
		resp, _ = sam.do("POST", review, in, sam.withCSRF())
		expect(t, resp, 403)
		resp, _ = admin.do("POST", review, in, nil)
		expect(t, resp, 403) // no CSRF token
		resp, body = admin.do("POST", review, in, admin.withCSRF())
		expect(t, resp, 200)
		if got := fmt.Sprint(body["permissions"]); got != "[kb.write]" {
			t.Errorf("permissions = %s", got)
		}
		resp, _ = admin.do("POST", review, in, admin.withCSRF())
		expect(t, resp, 422) // no longer on offer
		resp, _ = admin.do("POST", "/api/v1/roles/"+tech+"/review", map[string]any{"add": []string{}, "dismiss": []string{}}, admin.withCSRF())
		expect(t, resp, 409) // built in
		resp, _ = admin.do("DELETE", "/api/v1/roles/"+id, nil, admin.withCSRF())
		expect(t, resp, 204)
	})

	t.Run("custom roles", func(t *testing.T) {
		in := map[string]any{"name": "Triage", "scope": "department", "permissions": []string{"ticket.read", "ticket.assign"}}
		resp, _ := sam.do("POST", "/api/v1/roles", in, sam.withCSRF())
		expect(t, resp, 403)
		resp, body := admin.do("POST", "/api/v1/roles", in, admin.withCSRF())
		expect(t, resp, 201)
		triage := "/api/v1/roles/" + body["id"].(string)
		resp, _ = admin.do("POST", "/api/v1/roles", map[string]any{"name": "TRIAGE", "scope": "department", "permissions": []string{}}, admin.withCSRF())
		expect(t, resp, 422) // names are unique ignoring case

		resp, body = admin.do("PATCH", triage, map[string]any{"permissions": []string{"ticket.read", "ticket.assign", "ticket.update"}, "require_mfa": true}, admin.withCSRF())
		expect(t, resp, 200)
		if len(body["permissions"].([]any)) != 3 || body["require_mfa"] != true || body["name"] != "Triage" {
			t.Errorf("after patch = %v", body)
		}
		resp, body = admin.do("PATCH", triage, map[string]any{"permissions": []string{"system.admin"}}, admin.withCSRF())
		expect(t, resp, 422)
		if errs, _ := body["errors"].(map[string]any); errs["permissions"] == nil {
			t.Errorf("errors = %v", body)
		}
		resp, _ = admin.do("DELETE", triage, nil, admin.withCSRF())
		expect(t, resp, 204)
	})

	t.Run("built-in rules", func(t *testing.T) {
		resp, _ := admin.do("PATCH", "/api/v1/roles/"+adminRole, map[string]any{"name": "Root"}, admin.withCSRF())
		expect(t, resp, 409) // locked
		resp, body := admin.do("PATCH", "/api/v1/roles/"+adminRole, map[string]any{"require_mfa": true}, admin.withCSRF())
		expect(t, resp, 200) // MFA policy is settable even on the locked role
		if body["require_mfa"] != true {
			t.Errorf("require_mfa = %v", body["require_mfa"])
		}
		admin.relaxAdminMFA()
		resp, _ = admin.do("PATCH", "/api/v1/roles/"+tech, map[string]any{"name": "Engineer"}, admin.withCSRF())
		expect(t, resp, 200) // other built-ins are editable
		resp, _ = admin.do("DELETE", "/api/v1/roles/"+tech, nil, admin.withCSRF())
		expect(t, resp, 409)
	})

	t.Run("auditor grant opens every department read-only", func(t *testing.T) {
		resp, _ := sam.do("GET", itTickets, nil, nil)
		expect(t, resp, 404)
		resp, _ = sam.do("PUT", "/api/v1/users/"+samID+"/global-roles/"+auditor, nil, sam.withCSRF())
		expect(t, resp, 403)
		resp, _ = admin.do("PUT", "/api/v1/users/"+samID+"/global-roles/"+auditor, nil, admin.withCSRF())
		expect(t, resp, 204)
		resp, _ = sam.do("GET", itTickets, nil, nil)
		expect(t, resp, 200)
		resp, _ = sam.do("POST", itTickets, map[string]string{"title": "x"}, sam.withCSRF())
		expect(t, resp, 403)
		resp, body := admin.do("GET", "/api/v1/users/"+samID, nil, nil)
		expect(t, resp, 200)
		if roles, _ := body["global_roles"].([]any); len(roles) != 1 || roles[0].(map[string]any)["key"] != "auditor" {
			t.Errorf("global_roles = %v", body["global_roles"])
		}
		resp, _ = admin.do("DELETE", "/api/v1/users/"+samID+"/global-roles/"+auditor, nil, admin.withCSRF())
		expect(t, resp, 204)
		resp, _ = sam.do("GET", itTickets, nil, nil)
		expect(t, resp, 404)
	})

	t.Run("guards", func(t *testing.T) {
		resp, _ := admin.do("PUT", "/api/v1/users/"+samID+"/global-roles/"+tech, nil, admin.withCSRF())
		expect(t, resp, 422)
		resp, _ = admin.do("DELETE", "/api/v1/users/"+adminID+"/global-roles/"+adminRole, nil, admin.withCSRF())
		expect(t, resp, 409) // yourself
		resp, _ = admin.do("PUT", "/api/v1/users/"+samID+"/global-roles/"+adminRole, nil, admin.withCSRF())
		expect(t, resp, 204)
		// With two admins, one may revoke the other: Sam is still left.
		resp, _ = sam.do("DELETE", "/api/v1/users/"+adminID+"/global-roles/"+adminRole, nil, sam.withCSRF())
		expect(t, resp, 204)
		resp, _ = sam.do("POST", "/api/v1/users/"+samID+"/deactivate", nil, sam.withCSRF())
		expect(t, resp, 409) // and Sam can't deactivate himself
	})
}
