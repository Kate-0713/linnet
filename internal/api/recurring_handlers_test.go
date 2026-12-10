// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"testing"
	"time"
)

func TestRecurringOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	deptAdmin := admin.member("deptadmin", "department_admin")
	tech := admin.member("tech", "technician")
	req := admin.member("req", "requester")
	outsider := admin.member("outsider", "")
	_, body := deptAdmin.do("GET", "/api/v1/departments", nil, nil)
	base := "/api/v1/departments/" + body["items"].([]any)[0].(map[string]any)["id"].(string)
	_, body = deptAdmin.do("GET", base+"/members", nil, nil)
	var techID string
	for _, m := range body["items"].([]any) {
		if mm := m.(map[string]any); mm["username"] == "tech" {
			techID, _ = mm["user_id"].(string)
		}
	}
	if techID == "" {
		t.Fatalf("members = %v", body)
	}

	// Department admin creates a template and a schedule.
	resp, tpl := deptAdmin.do("POST", base+"/templates", map[string]any{
		"name": "Backups", "title": "Check last night's backups", "urgency": "high",
		"assignee_id": techID, "due_after_hours": 8,
	}, deptAdmin.withCSRF())
	expect(t, resp, 201)
	if tpl["priority"] != nil || tpl["assignee_id"] != techID || tpl["due_after_hours"] != float64(8) {
		t.Errorf("template = %v", tpl)
	}
	tplURL := base + "/templates/" + tpl["id"].(string)

	resp, body = deptAdmin.do("POST", base+"/schedules/preview", map[string]any{
		"rrule": "FREQ=WEEKLY;BYDAY=MO,TH", "starts_at": "2026-01-05T08:30", "timezone": "Europe/London",
	}, deptAdmin.withCSRF())
	expect(t, resp, 200)
	if up, _ := body["upcoming"].([]any); len(up) != 5 {
		t.Errorf("preview = %v", body)
	}

	resp, sched := deptAdmin.do("POST", base+"/schedules", map[string]any{
		"template_id": tpl["id"], "rrule": "FREQ=DAILY", "starts_at": "2026-01-01T07:00",
		"timezone": "Europe/London", "skip_if_open": true,
	}, deptAdmin.withCSRF())
	expect(t, resp, 201)
	if sched["template_name"] != "Backups" || sched["starts_at"] != "2026-01-01T07:00" || len(sched["upcoming"].([]any)) != 5 {
		t.Errorf("schedule = %v", sched)
	}
	schedURL := base + "/schedules/" + sched["id"].(string)

	t.Run("every route needs recurring.manage", func(t *testing.T) {
		routes := []struct{ method, path string }{
			{"GET", base + "/templates"}, {"POST", base + "/templates"},
			{"GET", tplURL}, {"PATCH", tplURL}, {"DELETE", tplURL},
			{"GET", base + "/schedules"}, {"POST", base + "/schedules"}, {"POST", base + "/schedules/preview"},
			{"GET", schedURL}, {"PATCH", schedURL}, {"DELETE", schedURL},
		}
		for _, rt := range routes {
			for _, c := range []struct {
				who  string
				h    *harness
				want int
			}{{"technician", tech, 403}, {"requester", req, 403}, {"outsider", outsider, 404}} {
				resp, _ := c.h.do(rt.method, rt.path, map[string]any{}, c.h.withCSRF())
				if resp.StatusCode != c.want {
					t.Errorf("%s %s %s = %d, want %d", c.who, rt.method, rt.path, resp.StatusCode, c.want)
				}
			}
		}
		// System admin holds it everywhere through system.admin.
		resp, _ := admin.do("GET", base+"/schedules", nil, nil)
		expect(t, resp, 200)
	})

	t.Run("validation and conflicts", func(t *testing.T) {
		resp, body := deptAdmin.do("POST", base+"/schedules", map[string]any{
			"template_id": tpl["id"], "rrule": "FREQ=MINUTELY", "starts_at": "2026-01-01 07:00",
		}, deptAdmin.withCSRF())
		expect(t, resp, 422)
		if errs := body["errors"].(map[string]any); errs["starts_at"] == nil {
			t.Errorf("errors = %v", errs)
		}
		resp, _ = deptAdmin.do("DELETE", tplURL, nil, deptAdmin.withCSRF())
		expect(t, resp, 409)
		resp, _ = deptAdmin.do("PATCH", tplURL, map[string]any{"priority": "critical", "assignee_id": nil}, deptAdmin.withCSRF())
		expect(t, resp, 200)
	})

	// The scheduler runs: the ticket shows where it came from.
	// Make it due without moving the clock (that would expire sessions).
	if _, err := admin.pool.ExecContext(t.Context(), `UPDATE recurring_schedules SET next_run_at = ?1`, admin.clock.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if res, err := admin.rec.RunDue(t.Context()); err != nil || res.Created != 1 {
		t.Fatalf("RunDue = %+v, %v", res, err)
	}
	resp, list := tech.do("GET", base+"/tickets", nil, nil)
	expect(t, resp, 200)
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("tickets = %v", list)
	}
	tk := items[0].(map[string]any)
	if tk["template_id"] != tpl["id"] || tk["schedule_id"] != sched["id"] || tk["priority"] != "critical" || tk["assignee"] != nil {
		t.Errorf("ticket = %v", tk)
	}
	_, s := deptAdmin.do("GET", schedURL, nil, nil)
	if s["last_result"] != "created" || s["last_ticket_number"] != float64(1) {
		t.Errorf("schedule after run = %v", s)
	}

	resp, _ = deptAdmin.do("PATCH", schedURL, map[string]any{"active": false}, deptAdmin.withCSRF())
	expect(t, resp, 200)
	resp, _ = deptAdmin.do("DELETE", schedURL, nil, deptAdmin.withCSRF())
	expect(t, resp, 204)
	resp, _ = deptAdmin.do("DELETE", tplURL, nil, deptAdmin.withCSRF())
	expect(t, resp, 204)
	_, list = tech.do("GET", base+"/tickets", nil, nil)
	if tk := list["items"].([]any)[0].(map[string]any); tk["template_id"] != nil || tk["schedule_id"] != nil {
		t.Errorf("links after delete = %v / %v", tk["template_id"], tk["schedule_id"])
	}
}
