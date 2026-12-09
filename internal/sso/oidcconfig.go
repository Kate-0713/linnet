// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sso

import (
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/kate-0713/linnet/internal/validate"
)

// OIDCConfig is an OpenID Connect provider (Entra ID, Authentik, Keycloak).
// The client secret is the provider's secret, stored encrypted.
type OIDCConfig struct {
	// Issuer is the provider's issuer URL; its discovery document is
	// fetched from Issuer + "/.well-known/openid-configuration".
	Issuer   string   `json:"issuer"`
	ClientID string   `json:"client_id"`
	Scopes   []string `json:"scopes"`

	// UsernameClaim names the claim used as the Linnet username for new
	// accounts and for linking. StripDomain turns "kate@example.org" into
	// "kate" (Entra ID's preferred_username is an email-style UPN).
	UsernameClaim    string `json:"username_claim"`
	StripDomain      bool   `json:"strip_domain"`
	DisplayNameClaim string `json:"display_name_claim"`
	EmailClaim       string `json:"email_claim"`
	// GroupsClaim names the claim listing the person's groups; dotted
	// paths reach nested claims (realm_access.roles). A person without
	// the claim has no groups.
	GroupsClaim string `json:"groups_claim"`
}

// OIDCPresets fill in the claim names for common providers.
//
//   - entra: group mappings use group object IDs (GUIDs) unless the app
//     registration is set to emit names; usernames lose their @domain.
//   - authentik: groups are names.
//   - keycloak: needs a "Group Membership" mapper on the client with
//     claim name "groups"; a mapping may use "/Parent/Child" or "Child".
var OIDCPresets = map[string]OIDCConfig{
	"entra": {
		Scopes:        []string{"openid", "profile", "email"},
		UsernameClaim: "preferred_username", StripDomain: true,
		DisplayNameClaim: "name", EmailClaim: "email", GroupsClaim: "groups",
	},
	"authentik": {
		Scopes:        []string{"openid", "profile", "email"},
		UsernameClaim: "preferred_username", DisplayNameClaim: "name", EmailClaim: "email", GroupsClaim: "groups",
	},
	"keycloak": {
		Scopes:        []string{"openid", "profile", "email"},
		UsernameClaim: "preferred_username", DisplayNameClaim: "name", EmailClaim: "email", GroupsClaim: "groups",
	},
}

func (c *OIDCConfig) applyPreset(name string) bool {
	p, ok := OIDCPresets[name]
	if !ok {
		return false
	}
	if len(c.Scopes) == 0 {
		c.Scopes = p.Scopes
	}
	fill := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	fill(&c.UsernameClaim, p.UsernameClaim)
	fill(&c.DisplayNameClaim, p.DisplayNameClaim)
	fill(&c.EmailClaim, p.EmailClaim)
	fill(&c.GroupsClaim, p.GroupsClaim)
	c.StripDomain = c.StripDomain || p.StripDomain
	return true
}

// check validates the configuration. Field names are prefixed "config.".
func (c *OIDCConfig) check(f validate.FieldErrors, hasSecret bool) {
	c.Issuer = strings.TrimRight(strings.TrimSpace(c.Issuer), "/")
	c.ClientID = strings.TrimSpace(c.ClientID)
	if !secureIssuer(c.Issuer) {
		f.Add("config.issuer", "must be an https:// URL (http:// only for localhost)")
	}
	if c.ClientID == "" || len(c.ClientID) > 500 {
		f.Add("config.client_id", "is required")
	}
	if !hasSecret {
		f.Add("client_secret", "is required (Linnet is a confidential client)")
	}
	if !slices.Contains(c.Scopes, "openid") {
		c.Scopes = append([]string{"openid"}, c.Scopes...)
	}
	for _, s := range c.Scopes {
		if s == "" || strings.ContainsAny(s, " \t\r\n") || len(s) > 200 {
			f.Add("config.scopes", "must be scope names without spaces")
			break
		}
	}
	for field, v := range map[string]string{
		"config.username_claim": c.UsernameClaim, "config.display_name_claim": c.DisplayNameClaim,
		"config.email_claim": c.EmailClaim, "config.groups_claim": c.GroupsClaim,
	} {
		if strings.TrimSpace(v) == "" || len(v) > 200 {
			f.Add(field, "is required")
		}
	}
}

// secureIssuer allows https, and http only to the local machine (for a
// provider running alongside, or tests).
func secureIssuer(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		ip := net.ParseIP(h)
		return h == "localhost" || (ip != nil && ip.IsLoopback())
	}
	return false
}
