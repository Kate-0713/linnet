// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"net/http"
	"testing"
)

func newChangeTemplate(name string) map[string]any {
	return map[string]any{
		"name": name, "title": "Monthly patching", "risk": "low", "duration_minutes": 90,
		"implementation_md": "**patch** <script>x()</script>", "rollback_md": "restore",
	}
}

func TestStandardChangeTemplatesOverHTTP(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	templates := w.base + "/change-templates"

	resp, x := w.tech.do("POST", templates, newChangeTemplate("Patching"), w.tech.withCSRF())
	expect(t, resp, 201)
	one := fmt.Sprintf("%s/%v", templates, x["id"])
	if x["status"] != "draft" || x["duration_minutes"] != 90.0 || resp.Header.Get("ETag") != `"v1"` {
		t.Fatalf("created %v, ETag %s", x, resp.Header.Get("ETag"))
	}
	// Out of range, including a number big enough to wrap a duration round.
	for _, n := range []int64{0, -5, 43201, 307445734561826} {
		bad := newChangeTemplate("Bad")
		bad["duration_minutes"] = n
		resp, _ = w.tech.do("POST", templates, bad, w.tech.withCSRF())
		expect(t, resp, 422)
	}
	// Not usable until approved.
	start := map[string]any{"planned_start": "2027-01-09T09:00:00Z"}
	resp, _ = w.tech.do("POST", one+"/raise", start, w.tech.withCSRF())
	expect(t, resp, 409)

	resp, people := w.tech.do("GET", one+"/approvers", nil, nil)
	expect(t, resp, 200)
	if len(people["items"].([]any)) == 0 {
		t.Fatal("no candidates")
	}
	submit := map[string]any{"approvers": []string{w.userID(t, "cleo")}}
	resp, _ = w.tech.do("POST", one+"/submit", submit, ifMatchHeader(w.tech, `"v9"`))
	expect(t, resp, 412)
	resp, x = w.tech.do("POST", one+"/submit", submit, ifMatchHeader(w.tech, `"v1"`))
	expect(t, resp, 200)
	if x["status"] != "awaiting_approval" {
		t.Fatalf("submitted: %v", x["status"])
	}

	// The list says whose answer it's waiting for.
	for who, want := range map[*harness]bool{w.approver: true, w.tech: false} {
		resp, list := who.do("GET", templates, nil, nil)
		expect(t, resp, 200)
		if got := list["items"].([]any)[0].(map[string]any)["can_decide"]; got != want {
			t.Errorf("can_decide = %v, want %v", got, want)
		}
	}

	approve := map[string]any{"decision": "approve", "plan_version": 1}
	resp, _ = w.tech.do("POST", one+"/decision", approve, w.tech.withCSRF())
	expect(t, resp, 403)
	resp, _ = w.approver.do("POST", one+"/decision", approve, nil) // no CSRF token
	expect(t, resp, 403)
	resp, _ = w.approver.do("POST", one+"/decision", map[string]any{"decision": "maybe", "plan_version": 1}, w.approver.withCSRF())
	expect(t, resp, 422)
	resp, x = w.approver.do("POST", one+"/decision", approve, w.approver.withCSRF())
	expect(t, resp, 200)
	if x["status"] != "approved" {
		t.Fatalf("approved: %v", x["status"])
	}

	// The list and the trail.
	resp, list := w.auditor.do("GET", templates, nil, nil)
	expect(t, resp, 200)
	if got := list["items"].([]any)[0].(map[string]any); got["can_raise"] != false || got["status"] != "approved" {
		t.Errorf("auditor's list: %v", got)
	}
	resp, trail := w.tech.do("GET", one+"/events", nil, nil)
	expect(t, resp, 200)
	if n := len(trail["items"].([]any)); n != 4 {
		t.Errorf("%d events", n)
	}

	resp, c := w.tech.do("POST", one+"/raise", start, w.tech.withCSRF())
	expect(t, resp, 201)
	if c["type"] != "standard" || c["status"] != "scheduled" || c["planned_end"] != "2027-01-09T10:30:00Z" || c["template_id"] != x["id"] {
		t.Errorf("raised %v", c)
	}
	resp, _ = w.tech.do("PATCH", fmt.Sprintf("%s/%v", w.changes, c["number"]), map[string]any{"risk": "high"}, w.tech.withCSRF())
	expect(t, resp, 422)

	for name, tc := range map[string]struct {
		h           *harness
		read, write int
	}{
		"another technician": {w.other, 200, 403},
		"auditor":            {w.auditor, 200, 403},
		"requester":          {w.req, 403, 403},
	} {
		for _, path := range []string{templates, one, one + "/events"} {
			if resp, _ := tc.h.do("GET", path, nil, nil); resp.StatusCode != tc.read {
				t.Errorf("%s: GET %s = %d, want %d", name, path, resp.StatusCode, tc.read)
			}
		}
		for _, r := range []struct {
			method, path string
			body         any
		}{
			{"PATCH", one, map[string]any{"name": "mine now"}},
			{"DELETE", one, nil},
			{"POST", one + "/withdraw", nil},
			{"PUT", one + "/approvers", submit},
		} {
			if resp, _ := tc.h.do(r.method, r.path, r.body, tc.h.withCSRF()); resp.StatusCode != tc.write {
				t.Errorf("%s: %s %s = %d, want %d", name, r.method, r.path, resp.StatusCode, tc.write)
			}
		}
	}
	for _, h := range []*harness{w.approver, w.auditor, w.req} {
		resp, _ = h.do("POST", one+"/raise", start, h.withCSRF())
		expect(t, resp, 403)
	}
	resp, _ = w.tech.do("GET", "/api/v1/departments/0198c000-0000-7000-8000-000000000000/change-templates", nil, nil)
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
		t.Errorf("another department = %d", resp.StatusCode)
	}

	resp, x = w.approver.do("POST", one+"/withdraw", nil, w.approver.withCSRF())
	expect(t, resp, 200)
	if x["status"] != "draft" {
		t.Errorf("withdrawn: %v", x["status"])
	}
	resp, x = w.tech.do("PATCH", one, map[string]any{"duration_minutes": 30}, w.tech.withCSRF())
	expect(t, resp, 200)
	if x["duration_minutes"] != 30.0 || x["name"] != "Patching" || x["plan_version"] != 2.0 {
		t.Errorf("edited: %v", x)
	}
	resp, _ = w.tech.do("DELETE", one, nil, w.tech.withCSRF())
	expect(t, resp, 204)
}

func TestRecurringStandardChangesOverHTTP(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	templates, schedules := w.base+"/change-templates", w.base+"/change-schedules"
	manager := w.admin.member("meg", "department_admin")

	resp, x := w.tech.do("POST", templates, newChangeTemplate("Patching"), w.tech.withCSRF())
	expect(t, resp, 201)
	one := fmt.Sprintf("%s/%v", templates, x["id"])
	body := map[string]any{"template_id": x["id"], "rrule": "FREQ=WEEKLY", "starts_at": "2027-01-09T09:00", "lead_minutes": 4320}
	resp, _ = manager.do("POST", schedules, body, manager.withCSRF())
	expect(t, resp, 422) // not approved yet
	resp, _ = w.tech.do("POST", one+"/submit", map[string]any{"approvers": []string{w.userID(t, "cleo")}}, w.tech.withCSRF())
	expect(t, resp, 200)
	resp, _ = w.approver.do("POST", one+"/decision", map[string]any{"decision": "approve", "plan_version": 1}, w.approver.withCSRF())
	expect(t, resp, 200)

	resp, s := manager.do("POST", schedules, body, manager.withCSRF())
	expect(t, resp, 201)
	if s["template_name"] != "Patching" || s["lead_minutes"] != 4320.0 || s["template_approved"] != true || s["next_raise_at"] == nil {
		t.Errorf("created %v", s)
	}
	schedule := fmt.Sprintf("%s/%v", schedules, s["id"])
	resp, _ = manager.do("POST", schedules, body, nil) // no CSRF token
	expect(t, resp, 403)

	// Recurring schedules are for department admins.
	for name, h := range map[string]*harness{"technician": w.tech, "approver": w.approver, "auditor": w.auditor, "requester": w.req} {
		for _, path := range []string{schedules, schedule} {
			if resp, _ := h.do("GET", path, nil, nil); resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s: GET %s = %d", name, path, resp.StatusCode)
			}
		}
		resp, _ := h.do("POST", schedules, body, h.withCSRF())
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: create = %d", name, resp.StatusCode)
		}
	}

	// recurring.manage alone mustn't be a way to raise changes.
	resp, role := w.admin.do("POST", "/api/v1/roles", map[string]any{
		"name": "Scheduler", "scope": "department", "permissions": []string{"recurring.manage", "change.read"},
	}, w.admin.withCSRF())
	expect(t, resp, 201)
	half := w.admin.member("sam", "")
	if _, err := w.admin.pool.ExecContext(t.Context(), `INSERT INTO memberships (user_id, department_id, role_id)
		SELECT ?1, id, ?2 FROM departments WHERE slug = 'it'`, w.userID(t, "sam"), role["id"]); err != nil {
		t.Fatal(err)
	}
	resp, _ = half.do("GET", schedule, nil, nil)
	expect(t, resp, 200)
	resp, _ = half.do("POST", schedules, body, half.withCSRF())
	expect(t, resp, 403)
	resp, _ = half.do("PATCH", schedule, map[string]any{"active": false}, half.withCSRF())
	expect(t, resp, 403)

	resp, s = manager.do("PATCH", schedule, map[string]any{"active": false}, manager.withCSRF())
	expect(t, resp, 200)
	if s["active"] != false || s["next_raise_at"] != nil || s["raised_by"] == nil {
		t.Errorf("paused %v", s)
	}
	resp, _ = w.tech.do("DELETE", one, nil, w.tech.withCSRF())
	expect(t, resp, 409)
	resp, _ = manager.do("DELETE", schedule, nil, manager.withCSRF())
	expect(t, resp, 204)
	resp, _ = w.tech.do("DELETE", one, nil, w.tech.withCSRF())
	expect(t, resp, 204)
}
