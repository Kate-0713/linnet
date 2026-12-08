// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/url"
	"testing"
)

func TestSearchAndViewsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")
	_, depts := admin.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)

	for _, title := range []string{"Printer jammed", "VPN keeps dropping", "Printer out of toner"} {
		resp, _ := tech.do("POST", dept+"/tickets", map[string]string{"title": title}, tech.withCSRF())
		expect(t, resp, 201)
	}
	count := func(c *harness, query string) int {
		t.Helper()
		resp, body := c.do("GET", dept+"/tickets?"+query, nil, nil)
		expect(t, resp, 200)
		return len(body["items"].([]any))
	}

	if n := count(tech, "q="+url.QueryEscape("printer -toner")); n != 1 {
		t.Errorf("printer -toner: %d", n)
	}
	if n := count(tech, "q="+url.QueryEscape("printer")+"&sort=oldest&limit=1"); n != 1 {
		t.Errorf("limit: %d", n)
	}
	resp, body := tech.do("GET", dept+"/tickets?q="+url.QueryEscape("status:bogus"), nil, nil)
	expect(t, resp, 422)
	if errs, _ := body["errors"].(map[string]any); errs["q"] == nil {
		t.Errorf("errors = %v", body)
	}
	resp, _ = tech.do("GET", dept+"/tickets?cursor=garbage", nil, nil)
	expect(t, resp, 422)

	// Save a view and run it, adding more terms on top.
	resp, body = tech.do("POST", dept+"/views", map[string]any{"name": "Printers", "query": "printer"}, tech.withCSRF())
	expect(t, resp, 201)
	view := body["id"].(string)
	if body["editable"] != true || body["shared"] != false {
		t.Errorf("view = %v", body)
	}
	if n := count(tech, "view="+view); n != 2 {
		t.Errorf("view: %d", n)
	}
	if n := count(tech, "view="+view+"&q=toner"); n != 1 {
		t.Errorf("view + q: %d", n)
	}
	resp, _ = tech.do("POST", dept+"/views", map[string]any{"name": "Team", "query": "is:open", "shared": true}, tech.withCSRF())
	expect(t, resp, 403)

	// Someone else's personal view is invisible.
	other := admin.member("other", "technician")
	resp, _ = other.do("GET", dept+"/tickets?view="+view, nil, nil)
	expect(t, resp, 404)
	resp, _ = other.do("DELETE", dept+"/views/"+view, nil, other.withCSRF())
	expect(t, resp, 404)

	resp, _ = tech.do("PATCH", dept+"/views/"+view, map[string]any{"query": "printer -jammed"}, tech.withCSRF())
	expect(t, resp, 200)
	if n := count(tech, "view="+view); n != 1 {
		t.Errorf("after edit: %d", n)
	}
	resp, _ = tech.do("DELETE", dept+"/views/"+view, nil, tech.withCSRF())
	expect(t, resp, 204)
}

func TestSettingsAndDateSearchOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")

	resp, body := tech.do("GET", "/api/v1/settings", nil, nil)
	expect(t, resp, 200)
	if body["timezone"] != "UTC" {
		t.Errorf("default timezone = %v", body["timezone"])
	}
	resp, _ = tech.do("PATCH", "/api/v1/settings", map[string]string{"timezone": "Europe/London"}, tech.withCSRF())
	expect(t, resp, 403)
	resp, _ = admin.do("PATCH", "/api/v1/settings", map[string]string{"timezone": "Narnia/Lamppost"}, admin.withCSRF())
	expect(t, resp, 422)
	resp, body = admin.do("PATCH", "/api/v1/settings", map[string]string{"timezone": "Europe/London"}, admin.withCSRF())
	expect(t, resp, 200)
	if body["timezone"] != "Europe/London" {
		t.Errorf("timezone = %v", body["timezone"])
	}

	_, depts := admin.do("GET", "/api/v1/departments", nil, nil)
	tickets := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string) + "/tickets"
	resp, _ = tech.do("POST", tickets, map[string]string{"title": "Made just now"}, tech.withCSRF())
	expect(t, resp, 201)
	for q, want := range map[string]int{"created:today": 1, "created:yesterday": 0, "created:7d made": 1, "updated:<2000-01-01": 0} {
		resp, body := tech.do("GET", tickets+"?q="+url.QueryEscape(q), nil, nil)
		expect(t, resp, 200)
		if n := len(body["items"].([]any)); n != want {
			t.Errorf("%s: %d results, want %d", q, n, want)
		}
	}
	resp, _ = tech.do("GET", tickets+"?sort=relevance", nil, nil)
	expect(t, resp, 422)
}
