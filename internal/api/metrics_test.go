// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// A sample line: name{labels} value.
var sampleLine = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*(\{([a-zA-Z_][a-zA-Z0-9_]*="([^"\\\n]|\\["\\n])*",?)*\})? [-+0-9.eEInf]+$`)

func scrape(t *testing.T, h *harness, tok string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, h.srv.URL+"/metrics", nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMetricsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	tech := admin.member("tech", "technician")

	// Off until a token exists: as if there were no endpoint.
	if code, _ := scrape(t, admin, ""); code != 404 {
		t.Errorf("off: %d", code)
	}
	resp, _ = tech.do("POST", "/api/v1/settings/metrics/token", nil, tech.withCSRF())
	expect(t, resp, 403)
	resp, body := admin.do("POST", "/api/v1/settings/metrics/token", nil, admin.withCSRF())
	expect(t, resp, 200)
	tok, _ := body["token"].(string)
	if !strings.HasPrefix(tok, "lnm_") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token %v", body)
	}
	_, on := admin.do("GET", "/api/v1/settings/metrics", nil, nil)
	if on["enabled"] != true {
		t.Errorf("settings %v", on)
	}

	for _, bad := range []string{"", "lnm_wrong", "lnt_" + tok[4:]} {
		if code, _ := scrape(t, admin, bad); code != 401 {
			t.Errorf("token %q: %d", bad, code)
		}
	}
	// A session cookie isn't enough either.
	resp, _ = admin.do("GET", "/metrics", nil, nil)
	expect(t, resp, 401)

	tech.do("GET", "/api/v1/departments", nil, nil)
	code, out := scrape(t, admin, tok)
	if code != 200 {
		t.Fatalf("scrape: %d %s", code, out)
	}
	for _, want := range []string{
		`linnet_build_info{version="test",goversion="go`,
		`linnet_http_requests_total{method="GET",route="/api/v1/departments",code="200"} `,
		`linnet_http_requests_total{method="POST",route="/api/v1/setup",code="201"} 1`,
		`linnet_http_request_duration_seconds_bucket{route="/api/v1/departments",le="+Inf"} `,
		`linnet_tickets_unassigned{department="`,
		`linnet_users_active 2`,
		"# TYPE linnet_database_size_bytes gauge",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.HasPrefix(l, "# ") && !sampleLine.MatchString(l) {
			t.Errorf("bad line %q", l)
		}
	}

	// Rotating replaces the token; turning off is a 404 again.
	_, body = admin.do("POST", "/api/v1/settings/metrics/token", nil, admin.withCSRF())
	if code, _ := scrape(t, admin, tok); code != 401 {
		t.Errorf("old token: %d", code)
	}
	if code, _ := scrape(t, admin, body["token"].(string)); code != 200 {
		t.Errorf("new token: %d", code)
	}
	resp, _ = admin.do("DELETE", "/api/v1/settings/metrics/token", nil, admin.withCSRF())
	expect(t, resp, 204)
	if code, _ := scrape(t, admin, body["token"].(string)); code != 404 {
		t.Errorf("after disabling: %d", code)
	}
}
