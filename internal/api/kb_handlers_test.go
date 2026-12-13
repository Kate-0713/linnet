// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

// kbWorld is a department with an admin, a technician, a requester and an
// auditor signed in.
type kbWorld struct {
	admin, tech, req, auditor *harness
	articles                  string
}

func newKBWorld(t *testing.T) kbWorld {
	t.Helper()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	w := kbWorld{
		admin:   admin,
		tech:    admin.member("tess", "technician"),
		req:     admin.member("rory", "requester"),
		auditor: admin.member("audrey", ""),
	}
	// The auditor's role is instance-wide.
	if _, err := admin.pool.ExecContext(t.Context(), `INSERT INTO user_global_roles (user_id, role_id)
		SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'audrey' AND r.key = 'auditor'`); err != nil {
		t.Fatal(err)
	}
	_, depts := w.tech.do("GET", "/api/v1/departments", nil, nil)
	w.articles = "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string) + "/kb/articles"
	return w
}

func (w kbWorld) create(t *testing.T, title, body, visibility string) string {
	t.Helper()
	resp, a := w.tech.do("POST", w.articles, map[string]any{"title": title, "body_md": body, "visibility": visibility}, w.tech.withCSRF())
	expect(t, resp, 201)
	return w.articles + "/" + a["id"].(string)
}

func (w kbWorld) post(t *testing.T, h *harness, path string, body any, want int) map[string]any {
	t.Helper()
	resp, out := h.do("POST", path, body, h.withCSRF())
	expect(t, resp, want)
	return out
}

// events returns "type visibility title" for each kb event, oldest first.
func (w kbWorld) events(t *testing.T) []string {
	t.Helper()
	rows, err := w.admin.pool.QueryContext(t.Context(), `SELECT type, visibility, payload FROM outbox_events WHERE type LIKE 'kb.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var typ, vis, payload string
		if err := rows.Scan(&typ, &vis, &payload); err != nil {
			t.Fatal(err)
		}
		var p struct {
			Data struct {
				Article struct {
					Title string `json:"title"`
				} `json:"article"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(payload, "BODYTEXT") {
			t.Errorf("%s carries the body: %s", typ, payload)
		}
		out = append(out, typ+" "+vis+" "+p.Data.Article.Title)
	}
	return out
}

func TestKBOverHTTP(t *testing.T) {
	t.Parallel()
	w := newKBWorld(t)

	article := w.create(t, "VPN setup", "**BODYTEXT** <script>alert(1)</script>", "requesters")

	// Requesters and auditors can't write, and see no draft.
	for _, h := range []*harness{w.req, w.auditor} {
		w.post(t, h, w.articles, map[string]any{"title": "x"}, 403)
		resp, _ := h.do("GET", article, nil, nil)
		expect(t, resp, 404)
		_, list := h.do("GET", w.articles, nil, nil)
		if len(list["items"].([]any)) != 0 {
			t.Errorf("a draft is listed: %s", h.lastRaw)
		}
	}

	resp, _ := w.tech.upload(article+"/files", nil, nil, w.tech.withCSRF())
	expect(t, resp, 400) // no part at all
	file := uploadFile(t, w.tech, article+"/files", testFile{"guide.png", testPNG}, 201)
	draft := uploadFile(t, w.tech, article+"/files", testFile{"later.png", testPNG}, 201)
	uploadFile(t, w.tech, article+"/files", testFile{"page.html", []byte("<html>")}, 422)
	uploadFile(t, w.req, article+"/files", testFile{"a.png", testPNG}, 403)

	w.post(t, w.tech, article+"/revisions", map[string]any{"base_revision": 1, "title": "VPN setup", "body_md": "**BODYTEXT** <script>alert(1)</script>", "file_ids": []string{file}}, 201)
	w.post(t, w.tech, article+"/revisions", map[string]any{"base_revision": 1, "title": "stale"}, 409)
	w.post(t, w.tech, article+"/publish", map[string]any{"revision": 1}, 409)
	w.post(t, w.req, article+"/publish", map[string]any{"revision": 2}, 403)
	out := w.post(t, w.tech, article+"/publish", map[string]any{"revision": 2}, 200)
	if out["slug"] != "vpn-setup" {
		t.Errorf("published %v", out["slug"])
	}
	// Publishing what's already published does nothing.
	w.post(t, w.tech, article+"/publish", map[string]any{"revision": 2}, 200)

	w.post(t, w.tech, article+"/revisions", map[string]any{"base_revision": 2, "title": "SECRETDRAFT", "body_md": "SECRETDRAFT", "file_ids": []string{file, draft}}, 201)

	resp, got := w.req.do("GET", article, nil, nil)
	expect(t, resp, 200)
	published := got["published"].(map[string]any)
	if strings.Contains(w.req.lastRaw, "SECRETDRAFT") || got["latest"] != nil || published["title"] != "VPN setup" {
		t.Errorf("requester sees %s", w.req.lastRaw)
	}
	if html := published["body_html"].(string); strings.Contains(html, "<script") || !strings.Contains(html, "<strong>") {
		t.Errorf("body_html %q", html)
	}
	for _, path := range []string{w.articles, w.articles + "?q=SECRETDRAFT"} {
		resp, _ = w.req.do("GET", path, nil, nil)
		expect(t, resp, 200)
		if strings.Contains(w.req.lastRaw, "SECRETDRAFT") {
			t.Errorf("%s: %s", path, w.req.lastRaw)
		}
	}
	for _, path := range []string{article + "/revisions", article + "/revisions/3"} {
		resp, _ = w.req.do("GET", path, nil, nil)
		expect(t, resp, 403)
		resp, _ = w.tech.do("GET", path, nil, nil)
		expect(t, resp, 200)
	}

	dl, data := w.req.get(article+"/files/"+file, nil)
	expect(t, dl, 200)
	if string(data) != string(testPNG) || !strings.HasPrefix(dl.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(dl.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("download headers %v", dl.Header)
	}
	dl, _ = w.req.get(article+"/files/"+draft, nil)
	expect(t, dl, 404)

	// Restoring and going back to internal.
	w.post(t, w.tech, article+"/revisions/2/restore", nil, 201)
	w.post(t, w.tech, article+"/publish", map[string]any{"revision": 4}, 200)
	resp, _ = w.tech.do("PATCH", article, map[string]any{"visibility": "internal", "category_id": nil}, w.tech.withCSRF())
	expect(t, resp, 200)
	resp, _ = w.req.do("GET", article, nil, nil)
	expect(t, resp, 404)
	resp, _ = w.auditor.do("GET", article, nil, nil)
	expect(t, resp, 200)

	w.post(t, w.tech, article+"/archive", nil, 204)
	resp, _ = w.auditor.do("GET", article, nil, nil)
	expect(t, resp, 404)
	w.post(t, w.tech, article+"/publish", map[string]any{"revision": 4}, 409)
	w.post(t, w.tech, article+"/restore", nil, 204)
	w.post(t, w.tech, article+"/unpublish", nil, 204)
	resp, _ = w.auditor.do("GET", article, nil, nil)
	expect(t, resp, 404)

	want := []string{
		"kb.published public VPN setup",
		"kb.updated public VPN setup",
		"kb.updated internal VPN setup", // narrowed: public targets hear nothing
	}
	if got := w.events(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("events %q, want %q", got, want)
	}

	// A long article fits.
	long := strings.Repeat("é", 100_000)
	resp, _ = w.tech.do("POST", w.articles, map[string]any{"title": "Long", "body_md": long}, w.tech.withCSRF())
	expect(t, resp, 201)
	resp, _ = w.tech.do("POST", w.articles, map[string]any{"title": "Longer", "body_md": long + "é"}, w.tech.withCSRF())
	expect(t, resp, 422)
}

func TestKBInternalArticlesMakeInternalEvents(t *testing.T) {
	t.Parallel()
	w := newKBWorld(t)
	article := w.create(t, "Break glass", "BODYTEXT", "internal")
	w.post(t, w.tech, article+"/publish", map[string]any{"revision": 1}, 200)
	if got := w.events(t); len(got) != 1 || got[0] != "kb.published internal Break glass" {
		t.Errorf("events %q", got)
	}
}

// A requester's token can't read the KB, whatever its scopes: the KB
// needs a kb scope, and a requester holds no kb permission.
func TestKBWithAPITokens(t *testing.T) {
	t.Parallel()
	w := newKBWorld(t)
	article := w.create(t, "VPN setup", "x", "requesters")
	file := uploadFile(t, w.tech, article+"/files", testFile{"guide.png", testPNG}, 201)
	w.post(t, w.tech, article+"/revisions", map[string]any{"base_revision": 1, "title": "VPN setup", "file_ids": []string{file}}, 201)
	w.post(t, w.tech, article+"/publish", map[string]any{"revision": 2}, 200)

	made := 0
	token := func(h *harness, scope string) map[string]string {
		made++ // names are unique per user
		resp, out := h.do("POST", "/api/v1/tokens", map[string]any{"name": fmt.Sprintf("%s %d", scope, made), "scopes": []string{scope}}, h.withCSRF())
		expect(t, resp, 201)
		return bearer(out["token"].(string))
	}
	bot := w.admin.newClient()
	paths := []string{w.articles, article, article + "/files/" + file}
	for name, tc := range map[string]struct {
		hdr  map[string]string
		want int
	}{
		"requester, tickets":  {token(w.req, "tickets:read"), 403},
		"requester, kb":       {token(w.req, "kb:read"), 403},
		"technician, tickets": {token(w.tech, "tickets:read"), 403},
		"technician, kb":      {token(w.tech, "kb:read"), 200},
	} {
		for _, path := range paths {
			if resp, _ := bot.get(path, tc.hdr); resp.StatusCode != tc.want {
				t.Errorf("%s: GET %s = %d, want %d", name, path, resp.StatusCode, tc.want)
			}
		}
	}
	read, write := token(w.tech, "kb:read"), token(w.tech, "kb:write")
	resp, _ := bot.do("GET", article+"/revisions", nil, read)
	expect(t, resp, 403)
	resp, _ = bot.do("POST", w.articles, map[string]any{"title": "x"}, read)
	expect(t, resp, http.StatusForbidden)
	resp, _ = bot.do("POST", w.articles, map[string]any{"title": "From a script"}, write)
	expect(t, resp, 201)
}

// uploadFile posts one file part and returns the new file's ID.
func uploadFile(t *testing.T, h *harness, path string, f testFile, want int) string {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", f.name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(f.data)
	_ = mw.Close()
	hdr := h.withCSRF()
	hdr["Content-Type"] = mw.FormDataContentType()
	resp, body := h.do("POST", path, buf.String(), hdr)
	expect(t, resp, want)
	id, _ := body["id"].(string)
	return id
}
