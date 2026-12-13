// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"testing"
	"time"

	"github.com/kate-0713/linnet/internal/testutil/fakes3"
)

func TestAttachmentStorageOverHTTP(t *testing.T) {
	t.Parallel()
	bucket := fakes3.New(t, "files")
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")

	resp, _ = tech.do("GET", "/api/v1/settings/storage", nil, nil)
	expect(t, resp, 403)
	resp, got := admin.do("GET", "/api/v1/settings/storage", nil, nil)
	expect(t, resp, 200)
	if got["backend"] != "fs" || got["move"].(map[string]any)["state"] != "idle" {
		t.Errorf("defaults %v", got)
	}
	// Nothing to move to yet.
	resp, _ = admin.do("POST", "/api/v1/settings/storage/move", map[string]any{"to": "s3"}, admin.withCSRF())
	expect(t, resp, 422)

	body := map[string]any{"s3_endpoint": bucket.URL, "s3_bucket": "files", "s3_prefix": "linnet/", "s3_access_key": fakes3.AccessKey}
	resp, _ = admin.do("PUT", "/api/v1/settings/storage", body, admin.withCSRF())
	expect(t, resp, 422) // no secret yet
	body["s3_secret_key"] = "s3cret"
	resp, _ = tech.do("PUT", "/api/v1/settings/storage", body, tech.withCSRF())
	expect(t, resp, 403)
	resp, got = admin.do("PUT", "/api/v1/settings/storage", body, admin.withCSRF())
	expect(t, resp, 200)
	if got["s3_has_secret"] != true || got["s3_secret_key"] != nil {
		t.Errorf("saved %v", got)
	}

	bucket.Fail("AccessDenied")
	resp, res := admin.do("POST", "/api/v1/settings/storage/test", nil, admin.withCSRF())
	expect(t, resp, 200)
	if res["ok"] != false || res["error"] == "" {
		t.Errorf("failing test %v", res)
	}
	bucket.Fail("")
	resp, res = admin.do("POST", "/api/v1/settings/storage/test", nil, admin.withCSRF())
	expect(t, resp, 200)
	if res["ok"] != true {
		t.Errorf("test %v", res)
	}

	resp, _ = tech.do("POST", "/api/v1/settings/storage/move", map[string]any{"to": "s3"}, tech.withCSRF())
	expect(t, resp, 403)
	resp, _ = admin.do("POST", "/api/v1/settings/storage/move", map[string]any{"to": "s3"}, admin.withCSRF())
	expect(t, resp, 202)
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, got = admin.do("GET", "/api/v1/settings/storage", nil, nil)
		if got["backend"] == "s3" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not moved: %v", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m := got["move"].(map[string]any); m["state"] != "done" || m["finished_at"] == nil {
		t.Errorf("move %v", m)
	}
	// Another bucket while files are in this one: refused.
	body["s3_bucket"] = "other"
	resp, _ = admin.do("PUT", "/api/v1/settings/storage", body, admin.withCSRF())
	expect(t, resp, 422)
	resp, _ = admin.do("POST", "/api/v1/settings/storage/move", map[string]any{"to": "s3"}, admin.withCSRF())
	expect(t, resp, 422)
	resp, _ = admin.do("POST", "/api/v1/settings/storage/move/stop", nil, admin.withCSRF())
	expect(t, resp, 200)
}
