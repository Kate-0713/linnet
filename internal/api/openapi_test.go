// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kate-0713/linnet/internal/rbac"
)

var updateDoc = flag.Bool("update", false, "rewrite api/openapi.json")

func renderDoc(t *testing.T) []byte {
	t.Helper()
	d, err := Document("dev")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// The committed document matches the code: run `make openapi` (or this
// test with -update) after changing a route.
func TestOpenAPIDocumentIsCurrent(t *testing.T) {
	got := renderDoc(t)
	path := filepath.Join("..", "..", "api", "openapi.json")
	if *updateDoc {
		if err := os.WriteFile(path, got, 0o644); err != nil { //nolint:gosec // a committed document
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v: run `make openapi`", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("api/openapi.json is stale: run `make openapi` and commit it")
	}
	if !bytes.Equal(got, renderDoc(t)) {
		t.Fatal("the document isn't deterministic")
	}
}

type docJSON struct {
	Paths      map[string]map[string]map[string]any `json:"paths"`
	Components struct {
		Schemas map[string]any `json:"schemas"`
	} `json:"components"`
}

func loadDoc(t *testing.T) docJSON {
	t.Helper()
	var d docJSON
	if err := json.Unmarshal(renderDoc(t), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Routes anyone can call without signing in. A new one is a security
// decision: add it here on purpose.
var publicRoutes = []string{
	"GET /api/v1/auth/oidc/callback",
	"GET /api/v1/auth/oidc/providers",
	"GET /api/v1/auth/oidc/{id}/start",
	"GET /api/v1/auth/session",
	"GET /api/v1/openapi.json",
	"GET /api/v1/setup",
	"POST /api/v1/alerts/{token}",
	"POST /api/v1/auth/links/inspect",
	"POST /api/v1/auth/links/redeem",
	"POST /api/v1/auth/login",
	"POST /api/v1/auth/login/mfa",
	"POST /api/v1/setup",
}

func TestOpenAPIRoutes(t *testing.T) {
	rt, _ := routesFor(Deps{})
	var open []string
	seen := map[string]bool{}
	for _, r := range rt.routes {
		key := r.method + " " + r.path
		if seen[key] {
			t.Errorf("%s registered twice", key)
		}
		seen[key] = true
		if r.access.kind == public {
			open = append(open, key)
		}
		if strings.Contains(r.path, "{dept}") && r.access.kind != deptPerm && r.access.kind != deptAny && r.access.kind != deptRead && r.access.kind != global {
			t.Errorf("%s names a department but doesn't check access to it", key)
		}
	}
	slices.Sort(open)
	if !slices.Equal(open, publicRoutes) {
		t.Errorf("public routes changed:\n got %q\nwant %q", open, publicRoutes)
	}

	d := loadDoc(t)
	n := 0
	for _, ms := range d.Paths {
		n += len(ms)
	}
	if n != len(rt.routes) {
		t.Errorf("%d operations for %d routes", n, len(rt.routes))
	}
	// Every $ref resolves.
	refs := regexp.MustCompile(`"#/components/schemas/(\w+)"`).FindAllStringSubmatch(string(renderDoc(t)), -1)
	for _, m := range refs {
		if _, ok := d.Components.Schemas[m[1]]; !ok {
			t.Errorf("$ref to missing schema %s", m[1])
		}
	}
	// Bearer roles are real token scopes.
	scopes := map[string]bool{}
	for _, s := range rbac.TokenScopes() {
		scopes[string(s)] = true
	}
	for path, ms := range d.Paths {
		for m, op := range ms {
			sec, _ := op["security"].([]any)
			for _, alt := range sec {
				for scheme, roles := range alt.(map[string]any) {
					for _, r := range roles.([]any) {
						if scheme != "bearer" || !scopes[r.(string)] {
							t.Errorf("%s %s: %s role %v", m, path, scheme, r)
						}
					}
				}
			}
			if op["summary"] == "" || op["operationId"] == "" {
				t.Errorf("%s %s: no summary or ID", m, path)
			}
		}
	}
}

// The scopes enum in the token schemas lists every scope.
func TestOpenAPIScopeEnum(t *testing.T) {
	d := loadDoc(t)
	tok := d.Components.Schemas["CreateTokenRequest"].(map[string]any)
	items := tok["properties"].(map[string]any)["scopes"].(map[string]any)["items"].(map[string]any)
	var got []string
	for _, v := range items["enum"].([]any) {
		got = append(got, v.(string))
	}
	var want []string
	for _, s := range rbac.TokenScopes() {
		want = append(want, string(s))
	}
	if !slices.Equal(got, want) {
		t.Errorf("scope enum %v, want %v", got, want)
	}
}

// Nothing is registered on the mux except through the router, so nothing
// escapes the document (or its access check).
func TestRoutesGoThroughTheRouter(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	direct := regexp.MustCompile(`\bmux\.Handle(Func)?\("([^"]+)"`).FindAllStringSubmatch(string(src), -1)
	var got []string
	for _, m := range direct {
		got = append(got, m[2])
	}
	want := []string{"GET /healthz", "GET /readyz", "/api/", "/metrics"}
	if !slices.Equal(got, want) {
		t.Errorf("routes registered outside the router: %q", got)
	}
}

func TestOpenAPIServed(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false, nil)
	resp, body := h.do("GET", "/api/v1/openapi.json", nil, nil)
	expect(t, resp, 200)
	if body["openapi"] != "3.1.0" || resp.Header.Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("served %v %v", body["openapi"], resp.Header)
	}
}
