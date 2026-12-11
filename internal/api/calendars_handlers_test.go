// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"testing"
)

func TestCalendarsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dadmin := admin.member("dana", "department_admin")
	req := admin.member("req", "requester")

	week := [7][][2]string{{}, {{"09:00", "12:30"}, {"13:30", "17:30"}}, {{"09:00", "17:30"}}, {{"09:00", "17:30"}}, {{"09:00", "17:30"}}, {{"09:00", "17:00"}}, {}}
	body := map[string]any{
		"name": "Office", "timezone": "Europe/London", "hours": week, "regions": []string{"england-and-wales"},
		"closures": []map[string]string{{"date": "--12-24", "name": "Christmas Eve"}},
	}
	resp, _ = dadmin.do("POST", "/api/v1/calendars", body, dadmin.withCSRF())
	expect(t, resp, 403)
	resp, cal := admin.do("POST", "/api/v1/calendars", body, admin.withCSRF())
	expect(t, resp, 201)
	id := cal["id"].(string)
	if hours := cal["hours"].([]any)[1].([]any); len(hours) != 2 || hours[1].([]any)[1] != "17:30" {
		t.Errorf("hours = %v", cal["hours"])
	}
	if up := cal["upcoming"].([]any); len(up) == 0 {
		t.Errorf("no upcoming closed days: %v", cal)
	}

	for name, bad := range map[string]map[string]any{
		"bad time":    {"hours": [7][][2]string{1: {{"9am", "5pm"}}}},
		"bad closure": {"closures": []map[string]string{{"date": "24/12", "name": "x"}}},
		"24:30":       {"hours": [7][][2]string{1: {{"09:00", "24:30"}}}},
	} {
		resp, _ := admin.do("PATCH", "/api/v1/calendars/"+id, bad, admin.withCSRF())
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}

	// Anyone signed in can list them; department admins pick one.
	resp, list := req.do("GET", "/api/v1/calendars", nil, nil)
	expect(t, resp, 200)
	if len(list["items"].([]any)) != 1 {
		t.Errorf("list = %v", list)
	}
	resp, regions := req.do("GET", "/api/v1/calendars/regions", nil, nil)
	expect(t, resp, 200)
	if len(regions["items"].([]any)) != 3 {
		t.Errorf("regions = %v", regions)
	}

	_, depts := dadmin.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	resp, d := dadmin.do("PATCH", dept, map[string]any{"business_calendar_id": id}, dadmin.withCSRF())
	expect(t, resp, 200)
	if d["business_calendar_id"] != id {
		t.Errorf("department = %v", d)
	}
	resp, _ = dadmin.do("PATCH", dept, map[string]any{"business_calendar_id": "01a2d000-0000-7000-8000-000000000000"}, dadmin.withCSRF())
	expect(t, resp, 422)

	resp, _ = admin.do("DELETE", "/api/v1/calendars/"+id, nil, admin.withCSRF())
	expect(t, resp, 409)
	resp, d = dadmin.do("PATCH", dept, map[string]any{"business_calendar_id": nil}, dadmin.withCSRF())
	expect(t, resp, 200)
	if d["business_calendar_id"] != nil {
		t.Errorf("cleared department = %v", d)
	}
	resp, _ = admin.do("DELETE", "/api/v1/calendars/"+id, nil, admin.withCSRF())
	expect(t, resp, 204)
}
