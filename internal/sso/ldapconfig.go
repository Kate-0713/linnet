// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sso

import (
	"crypto/x509"
	"net/url"
	"strings"

	"github.com/go-ldap/ldap/v3"

	"github.com/kate-0713/linnet/internal/validate"
)

// LDAPConfig is an LDAP or Active Directory connection. The bind password
// is the provider's secret, stored encrypted and never returned.
type LDAPConfig struct {
	// URL is ldaps://host[:port] or ldap://host[:port].
	URL string `json:"url"`
	// StartTLS upgrades an ldap:// connection before anything is sent.
	StartTLS bool `json:"start_tls"`
	// AllowPlaintext permits ldap:// without StartTLS, which sends
	// passwords unencrypted. For a directory on the same host only.
	AllowPlaintext bool `json:"allow_plaintext"`
	// CACert is a PEM bundle for a private CA; empty uses the system roots.
	// Certificates are always verified.
	CACert string `json:"ca_cert"`
	// BindDN is the service account used to find people. Empty searches
	// anonymously (OpenLDAP may allow it; Active Directory doesn't).
	BindDN string `json:"bind_dn"`

	UserBaseDN string `json:"user_base_dn"`
	// UserFilter finds one person; {username} is replaced, escaped.
	UserFilter      string `json:"user_filter"`
	UsernameAttr    string `json:"username_attr"`
	DisplayNameAttr string `json:"display_name_attr"`
	EmailAttr       string `json:"email_attr"`
	// IDAttr never changes for a person (objectGUID, entryUUID), so
	// renames in the directory don't create a second Linnet account.
	IDAttr string `json:"id_attr"`

	// Groups come from the person's memberOf attribute unless GroupBaseDN
	// is set; then GroupFilter ({dn} is the person's DN, escaped) finds
	// them. For nested Active Directory groups use
	// (member:1.2.840.113556.1.4.1941:={dn}).
	GroupBaseDN string `json:"group_base_dn"`
	GroupFilter string `json:"group_filter"`
}

// Presets fill in the attribute names for common directories. Zentyal
// and Samba are Active Directory compatible.
var Presets = map[string]LDAPConfig{
	"active_directory": {
		UserFilter:   "(&(objectCategory=person)(objectClass=user)(sAMAccountName={username}))",
		UsernameAttr: "sAMAccountName", DisplayNameAttr: "displayName", EmailAttr: "mail", IDAttr: "objectGUID",
		GroupFilter: "(member:1.2.840.113556.1.4.1941:={dn})",
	},
	"openldap": {
		UserFilter:   "(&(objectClass=inetOrgPerson)(uid={username}))",
		UsernameAttr: "uid", DisplayNameAttr: "cn", EmailAttr: "mail", IDAttr: "entryUUID",
		GroupFilter: "(&(objectClass=groupOfNames)(member={dn}))",
	},
}

// applyPreset fills empty fields from a preset.
func (c *LDAPConfig) applyPreset(name string) bool {
	p, ok := Presets[name]
	if !ok {
		return false
	}
	fill := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	fill(&c.UserFilter, p.UserFilter)
	fill(&c.UsernameAttr, p.UsernameAttr)
	fill(&c.DisplayNameAttr, p.DisplayNameAttr)
	fill(&c.EmailAttr, p.EmailAttr)
	fill(&c.IDAttr, p.IDAttr)
	fill(&c.GroupFilter, p.GroupFilter)
	return true
}

func (c *LDAPConfig) trim() {
	for _, s := range []*string{&c.URL, &c.BindDN, &c.UserBaseDN, &c.UserFilter, &c.UsernameAttr,
		&c.DisplayNameAttr, &c.EmailAttr, &c.IDAttr, &c.GroupBaseDN, &c.GroupFilter} {
		*s = strings.TrimSpace(*s)
	}
}

// check validates the configuration. Field names are prefixed "config.".
func (c *LDAPConfig) check(f validate.FieldErrors, hasSecret bool) {
	c.trim()
	u, err := url.Parse(c.URL)
	switch {
	case err != nil || (u.Scheme != "ldap" && u.Scheme != "ldaps") || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.User != nil || u.RawQuery != "":
		f.Add("config.url", "must be ldaps://host[:port] or ldap://host[:port]")
	case u.Scheme == "ldaps" && c.StartTLS:
		f.Add("config.start_tls", "is for ldap:// URLs; ldaps:// is already encrypted")
	case u.Scheme == "ldap" && !c.StartTLS && !c.AllowPlaintext:
		f.Add("config.url", "ldap:// without StartTLS sends passwords unencrypted: use ldaps://, turn on start_tls, or set allow_plaintext")
	}
	if c.CACert != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(c.CACert)) {
		f.Add("config.ca_cert", "must be one or more PEM certificates")
	}
	if c.BindDN == "" && hasSecret {
		f.Add("config.bind_dn", "is required when a bind password is set")
	}
	if c.BindDN != "" && !hasSecret {
		f.Add("bind_password", "is required for a bind DN")
	}
	if c.BindDN != "" {
		if _, err := ldap.ParseDN(c.BindDN); err != nil {
			f.Add("config.bind_dn", "must be a valid DN")
		}
	}
	if _, err := ldap.ParseDN(c.UserBaseDN); err != nil || c.UserBaseDN == "" {
		f.Add("config.user_base_dn", "must be a valid DN")
	}
	if strings.Count(c.UserFilter, "{username}") != 1 {
		f.Add("config.user_filter", "must contain {username} exactly once")
	} else if _, err := ldap.CompileFilter(strings.Replace(c.UserFilter, "{username}", "x", 1)); err != nil {
		f.Add("config.user_filter", "is not a valid LDAP filter")
	}
	for field, v := range map[string]string{
		"config.username_attr": c.UsernameAttr, "config.display_name_attr": c.DisplayNameAttr,
		"config.email_attr": c.EmailAttr, "config.id_attr": c.IDAttr,
	} {
		if !validAttr(v) {
			f.Add(field, "must be an attribute name")
		}
	}
	if c.GroupBaseDN != "" {
		if _, err := ldap.ParseDN(c.GroupBaseDN); err != nil {
			f.Add("config.group_base_dn", "must be a valid DN")
		}
		if strings.Count(c.GroupFilter, "{dn}") != 1 {
			f.Add("config.group_filter", "must contain {dn} exactly once")
		} else if _, err := ldap.CompileFilter(strings.Replace(c.GroupFilter, "{dn}", "x", 1)); err != nil {
			f.Add("config.group_filter", "is not a valid LDAP filter")
		}
	}
}

func validAttr(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == ';'
		if !ok {
			return false
		}
	}
	return true
}
