// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
)

func TestEmailSettingsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	dadmin := admin.member("dana", "department_admin")
	tech := admin.member("tech", "technician")
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)

	// The SMTP server is a system admin's.
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/settings/email"}, {"PATCH", "/api/v1/settings/email"}, {"POST", "/api/v1/settings/email/test"},
	} {
		resp, _ := dadmin.do(c.method, c.path, map[string]any{}, dadmin.withCSRF())
		expect(t, resp, 403)
	}
	resp, got := admin.do("PATCH", "/api/v1/settings/email", map[string]any{
		"host": "smtp.example.org", "port": 587, "security": "starttls", "username": "bot",
		"password": "hunter2", "from_address": "help@example.org",
	}, admin.withCSRF())
	expect(t, resp, 200)
	if got["has_password"] != true || got["configured"] != true || strings.Contains(admin.lastRaw, "hunter2") {
		t.Errorf("settings %s", admin.lastRaw)
	}
	_, _ = admin.do("GET", "/api/v1/settings/email", nil, nil)
	if strings.Contains(admin.lastRaw, "hunter2") {
		t.Error("password returned")
	}
	resp, _ = admin.do("PATCH", "/api/v1/settings/email", map[string]any{"security": "ssl"}, admin.withCSRF())
	expect(t, resp, 422)

	// The department's switch and From are its admins'.
	resp, _ = tech.do("GET", dept+"/email", nil, nil)
	expect(t, resp, 403)
	resp, d := dadmin.do("PATCH", dept+"/email", map[string]any{"enabled": true, "from_address": "it@acme.example"}, dadmin.withCSRF())
	expect(t, resp, 200)
	if d["enabled"] != true || d["from_address"] != "it@acme.example" || d["default_from_address"] != "help@example.org" {
		t.Errorf("dept email %v", d)
	}
	// A department admin's test goes only to their own address; dana has none.
	resp, _ = dadmin.do("POST", dept+"/email/test", map[string]any{"to": "someone@example.com"}, dadmin.withCSRF())
	expect(t, resp, 422)
	if !strings.Contains(dadmin.lastRaw, "no email address") {
		t.Errorf("test to self: %s", dadmin.lastRaw)
	}
}
