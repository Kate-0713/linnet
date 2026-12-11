// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
)

func TestWebhooksOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dadmin := admin.member("dana", "department_admin")
	tech := admin.member("tech", "technician")
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	hooks := dept + "/webhooks"
	body := map[string]any{"name": "Chat", "url": "https://hooks.example.com/in", "events": []string{"ticket.created"}}

	resp, _ = tech.do("GET", hooks, nil, nil)
	expect(t, resp, 403)
	resp, _ = tech.do("POST", hooks, body, tech.withCSRF())
	expect(t, resp, 403)
	resp, _ = dadmin.do("POST", hooks, body, nil) // no CSRF token
	expect(t, resp, 403)

	resp, made := dadmin.do("POST", hooks, body, dadmin.withCSRF())
	expect(t, resp, 201)
	secret, _ := made["secret"].(string)
	if len(secret) < 40 || resp.Header.Get("Cache-Control") != "no-store" || made["active"] != true {
		t.Errorf("created %v", made)
	}
	id := hooks + "/" + made["id"].(string)
	_, list := dadmin.do("GET", hooks, nil, nil)
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["secret"] != nil || len(list["event_types"].([]any)) == 0 {
		t.Errorf("list %v", list)
	}

	resp, _ = dadmin.do("POST", hooks, map[string]any{"name": "Local", "url": "http://10.0.0.5/hook", "events": []string{"ticket.created"}}, dadmin.withCSRF())
	expect(t, resp, 422)
	resp, _ = dadmin.do("PATCH", id, map[string]any{"events": []string{"sla.breached"}}, dadmin.withCSRF())
	expect(t, resp, 422)
	resp, upd := dadmin.do("PATCH", id, map[string]any{"internal": true, "events": []string{"sla.breached"}}, dadmin.withCSRF())
	expect(t, resp, 200)
	if upd["internal"] != true || upd["secret"] != nil {
		t.Errorf("updated %v", upd)
	}
	resp, rot := dadmin.do("POST", id+"/rotate-secret", nil, dadmin.withCSRF())
	expect(t, resp, 200)
	if rot["secret"] == secret || rot["secret"] == "" {
		t.Errorf("rotated %v", rot)
	}
	resp, dl := dadmin.do("GET", id+"/deliveries", nil, nil)
	expect(t, resp, 200)
	if len(dl["items"].([]any)) != 0 {
		t.Errorf("deliveries %v", dl)
	}
	resp, _ = dadmin.do("DELETE", id, nil, dadmin.withCSRF())
	expect(t, resp, 204)
	resp, _ = dadmin.do("DELETE", id, nil, dadmin.withCSRF())
	expect(t, resp, 404)

	// Matrix rooms: the access token goes in and never comes out.
	resp, mx := dadmin.do("POST", hooks, map[string]any{
		"kind": "matrix", "name": "Ops room", "url": "https://matrix.example.org", "room": "!ops:example.org",
		"access_token": "syt_bot_secret", "events": []string{"ticket.created"},
	}, dadmin.withCSRF())
	expect(t, resp, 201)
	if mx["kind"] != "matrix" || mx["room"] != "!ops:example.org" || mx["secret"] != nil || mx["access_token"] != nil {
		t.Errorf("matrix created %v", mx)
	}
	resp, _ = dadmin.do("GET", hooks, nil, nil)
	expect(t, resp, 200)
	if strings.Contains(dadmin.lastRaw, "syt_bot_secret") || !strings.Contains(dadmin.lastRaw, "Ops room") {
		t.Error("access token in the list")
	}
	resp, _ = dadmin.do("POST", hooks+"/"+mx["id"].(string)+"/rotate-secret", nil, dadmin.withCSRF())
	expect(t, resp, 422)

	// Private destinations: system admins only, and not in GET /settings.
	pd := "/api/v1/settings/private-destinations"
	resp, _ = dadmin.do("GET", pd, nil, nil)
	expect(t, resp, 403)
	resp, _ = admin.do("PUT", pd, map[string]any{"private_destinations": []string{"10.0.0.0/4"}}, admin.withCSRF())
	expect(t, resp, 422)
	resp, got := admin.do("PUT", pd, map[string]any{"private_destinations": []string{"10.0.0.5", "192.168.1.0/24"}}, admin.withCSRF())
	expect(t, resp, 200)
	if ds := got["private_destinations"].([]any); len(ds) != 2 || ds[0] != "10.0.0.5/32" {
		t.Errorf("private destinations %v", got)
	}
	_, s := admin.do("GET", "/api/v1/settings", nil, nil)
	if _, ok := s["private_destinations"]; ok {
		t.Error("GET /settings exposes private destinations")
	}
	resp, _ = dadmin.do("POST", hooks, map[string]any{"name": "Local", "url": "http://10.0.0.5/hook", "events": []string{"ticket.created"}}, dadmin.withCSRF())
	expect(t, resp, 201)
}
