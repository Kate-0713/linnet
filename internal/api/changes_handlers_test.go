// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// changeWorld is a department with a technician, another technician, a
// change approver, an auditor and a requester signed in.
type changeWorld struct {
	admin, tech, other, approver, auditor, req *harness
	base, changes                              string
}

func newChangeWorld(t *testing.T) changeWorld {
	t.Helper()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	w := changeWorld{
		admin:    admin,
		tech:     admin.member("tess", "technician"),
		other:    admin.member("theo", "technician"),
		approver: admin.member("cleo", "change_approver"),
		auditor:  admin.member("audrey", ""),
		req:      admin.member("rory", "requester"),
	}
	if _, err := admin.pool.ExecContext(t.Context(), `INSERT INTO user_global_roles (user_id, role_id)
		SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'audrey' AND r.key = 'auditor'`); err != nil {
		t.Fatal(err)
	}
	_, depts := w.tech.do("GET", "/api/v1/departments", nil, nil)
	w.base = "/api/v1/departments/" + depts["items"].([]any)[0].(map[string]any)["id"].(string)
	w.changes = w.base + "/changes"
	return w
}

func newChange(title string) map[string]any {
	return map[string]any{
		"title": title, "type": "normal", "risk": "low", "implementation_md": "**patch** <script>x()</script>",
		"rollback_md": "restore", "planned_start": "2027-01-09T09:00:00Z", "planned_end": "2027-01-09T11:00:00Z",
	}
}

func (w changeWorld) create(t *testing.T, title string) string {
	t.Helper()
	resp, x := w.tech.do("POST", w.changes, newChange(title), w.tech.withCSRF())
	expect(t, resp, 201)
	return fmt.Sprintf("%s/%v", w.changes, x["number"])
}

// userID is the id of a signed-in member.
func (w changeWorld) userID(t *testing.T, username string) string {
	t.Helper()
	var id string
	if err := w.admin.pool.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = ?`, username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func ifMatchHeader(h *harness, etag string) map[string]string {
	hdr := h.withCSRF()
	hdr["If-Match"] = etag
	return hdr
}

func TestChangesOverHTTP(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	resp, x := w.tech.do("POST", w.changes, newChange("Patch the DCs"), w.tech.withCSRF())
	expect(t, resp, 201)
	if x["key"] != "IT-C1" || x["status"] != "draft" || resp.Header.Get("ETag") != `"v1"` {
		t.Fatalf("created %v %v, ETag %s", x["key"], x["status"], resp.Header.Get("ETag"))
	}
	if h := x["implementation_html"].(string); !strings.Contains(h, "<strong>patch</strong>") || strings.Contains(h, "<script") {
		t.Errorf("implementation_html = %q", h)
	}
	change := w.changes + "/1"

	// A partial edit keeps what it doesn't name; If-Match stops a stale one.
	resp, x = w.tech.do("PATCH", change, map[string]any{"risk": "high"}, ifMatchHeader(w.tech, `"v1"`))
	expect(t, resp, 200)
	if x["risk"] != "high" || x["title"] != "Patch the DCs" || x["planned_start"] != "2027-01-09T09:00:00Z" || x["plan_version"] != 2.0 {
		t.Errorf("after patch: %v", x)
	}
	resp, _ = w.tech.do("PATCH", change, map[string]any{"title": "Lost update"}, ifMatchHeader(w.tech, `"v1"`))
	expect(t, resp, 412)

	// The window has two ends: move one, clear both, never leave one.
	resp, x = w.tech.do("PATCH", change, map[string]any{"planned_end": "2027-01-09T12:00:00Z"}, w.tech.withCSRF())
	expect(t, resp, 200)
	if x["planned_start"] != "2027-01-09T09:00:00Z" || x["planned_end"] != "2027-01-09T12:00:00Z" {
		t.Errorf("window = %v to %v", x["planned_start"], x["planned_end"])
	}
	resp, _ = w.tech.do("PATCH", change, map[string]any{"planned_start": nil}, w.tech.withCSRF())
	expect(t, resp, 422)
	resp, x = w.tech.do("PATCH", change, map[string]any{"planned_start": nil, "planned_end": nil}, w.tech.withCSRF())
	expect(t, resp, 200)
	if x["planned_start"] != nil || x["planned_end"] != nil {
		t.Errorf("window not cleared: %v", x)
	}

	move := func(h *harness, to string, want int) map[string]any {
		t.Helper()
		body := map[string]any{"status": to, "note": "n"}
		if to == "awaiting_approval" {
			body["approvers"] = []string{w.userID(t, "cleo")}
		}
		resp, out := h.do("POST", change+"/status", body, h.withCSRF())
		expect(t, resp, want)
		return out
	}
	move(w.tech, "awaiting_approval", 422) // no window
	resp, _ = w.tech.do("PATCH", change, map[string]any{"planned_start": "2027-01-09T09:00:00Z", "planned_end": "2027-01-09T11:00:00Z"}, w.tech.withCSRF())
	expect(t, resp, 200)
	move(w.tech, "scheduled", 409) // only approval does that
	move(w.tech, "in_progress", 409)
	// Submitting names who approves it, and not the raiser.
	for _, approvers := range [][]string{nil, {w.userID(t, "tess")}, {w.userID(t, "theo")}} {
		resp, _ = w.tech.do("POST", change+"/status", map[string]any{"status": "awaiting_approval", "approvers": approvers}, w.tech.withCSRF())
		expect(t, resp, 422)
	}
	if out := move(w.tech, "awaiting_approval", 200); out["files_removable"] != true {
		t.Errorf("files_removable = %v", out["files_removable"])
	}
	// Still editable while it waits; not once it's under way.
	resp, _ = w.tech.do("PATCH", change, map[string]any{"title": "Patch both DCs"}, w.tech.withCSRF())
	expect(t, resp, 200)
	set := func(status string) {
		t.Helper()
		if _, err := w.admin.pool.ExecContext(t.Context(), `UPDATE changes SET status = ? WHERE number = 1`, status); err != nil {
			t.Fatal(err)
		}
	}
	set("in_progress")
	resp, _ = w.tech.do("PATCH", change, map[string]any{"title": "Too late"}, w.tech.withCSRF())
	expect(t, resp, 409)
	uploadFile(t, w.tech, change+"/files", testFile{"late.png", testPNG}, 409)
	set("awaiting_approval")

	resp, page1 := w.auditor.do("GET", change+"/events?limit=2", nil, nil)
	expect(t, resp, 200)
	first := page1["items"].([]any)
	cursor, _ := page1["next_cursor"].(string)
	if len(first) != 2 || first[0].(map[string]any)["type"] != "created" || cursor == "" {
		t.Fatalf("events = %v", page1)
	}
	resp, page2 := w.auditor.do("GET", change+"/events?limit=100&cursor="+cursor, nil, nil)
	expect(t, resp, 200)
	rest := page2["items"].([]any)
	if len(rest) == 0 || rest[0].(map[string]any)["id"].(string) <= first[1].(map[string]any)["id"].(string) || page2["next_cursor"] != nil {
		t.Errorf("second page = %v", page2)
	}

	w.create(t, "Renew certificate")
	for query, want := range map[string]int{
		"": 2, "?q=certificate": 1, "?q=C1": 1, "?status=draft": 1, "?status=draft,awaiting_approval": 2,
		"?risk=high": 1, "?type=emergency": 0,
	} {
		resp, list := w.approver.do("GET", w.changes+query, nil, nil)
		expect(t, resp, 200)
		if got := len(list["items"].([]any)); got != want {
			t.Errorf("list %q = %d, want %d", query, got, want)
		}
	}
	for _, query := range []string{"?status=nope", "?type=nope", "?risk=nope"} {
		resp, _ = w.tech.do("GET", w.changes+query, nil, nil)
		expect(t, resp, 422)
	}
	resp, _ = w.tech.do("GET", w.changes+"?cursor=nope", nil, nil)
	expect(t, resp, 400)
	for _, path := range []string{"/99", "/0", "/abc"} {
		resp, _ = w.tech.do("GET", w.changes+path, nil, nil)
		expect(t, resp, 404)
	}
}

func TestChangeAccessOverHTTP(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	change := w.create(t, "Patch")
	file := change + "/files/" + uploadFile(t, w.tech, change+"/files", testFile{"plan.png", testPNG}, 201)

	for name, tc := range map[string]struct {
		h           *harness
		read, write int
	}{
		"another technician": {w.other, 200, 403},
		"approver":           {w.approver, 200, 403},
		"auditor":            {w.auditor, 200, 403},
		"requester":          {w.req, 403, 403},
	} {
		for _, path := range []string{w.changes, change, change + "/events", change + "/tickets"} {
			if resp, _ := tc.h.do("GET", path, nil, nil); resp.StatusCode != tc.read {
				t.Errorf("%s: GET %s = %d, want %d", name, path, resp.StatusCode, tc.read)
			}
		}
		if resp, _ := tc.h.get(file, nil); resp.StatusCode != tc.read {
			t.Errorf("%s: download = %d, want %d", name, resp.StatusCode, tc.read)
		}
		for _, r := range []struct {
			method, path string
			body         any
		}{
			{"PATCH", change, map[string]any{"title": "mine now"}},
			{"POST", change + "/status", map[string]any{"status": "awaiting_approval"}},
			{"POST", change + "/tickets", map[string]any{"number": 1}},
			{"DELETE", change + "/tickets/1", nil},
			{"DELETE", file, nil},
		} {
			if resp, _ := tc.h.do(r.method, r.path, r.body, tc.h.withCSRF()); resp.StatusCode != tc.write {
				t.Errorf("%s: %s %s = %d, want %d", name, r.method, r.path, resp.StatusCode, tc.write)
			}
		}
		before := tc.h.storedFiles()
		uploadFile(t, tc.h, change+"/files", testFile{"x.png", testPNG}, tc.write)
		if after := tc.h.storedFiles(); after != before {
			t.Errorf("%s: a refused upload left %d files", name, after-before)
		}
	}
	for _, h := range []*harness{w.approver, w.auditor, w.req} {
		resp, _ := h.do("POST", w.changes, newChange("no"), h.withCSRF())
		expect(t, resp, 403)
	}
	// A department the caller has no role in.
	resp, _ := w.tech.do("GET", "/api/v1/departments/0198c000-0000-7000-8000-000000000000/changes/1", nil, nil)
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
		t.Errorf("another department = %d", resp.StatusCode)
	}
	// No CSRF token, no change.
	resp, _ = w.tech.do("POST", w.changes, newChange("forged"), nil)
	expect(t, resp, 403)
	resp, _ = w.tech.do("DELETE", file, nil, nil)
	expect(t, resp, 403)
}

func TestChangeFilesAndTicketsOverHTTP(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	change, second := w.create(t, "Patch"), w.create(t, "Other")
	id := uploadFile(t, w.tech, change+"/files", testFile{"plan.png", testPNG}, 201)

	resp, body := w.tech.get(change+"/files/"+id, nil)
	expect(t, resp, 200)
	if string(body) != string(testPNG) || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("download headers = %v", resp.Header)
	}
	resp, _ = w.tech.get(second+"/files/"+id, nil)
	expect(t, resp, 404)

	stored := w.tech.storedFiles()
	uploadFile(t, w.tech, change+"/files", testFile{"run.exe", []byte("MZ")}, 422)
	uploadFile(t, w.tech, change+"/files", testFile{"fake.png", []byte("<html></html>")}, 422)
	if n := w.tech.storedFiles(); n != stored {
		t.Errorf("rejected uploads left %d files", n-stored)
	}
	resp, x := w.tech.do("GET", change, nil, nil)
	expect(t, resp, 200)
	if len(x["files"].([]any)) != 1 || x["plan_version"] != 2.0 {
		t.Errorf("files = %v, plan_version = %v", x["files"], x["plan_version"])
	}
	resp, _ = w.tech.do("DELETE", change+"/files/"+id, nil, w.tech.withCSRF())
	expect(t, resp, 204)
	if n := w.tech.storedFiles(); n != stored-1 {
		t.Errorf("removing a file left %d stored", n)
	}

	resp, ticket := w.req.do("POST", w.base+"/tickets", map[string]any{"title": "Printer"}, w.req.withCSRF())
	expect(t, resp, 201)
	number := ticket["number"]
	resp, _ = w.tech.do("POST", change+"/tickets", map[string]any{"number": number}, w.tech.withCSRF())
	expect(t, resp, 204)
	for h, want := range map[*harness]int{w.tech: 1, w.auditor: 0} {
		// The auditor's global role has no ticket permission to see it with.
		resp, list := h.do("GET", change+"/tickets", nil, nil)
		expect(t, resp, 200)
		if got := len(list["items"].([]any)); h == w.tech && got != want {
			t.Errorf("tickets = %d, want %d", got, want)
		}
	}
	resp, _ = w.tech.do("POST", change+"/tickets", map[string]any{"number": 999}, w.tech.withCSRF())
	expect(t, resp, 404)
	resp, _ = w.tech.do("DELETE", fmt.Sprintf("%s/tickets/%v", change, number), nil, w.tech.withCSRF())
	expect(t, resp, 204)
}

func TestChangesWithAPITokens(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	change := w.create(t, "Patch")
	file := change + "/files/" + uploadFile(t, w.tech, change+"/files", testFile{"plan.png", testPNG}, 201)
	made := 0
	token := func(h *harness, scope string) map[string]string {
		made++ // names are unique per user
		resp, out := h.do("POST", "/api/v1/tokens", map[string]any{"name": fmt.Sprintf("%s %d", scope, made), "scopes": []string{scope}}, h.withCSRF())
		expect(t, resp, 201)
		return bearer(out["token"].(string))
	}
	bot := w.admin.newClient()
	for name, tc := range map[string]struct {
		hdr  map[string]string
		want int
	}{
		"requester, changes":  {token(w.req, "changes:read"), 403},
		"technician, tickets": {token(w.tech, "tickets:write"), 403},
		"technician, kb":      {token(w.tech, "kb:write"), 403},
		"technician, changes": {token(w.tech, "changes:read"), 200},
	} {
		for _, path := range []string{w.changes, change, change + "/events", change + "/tickets", file} {
			if resp, _ := bot.get(path, tc.hdr); resp.StatusCode != tc.want {
				t.Errorf("%s: GET %s = %d, want %d", name, path, resp.StatusCode, tc.want)
			}
		}
	}
	read, write := token(w.tech, "changes:read"), token(w.tech, "changes:write")
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", w.changes, newChange("x")},
		{"PATCH", change, map[string]any{"title": "x"}},
		{"POST", change + "/status", map[string]any{"status": "awaiting_approval"}},
		{"POST", change + "/tickets", map[string]any{"number": 1}},
		{"DELETE", change + "/tickets/1", nil},
		{"DELETE", file, nil},
	} {
		if resp, _ := bot.do(r.method, r.path, r.body, read); resp.StatusCode != http.StatusForbidden {
			t.Errorf("read token: %s %s = %d, want 403", r.method, r.path, resp.StatusCode)
		}
	}
	resp, _ := bot.do("POST", w.changes, newChange("From a script"), write)
	expect(t, resp, 201)
	// A token never goes further than its user: not someone else's change.
	theirs := token(w.other, "changes:write")
	resp, _ = bot.do("PATCH", change, map[string]any{"title": "x"}, theirs)
	expect(t, resp, 403)
	resp, _ = bot.do("PATCH", change, map[string]any{"title": "Renamed by a script"}, write)
	expect(t, resp, 200)
}

func TestApprovalsOverHTTP(t *testing.T) {
	t.Parallel()
	w := newChangeWorld(t)
	change := w.create(t, "Patch")
	cleo, tess := w.userID(t, "cleo"), w.userID(t, "tess")

	resp, people := w.tech.do("GET", change+"/approvers", nil, nil)
	expect(t, resp, 200)
	listed := map[string]bool{}
	for _, p := range people["items"].([]any) {
		listed[p.(map[string]any)["id"].(string)] = true
	}
	// Only those who can approve are offered.
	if !listed[cleo] || listed[tess] || listed[w.userID(t, "theo")] {
		t.Errorf("candidates = %v", people)
	}
	for _, h := range []*harness{w.other, w.auditor, w.req} {
		resp, _ = h.do("GET", change+"/approvers", nil, nil)
		expect(t, resp, 403)
	}

	decide := func(h *harness, hdr map[string]string, body map[string]any, want int) map[string]any {
		t.Helper()
		resp, out := h.do("POST", change+"/decision", body, hdr)
		if resp.StatusCode != want {
			t.Errorf("decision %v = %d, want %d: %v", body, resp.StatusCode, want, out)
		}
		return out
	}
	approve := map[string]any{"decision": "approve", "plan_version": 1}
	decide(w.approver, w.approver.withCSRF(), approve, 403) // not listed yet
	resp, x := w.tech.do("POST", change+"/status", map[string]any{"status": "awaiting_approval", "approvers": []string{cleo}}, w.tech.withCSRF())
	expect(t, resp, 200)
	first := x["approvals"].([]any)[0].(map[string]any)
	if first["decision"] != "pending" || first["eligible"] != true || x["can_decide"] != false {
		t.Errorf("submitted: %v, can decide %v", first, x["can_decide"])
	}
	_, x = w.approver.do("GET", change, nil, nil)
	if x["can_decide"] != true || x["can_set_approvers"] != false {
		t.Errorf("approver: can_decide %v, can_set_approvers %v", x["can_decide"], x["can_set_approvers"])
	}
	_, x = w.tech.do("GET", change, nil, nil)
	if x["can_set_approvers"] != true {
		t.Errorf("raiser can_set_approvers = %v", x["can_set_approvers"])
	}
	all := strings.TrimSuffix(change, change[strings.LastIndex(change, "/"):])
	for filter, n := range map[string]int{"needed": 1, "mine": 1} {
		resp, list := w.approver.do("GET", all+"?approval="+filter, nil, nil)
		expect(t, resp, 200)
		if len(list["items"].([]any)) != n {
			t.Errorf("approval=%s: %v", filter, list["items"])
		}
	}
	resp, _ = w.approver.do("GET", all+"?approval=nope", nil, nil)
	expect(t, resp, 422)
	resp, _ = w.req.do("GET", all+"?approval=needed", nil, nil)
	expect(t, resp, 403)

	// No token approves anything, not even the approver's own.
	resp, made := w.approver.do("POST", "/api/v1/tokens", map[string]any{"name": "bot", "scopes": []string{"changes:write"}}, w.approver.withCSRF())
	expect(t, resp, 201)
	resp, _ = w.admin.newClient().do("POST", change+"/decision", approve, bearer(made["token"].(string)))
	expect(t, resp, 403)
	decide(w.approver, nil, approve, 403) // no CSRF token
	decide(w.tech, w.tech.withCSRF(), approve, 403)
	decide(w.approver, w.approver.withCSRF(), map[string]any{"decision": "maybe", "plan_version": 1}, 422)
	decide(w.approver, w.approver.withCSRF(), map[string]any{"decision": "reject", "plan_version": 1}, 422)
	decide(w.approver, w.approver.withCSRF(), map[string]any{"decision": "approve", "plan_version": 2}, 412)

	out := decide(w.approver, w.approver.withCSRF(), map[string]any{"decision": "reject", "comment": "no window", "plan_version": 1}, 200)
	if out["status"] != "draft" || out["approvals"].([]any)[0].(map[string]any)["comment"] != "no window" {
		t.Errorf("rejected: %v", out)
	}
	_, people = w.tech.do("GET", change+"/approvers", nil, nil)
	for _, p := range people["items"].([]any) {
		m := p.(map[string]any)
		if m["required"] != (m["id"] == cleo) {
			t.Errorf("required: %v", m)
		}
	}
	var admin string
	if err := w.admin.pool.QueryRowContext(t.Context(), `SELECT user_id FROM user_global_roles g
		JOIN roles r ON r.id = g.role_id WHERE r.key = 'system.admin'`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	resp, _ = w.tech.do("POST", change+"/status", map[string]any{"status": "awaiting_approval", "approvers": []string{admin}}, w.tech.withCSRF())
	expect(t, resp, 422) // cleo rejected it, so stays on
	resp, _ = w.tech.do("POST", change+"/status", map[string]any{"status": "awaiting_approval", "approvers": []string{cleo}}, w.tech.withCSRF())
	expect(t, resp, 200)

	// The list is the owner's to change, with If-Match.
	put := func(h *harness, hdr map[string]string, ids []string, want int) {
		t.Helper()
		resp, out := h.do("PUT", change+"/approvers", map[string]any{"approvers": ids}, hdr)
		if resp.StatusCode != want {
			t.Errorf("set approvers %v = %d, want %d: %v", ids, resp.StatusCode, want, out)
		}
	}
	put(w.other, w.other.withCSRF(), []string{cleo, admin}, 403)
	put(w.tech, nil, []string{cleo, admin}, 403)
	put(w.tech, ifMatchHeader(w.tech, `"v1"`), []string{cleo, admin}, 412)
	put(w.tech, w.tech.withCSRF(), []string{admin}, 422)
	put(w.tech, w.tech.withCSRF(), []string{cleo, admin}, 200)

	out = decide(w.approver, w.approver.withCSRF(), approve, 200)
	if out["status"] != "awaiting_approval" || out["approved"] != false {
		t.Errorf("one of two: %v %v", out["status"], out["approved"])
	}
	decide(w.approver, w.approver.withCSRF(), approve, 409)
	out = decide(w.admin, w.admin.withCSRF(), approve, 200)
	if out["status"] != "scheduled" || out["approved"] != true {
		t.Errorf("all: %v %v", out["status"], out["approved"])
	}
}
