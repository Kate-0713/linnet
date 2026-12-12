// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"net/url"
	"testing"
)

// walk follows next_cursor from path and returns every item.
func walk(t *testing.T, h *harness, path string) []map[string]any {
	t.Helper()
	var all []map[string]any
	sep := "?"
	if u, _ := url.Parse(path); u.RawQuery != "" {
		sep = "&"
	}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 50 {
			t.Fatal("too many pages")
		}
		p := path
		if cursor != "" {
			p += sep + "cursor=" + url.QueryEscape(cursor)
		}
		resp, body := h.do("GET", p, nil, nil)
		expect(t, resp, 200)
		for _, it := range body["items"].([]any) {
			all = append(all, it.(map[string]any))
		}
		cursor, _ = body["next_cursor"].(string)
		if cursor == "" {
			return all
		}
	}
}

func TestPagination(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tess", "technician")
	req := admin.member("rory", "requester")
	for i := range 4 {
		admin.member(fmt.Sprintf("user%d", i), "requester")
	}
	_, depts := tech.do("GET", "/api/v1/departments", nil, nil)
	dept := "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	resp, tk := req.do("POST", dept+"/tickets", map[string]any{"title": "Long thread"}, req.withCSRF())
	expect(t, resp, 201)
	msgs := fmt.Sprintf("%s/tickets/%v/messages", dept, tk["number"])
	// 7 public replies and 5 internal notes, interleaved.
	for i := range 12 {
		vis := "public"
		if i%2 == 1 && i < 10 {
			vis = "internal"
		}
		resp, _ := tech.do("POST", msgs, map[string]any{"body_md": fmt.Sprintf("m%02d", i), "visibility": vis}, tech.withCSRF())
		expect(t, resp, 201)
	}

	// Pages add up to the whole list, in order, with no repeats; a
	// requester's pages skip internal notes without coming up short.
	for _, c := range []struct {
		who  *harness
		want int
	}{{tech, 12}, {req, 7}} {
		all := walk(t, c.who, msgs+"?limit=3")
		if len(all) != c.want {
			t.Errorf("%d messages, want %d", len(all), c.want)
		}
		for i := 1; i < len(all); i++ {
			if all[i]["id"].(string) <= all[i-1]["id"].(string) {
				t.Errorf("out of order at %d", i)
			}
			if c.who == req && all[i]["visibility"] != "public" {
				t.Error("requester got an internal note")
			}
		}
		resp, body := c.who.do("GET", msgs+"?limit=3", nil, nil)
		expect(t, resp, 200)
		if len(body["items"].([]any)) != 3 || body["next_cursor"] == nil {
			t.Errorf("first page %v", body)
		}
	}
	if n := len(walk(t, tech, fmt.Sprintf("%s/tickets/%v/events?limit=2", dept, tk["number"]))); n < 3 {
		t.Errorf("%d events", n)
	}

	// Members by user name.
	members := walk(t, admin, dept+"/members?limit=2")
	if len(members) != 6 { // tess, rory, user0-3 (kate is an admin, not a member)
		t.Errorf("%d members", len(members))
	}
	for i := 1; i < len(members); i++ {
		if members[i]["username"].(string) <= members[i-1]["username"].(string) {
			t.Errorf("members out of order: %v then %v", members[i-1]["username"], members[i]["username"])
		}
	}
	if n := len(walk(t, admin, "/api/v1/users?limit=2")); n != 7 {
		t.Errorf("%d users", n)
	}

	// Cursors are opaque and belong to one list.
	_, first := admin.do("GET", dept+"/members?limit=2", nil, nil)
	mc := first["next_cursor"].(string)
	for _, path := range []string{
		msgs + "?cursor=" + url.QueryEscape(mc), "/api/v1/users?cursor=" + url.QueryEscape(mc),
		dept + "/tickets?cursor=" + url.QueryEscape(mc), dept + "/members?cursor=nope",
		dept + "/members?limit=0", dept + "/members?limit=201", msgs + "?limit=x",
	} {
		resp, _ := admin.do("GET", path, nil, nil)
		expect(t, resp, 400)
	}

	// ?filter= takes the saved-view syntax, like ?q=.
	_, list := tech.do("GET", dept+"/tickets?filter="+url.QueryEscape("status:open"), nil, nil)
	if n := len(list["items"].([]any)); n != 1 {
		t.Errorf("filter status:open: %d tickets", n)
	}
	_, list = tech.do("GET", dept+"/tickets?filter="+url.QueryEscape("status:closed"), nil, nil)
	if n := len(list["items"].([]any)); n != 0 {
		t.Errorf("filter status:closed: %d tickets", n)
	}
}
