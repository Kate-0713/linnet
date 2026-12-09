// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"slices"
	"strings"
	"testing"
)

func TestUISupport(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)

	t.Run("unknown API paths are JSON 404s", func(t *testing.T) {
		resp, _ := admin.do("GET", "/api/v1/nope", nil, nil)
		expect(t, resp, 404)
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Errorf("Content-Type = %q", ct)
		}
	})

	t.Run("session lists global permissions", func(t *testing.T) {
		_, body := admin.do("GET", "/api/v1/auth/session", nil, nil)
		perms, _ := body["global_permissions"].([]any)
		if !slices.Contains(perms, any("system.admin")) {
			t.Errorf("admin global_permissions = %v", perms)
		}
		req := admin.member("req", "requester")
		_, body = req.do("GET", "/api/v1/auth/session", nil, nil)
		if perms, ok := body["global_permissions"].([]any); !ok || len(perms) != 0 {
			t.Errorf("requester global_permissions = %v", body["global_permissions"])
		}
	})
}
