// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const page = `<!doctype html><html><head><script type="module" src="/_app/x.js"></script></head>
<body><script>console.log("boot")</script></body></html>`

func handler(t *testing.T) *Handler {
	t.Helper()
	h, err := NewFromFS(fstest.MapFS{
		"200.html":                    {Data: []byte(page)},
		"_app/immutable/entry/app.js": {Data: []byte("export {}")},
		"favicon.svg":                 {Data: []byte("<svg/>")},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func get(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, path, nil))
	return rec
}

func TestServesApp(t *testing.T) {
	h := handler(t)
	tests := []struct {
		path, wantType, wantCache string
		status                    int
	}{
		{"/", "text/html", "no-cache", 200},
		{"/login", "text/html", "no-cache", 200},
		{"/it/tickets/IT-1042", "text/html", "no-cache", 200},
		{"/_app/immutable/entry/app.js", "text/javascript", "immutable", 200},
		{"/favicon.svg", "image/svg+xml", "no-cache", 200},
		{"/_app/immutable/entry/gone.js", "", "", 404},
		{"/missing.png", "", "", 404},
		{"/../../etc/passwd", "text/html", "no-cache", 200}, // cleaned to /etc/passwd: an app route
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := get(h, "GET", tt.path)
			if rec.Code != tt.status {
				t.Fatalf("status = %d", rec.Code)
			}
			if tt.status != 200 {
				return
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tt.wantType) {
				t.Errorf("Content-Type = %q", ct)
			}
			if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, tt.wantCache) {
				t.Errorf("Cache-Control = %q", cc)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
				t.Errorf("security headers missing: %v", rec.Header())
			}
		})
	}
	if rec := get(h, "POST", "/login"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", rec.Code)
	}
}

func TestPolicy(t *testing.T) {
	csp := get(handler(t), "GET", "/").Header().Get("Content-Security-Policy")
	sum := sha256.Sum256([]byte(`console.log("boot")`))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	for _, part := range []string{"script-src 'self' " + want + ";", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'self'"} {
		if !strings.Contains(csp, part) {
			t.Errorf("CSP %q lacks %q", csp, part)
		}
	}
	if strings.Count(csp, "sha256-") != 1 {
		t.Errorf("external scripts must not be hashed: %s", csp)
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("CSP allows unsafe script: %s", csp)
	}
}

func TestUnbuilt(t *testing.T) {
	h, _ := NewFromFS(fstest.MapFS{})
	if h.Built() {
		t.Error("empty build reports built")
	}
	if rec := get(h, "GET", "/"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d", rec.Code)
	}
}
