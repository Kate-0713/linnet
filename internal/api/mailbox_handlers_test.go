// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
)

func TestMailboxOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dadmin := admin.member("dana", "department_admin")
	tech := admin.member("tech", "technician")
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	mb := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string) + "/mailbox"
	body := map[string]any{
		"address": "it@acme.example", "host": "imap.acme.example", "username": "it@acme.example",
		"password": "hunter2-imap", "active": true, "require_auth": true,
	}

	resp, _ = tech.do("GET", mb, nil, nil)
	expect(t, resp, 403)
	resp, _ = tech.do("PUT", mb, body, tech.withCSRF())
	expect(t, resp, 403)
	resp, none := dadmin.do("GET", mb, nil, nil)
	expect(t, resp, 200)
	if none["configured"] != false || none["require_auth"] != true || none["port"] != float64(993) {
		t.Errorf("no mailbox: %v", none)
	}

	resp, _ = dadmin.do("PUT", mb, map[string]any{"address": "it@acme.example", "host": "10.0.0.5", "username": "u", "password": "p"}, dadmin.withCSRF())
	expect(t, resp, 422)
	if !strings.Contains(dadmin.lastRaw, "private network") {
		t.Errorf("private host: %s", dadmin.lastRaw)
	}
	resp, got := dadmin.do("PUT", mb, body, dadmin.withCSRF())
	expect(t, resp, 200)
	if got["configured"] != true || got["port"] != float64(993) || got["security"] != "tls" || got["folder"] != "INBOX" || got["create_requesters"] != false {
		t.Errorf("saved %v", got)
	}
	resp, _ = dadmin.do("GET", mb, nil, nil)
	expect(t, resp, 200)
	if strings.Contains(dadmin.lastRaw, "hunter2") || strings.Contains(dadmin.lastRaw, "password") {
		t.Errorf("password in the response: %s", dadmin.lastRaw)
	}
	// The server doesn't exist: a readable failure, not a 500.
	resp, res := dadmin.do("POST", mb+"/test", nil, dadmin.withCSRF())
	expect(t, resp, 200)
	if res["ok"] != false || res["error"] == "" {
		t.Errorf("test %v", res)
	}
	resp, list := dadmin.do("GET", mb+"/messages", nil, nil)
	expect(t, resp, 200)
	if items, ok := list["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("messages %v", list)
	}
	resp, _ = dadmin.do("DELETE", mb, nil, dadmin.withCSRF())
	expect(t, resp, 204)
	resp, _ = dadmin.do("POST", mb+"/test", nil, dadmin.withCSRF())
	expect(t, resp, 404)
}
