// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sso

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/validate"
)

func TestOIDCConfigValidation(t *testing.T) {
	ok := OIDCConfig{Issuer: "https://login.example.org/tenant/v2.0/", ClientID: "abc"}
	ok.applyPreset("entra")
	tests := []struct {
		name      string
		mod       func(*OIDCConfig)
		hasSecret bool
		field     string
	}{
		{"valid", func(*OIDCConfig) {}, true, ""},
		{"no secret", func(*OIDCConfig) {}, false, "client_secret"},
		{"plain http", func(c *OIDCConfig) { c.Issuer = "http://login.example.org" }, true, "config.issuer"},
		{"http to localhost", func(c *OIDCConfig) { c.Issuer = "http://localhost:9000/application/o/linnet" }, true, ""},
		{"http to loopback IP", func(c *OIDCConfig) { c.Issuer = "http://127.0.0.1:8080/realms/x" }, true, ""},
		{"query in issuer", func(c *OIDCConfig) { c.Issuer = "https://login.example.org?x=1" }, true, "config.issuer"},
		{"no client ID", func(c *OIDCConfig) { c.ClientID = " " }, true, "config.client_id"},
		{"no groups claim", func(c *OIDCConfig) { c.GroupsClaim = "" }, true, "config.groups_claim"},
		{"scope with a space", func(c *OIDCConfig) { c.Scopes = []string{"openid", "a b"} }, true, "config.scopes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := ok
			c.Scopes = slices.Clone(ok.Scopes)
			tt.mod(&c)
			f := validate.FieldErrors{}
			c.check(f, tt.hasSecret)
			switch {
			case tt.field == "" && len(f) > 0:
				t.Errorf("unexpected errors %v", f)
			case tt.field != "" && f[tt.field] == "":
				t.Errorf("errors = %v, want %s", f, tt.field)
			}
		})
	}
	c := OIDCConfig{Issuer: "https://idp.example.org/", ClientID: "x", Scopes: []string{"email"}}
	c.applyPreset("authentik")
	c.check(validate.FieldErrors{}, true)
	if c.Scopes[0] != "openid" || c.Issuer != "https://idp.example.org" {
		t.Errorf("normalised = %+v", c)
	}
}

func TestIdentityFromClaims(t *testing.T) {
	id := uuid.New()
	entra := OIDCPresets["entra"]
	kc := OIDCPresets["keycloak"]
	nested := OIDCConfig{UsernameClaim: "preferred_username", GroupsClaim: "realm_access.roles"}

	got := identityFromClaims(id, entra, "sub1", map[string]any{
		"preferred_username": "Kate@Example.org", "name": "Kate", "email": "kate@example.org",
		"groups": []any{"0b1c-guid", 42},
	})
	if got.Username != "Kate" || !slices.Equal(got.Groups, []string{"0b1c-guid"}) || got.GroupsIncomplete {
		t.Errorf("entra = %+v", got)
	}
	got = identityFromClaims(id, entra, "sub1", map[string]any{"hasgroups": true})
	if !got.GroupsIncomplete {
		t.Error("hasgroups not treated as overage")
	}
	got = identityFromClaims(id, kc, "sub2", map[string]any{"preferred_username": "x", "groups": []any{"/IT/Helpdesk", "/Staff"}})
	if !slices.Equal(got.Groups, []string{"/IT/Helpdesk", "Helpdesk", "/Staff", "Staff"}) {
		t.Errorf("keycloak groups = %v", got.Groups)
	}
	got = identityFromClaims(id, nested, "sub3", map[string]any{"realm_access": map[string]any{"roles": []any{"helpdesk"}}})
	if !slices.Equal(got.Groups, []string{"helpdesk"}) {
		t.Errorf("nested = %v", got.Groups)
	}
	got = identityFromClaims(id, kc, "sub4", map[string]any{"groups": "single"})
	if !slices.Equal(got.Groups, []string{"single"}) {
		t.Errorf("string claim = %v", got.Groups)
	}
}

func TestSafeReturnTo(t *testing.T) {
	for in, want := range map[string]string{
		"/tickets/IT-1?x=1": "/tickets/IT-1?x=1",
		"":                  "/",
		"//evil.example":    "/",
		`/\evil.example`:    "/",
		"https://evil":      "/",
		"tickets":           "/",
		"/a\r\nLocation: x": "/",
	} {
		if got := SafeReturnTo(in); got != want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", in, got, want)
		}
	}
}
