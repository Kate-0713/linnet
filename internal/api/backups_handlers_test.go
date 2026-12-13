// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"
	"time"
)

func TestBackupsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")

	resp, _ = tech.do("GET", "/api/v1/settings/backups", nil, nil)
	expect(t, resp, 403)
	resp, got := admin.do("GET", "/api/v1/settings/backups", nil, nil)
	expect(t, resp, 200)
	if got["enabled"] != false || got["keep"] != float64(14) || got["time_of_day"] != "02:15" {
		t.Errorf("defaults %v", got)
	}
	dir := t.TempDir()
	body := map[string]any{"enabled": true, "frequency": "daily", "time_of_day": "03:30", "keep": 3,
		"dir_enabled": true, "dir": dir, "dir_encrypt": true}
	resp, got = admin.do("PUT", "/api/v1/settings/backups", body, admin.withCSRF())
	expect(t, resp, 200)
	if got["dir"] != dir || got["s3_has_secret"] != false {
		t.Errorf("saved %v", got)
	}
	body["dir"] = "relative"
	resp, _ = admin.do("PUT", "/api/v1/settings/backups", body, admin.withCSRF())
	expect(t, resp, 422)

	resp, res := admin.do("POST", "/api/v1/settings/backups/test", nil, admin.withCSRF())
	expect(t, resp, 200)
	if res["ok"] != true {
		t.Errorf("test %v", res)
	}
	resp, _ = tech.do("POST", "/api/v1/backups/run", nil, tech.withCSRF())
	expect(t, resp, 403)
	resp, _ = admin.do("POST", "/api/v1/backups/run", nil, admin.withCSRF())
	expect(t, resp, 202)
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, list := admin.do("GET", "/api/v1/backups/runs", nil, nil)
		items, _ := list["items"].([]any)
		if len(items) == 1 && items[0].(map[string]any)["finished_at"] != nil {
			run := items[0].(map[string]any)
			if run["ok"] != true || !strings.HasSuffix(run["detail"].(string), ".tar.gz.age") {
				t.Errorf("run %v", run)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no finished run: %v", list)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
