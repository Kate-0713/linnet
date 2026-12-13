// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAlertSourcesOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dadmin := admin.member("dana", "department_admin")
	tech := admin.member("tech", "technician")
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	src := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string) + "/alert-sources"
	_, me := tech.do("GET", "/api/v1/auth/session", nil, nil)
	techID := me["user"].(map[string]any)["id"].(string)
	body := map[string]any{"name": "Kuma", "format": "uptime_kuma", "requester_id": techID, "active": true, "impact": "high"}

	resp, _ = tech.do("GET", src, nil, nil)
	expect(t, resp, 403)
	resp, _ = tech.do("POST", src, body, tech.withCSRF())
	expect(t, resp, 403)

	resp, made := dadmin.do("POST", src, body, dadmin.withCSRF())
	expect(t, resp, 201)
	tok, _ := made["token"].(string)
	if !strings.HasPrefix(tok, "lna_") || resp.Header.Get("Cache-Control") != "no-store" || made["impact"] != "high" {
		t.Fatalf("created %v", made)
	}
	id := src + "/" + made["id"].(string)
	_, list := dadmin.do("GET", src, nil, nil)
	if strings.Contains(dadmin.lastRaw, tok) || len(list["items"].([]any)) != 1 {
		t.Errorf("list %v", list)
	}

	// A monitoring tool: no cookies, no CSRF token, any Content-Type.
	post := func(token, body, ct string, authz ...string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, admin.srv.URL+"/api/v1/alerts/"+token, strings.NewReader(body))
		req.Header.Set("Content-Type", ct)
		for _, a := range authz {
			req.Header.Set("Authorization", a)
		}
		resp, err := (&http.Client{}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}
	down := `{"heartbeat":{"status":0,"msg":"timeout"},"monitor":{"id":1,"name":"VPN"}}`
	code, out := post(tok, down, "application/json")
	if code != 200 || out["results"].([]any)[0].(map[string]any)["outcome"] != "created" {
		t.Fatalf("receive: %d %v", code, out)
	}
	// Grafana with its Authorization header set: ignored, not a 401.
	code, out = post(tok, down, "text/plain; charset=utf-8", "Basic Zm9vOmJhcg==")
	if code != 200 || out["results"].([]any)[0].(map[string]any)["outcome"] != "repeat" {
		t.Errorf("repeat: %d %v", code, out)
	}
	if code, _ := post(tok, `{"heartbeat":`, "application/json"); code != 400 {
		t.Errorf("bad JSON: %d", code)
	}
	if code, _ := post("lna_wrong", down, "application/json"); code != 404 {
		t.Errorf("wrong token: %d", code)
	}
	if code, _ := post(tok, `{"x":"`+strings.Repeat("a", 1<<20)+`"}`, "application/json"); code != 413 {
		t.Errorf("too large: %d", code)
	}
	_, as := dadmin.do("GET", id+"/alerts", nil, nil)
	items := as["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["count"] != float64(2) || items[0].(map[string]any)["ticket_title"] != "VPN is down" {
		t.Errorf("alerts %v", as)
	}

	resp, rot := dadmin.do("POST", id+"/rotate-token", nil, dadmin.withCSRF())
	expect(t, resp, 200)
	if code, _ := post(tok, down, "application/json"); code != 404 {
		t.Errorf("old token: %d", code)
	}
	if code, _ := post(rot["token"].(string), down, "application/json"); code != 200 {
		t.Errorf("new token: %d", code)
	}
	body["active"] = false
	resp, upd := dadmin.do("PUT", id, body, dadmin.withCSRF())
	expect(t, resp, 200)
	if upd["active"] != false || upd["token"] != nil {
		t.Errorf("updated %v", upd)
	}
	resp, _ = dadmin.do("DELETE", id, nil, dadmin.withCSRF())
	expect(t, resp, 204)
	resp, _ = dadmin.do("DELETE", id, nil, dadmin.withCSRF())
	expect(t, resp, 404)
}
