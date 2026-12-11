// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"net/url"
	"testing"
)

// Tags are staff-only: no path over HTTP shows them to a requester.
func TestTagsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	req := admin.member("req", "requester")
	tech := admin.member("tech", "technician")
	dadmin := admin.member("dana", "department_admin")

	_, body := req.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + body["items"].([]any)[0].(map[string]any)["id"].(string)

	// Department admins manage the set; technicians can't.
	resp, _ = tech.do("POST", dept+"/tags", map[string]string{"name": "VIP"}, tech.withCSRF())
	expect(t, resp, 403)
	resp, body = dadmin.do("POST", dept+"/tags", map[string]string{"name": "VIP", "colour": "purple"}, dadmin.withCSRF())
	expect(t, resp, 201)
	vip := body["id"].(string)
	resp, _ = dadmin.do("POST", dept+"/tags", map[string]string{"name": "vip"}, dadmin.withCSRF())
	expect(t, resp, 422)
	resp, body = dadmin.do("PATCH", dept+"/tags/"+vip, map[string]any{"colour": "pink"}, dadmin.withCSRF())
	expect(t, resp, 200)
	if body["colour"] != "pink" {
		t.Errorf("tag = %v", body)
	}

	resp, body = tech.do("GET", dept+"/tags", nil, nil)
	expect(t, resp, 200)
	if items := body["items"].([]any); len(items) != 1 {
		t.Errorf("tags = %v", body)
	}
	resp, _ = req.do("GET", dept+"/tags", nil, nil)
	expect(t, resp, 403)

	resp, _ = req.do("POST", dept+"/tickets", map[string]string{"title": "Laptop"}, req.withCSRF())
	expect(t, resp, 201)
	resp, _ = req.do("PATCH", dept+"/tickets/1", map[string]any{"tag_ids": []string{vip}}, req.withCSRF())
	expect(t, resp, 403)
	resp, body = tech.do("PATCH", dept+"/tickets/1", map[string]any{"tag_ids": []string{vip}}, tech.withCSRF())
	expect(t, resp, 200)
	if tags, _ := body["tags"].([]any); len(tags) != 1 || tags[0].(map[string]any)["name"] != "VIP" {
		t.Errorf("tech sees tags %v", body["tags"])
	}

	// Staff can tag a ticket as they raise it; requesters can't.
	resp, _ = req.do("POST", dept+"/tickets", map[string]any{"title": "Mine", "tag_ids": []string{vip}}, req.withCSRF())
	expect(t, resp, 403)
	resp, body = tech.do("POST", dept+"/tickets", map[string]any{"title": "Walk-up", "tag_ids": []string{vip}}, tech.withCSRF())
	expect(t, resp, 201)
	if tags, _ := body["tags"].([]any); len(tags) != 1 {
		t.Errorf("created with tags %v", body["tags"])
	}

	t.Run("requester sees no tags anywhere", func(t *testing.T) {
		_, body := req.do("GET", dept+"/tickets/1", nil, nil)
		if _, ok := body["tags"]; ok {
			t.Errorf("ticket has tags: %v", body["tags"])
		}
		_, body = req.do("GET", dept+"/tickets", nil, nil)
		for _, it := range body["items"].([]any) {
			if _, ok := it.(map[string]any)["tags"]; ok {
				t.Errorf("list item has tags: %v", it)
			}
		}
		resp, body := req.do("POST", dept+"/tickets/1/messages", map[string]string{"body_md": "hi"}, req.withCSRF())
		expect(t, resp, 201)
		if tk, ok := body["ticket"].(map[string]any); ok {
			if _, ok := tk["tags"]; ok {
				t.Errorf("reply response has tags")
			}
		}
		_, body = req.do("GET", dept+"/tickets/1/events", nil, nil)
		for _, e := range body["items"].([]any) {
			if e.(map[string]any)["type"] == "tags_changed" {
				t.Errorf("requester sees %v", e)
			}
		}
		resp, _ = req.do("GET", dept+"/tickets?q="+url.QueryEscape("tag:VIP"), nil, nil)
		if resp.StatusCode == http.StatusOK {
			t.Error("requester could filter by tag")
		}
	})

	resp, body = tech.do("GET", dept+"/tickets?q="+url.QueryEscape("tag:vip"), nil, nil)
	expect(t, resp, 200)
	if items := body["items"].([]any); len(items) != 2 { // IT-1, and the walk-up raised with the tag
		t.Errorf("tech tag filter = %v", body)
	}
}
