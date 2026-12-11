// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "testing"

func TestSLAPoliciesOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dadmin := admin.member("dana", "department_admin")
	tech := admin.member("tech", "technician")
	req := admin.member("req", "requester")
	_, depts := req.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	pol := dept + "/sla-policies"

	resp, _ = tech.do("GET", pol, nil, nil)
	expect(t, resp, 403)
	resp, _ = tech.do("POST", pol, map[string]any{"name": "x", "resolve_mins": 60}, tech.withCSRF())
	expect(t, resp, 403)

	resp, crit := dadmin.do("POST", pol, map[string]any{"name": "Critical", "priorities": []string{"critical"}, "response_mins": 30, "resolve_mins": 240}, dadmin.withCSRF())
	expect(t, resp, 201)
	resp, def := dadmin.do("POST", pol, map[string]any{"name": "Default", "resolve_mins": 2400}, dadmin.withCSRF())
	expect(t, resp, 201)
	if crit["position"] != float64(0) || def["position"] != float64(1) || def["response_mins"] != nil {
		t.Errorf("created %v / %v", crit, def)
	}
	resp, _ = dadmin.do("POST", pol, map[string]any{"name": "No targets"}, dadmin.withCSRF())
	expect(t, resp, 422)

	resp, _ = req.do("POST", dept+"/tickets", map[string]any{"title": "Broken", "urgency": "high"}, req.withCSRF())
	expect(t, resp, 201)
	_, mine := req.do("GET", dept+"/tickets/1", nil, nil)
	if _, ok := mine["sla_policy"]; ok {
		t.Errorf("requester sees the SLA policy: %v", mine["sla_policy"])
	}
	if _, ok := mine["sla"]; ok {
		t.Errorf("requester sees SLA clocks: %v", mine["sla"])
	}
	_, seen := tech.do("GET", dept+"/tickets/1", nil, nil)
	if clocks, _ := seen["sla"].(map[string]any); clocks == nil || clocks["resolution"].(map[string]any)["state"] != "running" {
		t.Errorf("tech sees clocks %v", seen["sla"])
	}
	if p, _ := seen["sla_policy"].(map[string]any); p == nil || p["name"] != "Default" {
		t.Errorf("tech sees %v", seen["sla_policy"])
	}
	resp, seen = tech.do("PATCH", dept+"/tickets/1", map[string]any{"priority": "critical"}, tech.withCSRF())
	expect(t, resp, 200)
	if p, _ := seen["sla_policy"].(map[string]any); p == nil || p["name"] != "Critical" {
		t.Errorf("after triage: %v", seen["sla_policy"])
	}

	resp, list := dadmin.do("PUT", pol+"/order", map[string]any{"ids": []string{def["id"].(string), crit["id"].(string)}}, dadmin.withCSRF())
	expect(t, resp, 200)
	if items := list["items"].([]any); items[0].(map[string]any)["name"] != "Default" {
		t.Errorf("order = %v", items)
	}
	resp, _ = dadmin.do("DELETE", pol+"/"+crit["id"].(string), nil, dadmin.withCSRF())
	expect(t, resp, 409)
	resp, _ = dadmin.do("PATCH", pol+"/"+crit["id"].(string), map[string]any{"active": false}, dadmin.withCSRF())
	expect(t, resp, 200)
}
