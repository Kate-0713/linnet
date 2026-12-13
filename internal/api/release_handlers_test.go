// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
)

func TestReleaseOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")

	resp, _ = tech.do("GET", "/api/v1/system/release", nil, nil)
	expect(t, resp, 403)
	resp, got := admin.do("GET", "/api/v1/system/release", nil, nil)
	expect(t, resp, 200)
	if got["current"] != "v1.0.0" || got["latest"] != "" || got["check_enabled"] != true || got["update_available"] != false {
		t.Errorf("before a check: %v", got)
	}
	resp, got = admin.do("POST", "/api/v1/system/release/check", nil, admin.withCSRF())
	expect(t, resp, 200)
	if got["latest"] != "v1.1.0" || got["update_available"] != true || got["checked_at"] == nil ||
		got["latest_url"] != "https://github.com/kate-0713/linnet/releases/tag/v1.1.0" {
		t.Errorf("after a check: %v", got)
	}
	if got["can_update"] != false || got["update_blocker"] != "Linnet runs in a container: pull the new image instead." || got["update_phase"] != "idle" {
		t.Errorf("update fields: %v", got)
	}
	resp, _ = tech.do("POST", "/api/v1/system/update", map[string]string{"version": "v1.1.0"}, tech.withCSRF())
	expect(t, resp, 403)
	resp, _ = admin.do("POST", "/api/v1/system/update", map[string]string{"version": "v1.1.0"}, admin.withCSRF())
	expect(t, resp, 409)
	if !strings.Contains(admin.lastRaw, "container") {
		t.Errorf("409 says why: %s", admin.lastRaw)
	}
	resp, got = admin.do("PUT", "/api/v1/settings/release-check", map[string]bool{"enabled": false}, admin.withCSRF())
	expect(t, resp, 200)
	if got["check_enabled"] != false {
		t.Errorf("turned off: %v", got)
	}
	resp, _ = tech.do("PUT", "/api/v1/settings/release-check", map[string]bool{"enabled": true}, tech.withCSRF())
	expect(t, resp, 403)
}
