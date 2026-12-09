// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sso

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-ldap/ldap/v3"
	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/auth"
)

const (
	dialTimeout    = 5 * time.Second
	requestTimeout = 10 * time.Second
	maxGroups      = 1000
)

var (
	// errNoSuchUser means the directory has nobody (or more than one
	// person) matching the username: try the next directory.
	errNoSuchUser = errors.New("sso: no such directory user")
	// errUnreachable wraps connection and service-account failures.
	errUnreachable = errors.New("sso: directory unreachable")
)

// ldapEntry is the person found by a lookup.
type ldapEntry struct {
	DN          string
	Username    string
	DisplayName string
	Email       string
	Subject     string
	Groups      []string
}

func (c LDAPConfig) tlsConfig() (*tls.Config, error) {
	u, err := url.Parse(c.URL)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	if c.CACert != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(c.CACert)) {
			return nil, errors.New("invalid CA certificate")
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

// connect dials, upgrades with StartTLS if configured, and binds as the
// service account.
func (c LDAPConfig) connect(ctx context.Context, bindPassword string) (*ldap.Conn, error) {
	tlsCfg, err := c.tlsConfig()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnreachable, err)
	}
	d := &net.Dialer{Timeout: dialTimeout}
	if dl, ok := ctx.Deadline(); ok {
		d.Deadline = dl
	}
	conn, err := ldap.DialURL(c.URL, ldap.DialWithDialer(d), ldap.DialWithTLSConfig(tlsCfg))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnreachable, err)
	}
	conn.SetTimeout(requestTimeout)
	if c.StartTLS {
		if err := conn.StartTLS(tlsCfg); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("%w: StartTLS: %w", errUnreachable, err)
		}
	}
	if c.BindDN != "" {
		if err := conn.Bind(c.BindDN, bindPassword); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("%w: service account bind: %w", errUnreachable, err)
		}
	}
	return conn, nil
}

// lookup finds exactly one person by username, with their groups.
func (c LDAPConfig) lookup(conn *ldap.Conn, username string) (ldapEntry, error) {
	filter := strings.Replace(c.UserFilter, "{username}", ldap.EscapeFilter(username), 1)
	attrs := []string{c.UsernameAttr, c.DisplayNameAttr, c.EmailAttr, c.IDAttr, "memberOf"}
	res, err := conn.Search(ldap.NewSearchRequest(c.UserBaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
		2, int(requestTimeout/time.Second), false, filter, attrs, nil))
	switch {
	case ldap.IsErrorWithCode(err, ldap.LDAPResultNoSuchObject), ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded):
		return ldapEntry{}, errNoSuchUser
	case err != nil:
		return ldapEntry{}, fmt.Errorf("%w: search: %w", errUnreachable, err)
	case len(res.Entries) != 1:
		// None, or ambiguous: never guess which person is meant.
		return ldapEntry{}, errNoSuchUser
	}
	e := res.Entries[0]
	out := ldapEntry{
		DN:          e.DN,
		Username:    e.GetAttributeValue(c.UsernameAttr),
		DisplayName: e.GetAttributeValue(c.DisplayNameAttr),
		Email:       e.GetAttributeValue(c.EmailAttr),
		Subject:     subjectFrom(c.IDAttr, e.GetRawAttributeValue(c.IDAttr)),
	}
	if out.Username == "" || out.Subject == "" {
		return ldapEntry{}, fmt.Errorf("%w: entry %q has no %s or %s", errUnreachable, e.DN, c.UsernameAttr, c.IDAttr)
	}

	var groupDNs []string
	if c.GroupBaseDN == "" {
		groupDNs = e.GetAttributeValues("memberOf")
	} else {
		gf := strings.Replace(c.GroupFilter, "{dn}", ldap.EscapeFilter(e.DN), 1)
		gr, err := conn.Search(ldap.NewSearchRequest(c.GroupBaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
			maxGroups, int(requestTimeout/time.Second), false, gf, []string{"cn"}, nil))
		if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultNoSuchObject) && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
			return ldapEntry{}, fmt.Errorf("%w: group search: %w", errUnreachable, err)
		}
		if gr != nil {
			for _, g := range gr.Entries {
				groupDNs = append(groupDNs, g.DN)
			}
		}
	}
	out.Groups = groupNames(groupDNs)
	return out, nil
}

// groupNames gives each group's DN and its first RDN value (the CN), so a
// group mapping may use either.
func groupNames(dns []string) []string {
	out := make([]string, 0, 2*len(dns))
	for _, dn := range dns {
		out = append(out, dn)
		if p, err := ldap.ParseDN(dn); err == nil && len(p.RDNs) > 0 && len(p.RDNs[0].Attributes) > 0 {
			out = append(out, p.RDNs[0].Attributes[0].Value)
		}
	}
	return out
}

// subjectFrom renders the stable ID. Active Directory's objectGUID is 16
// raw bytes with the first three fields little-endian; it's shown the
// way AD tools show it. Other binary values are hex.
func subjectFrom(attr string, raw []byte) string {
	if strings.EqualFold(attr, "objectGUID") && len(raw) == 16 {
		var r [16]byte
		copy(r[:], raw)
		b := r
		b[0], b[1], b[2], b[3] = r[3], r[2], r[1], r[0]
		b[4], b[5] = r[5], r[4]
		b[6], b[7] = r[7], r[6]
		return uuid.UUID(b).String()
	}
	if utf8.Valid(raw) {
		return strings.TrimSpace(string(raw))
	}
	return fmt.Sprintf("%x", raw)
}

// authenticate finds the person and checks their password by binding as
// them. The groups are read first, with the service account.
func (c LDAPConfig) authenticate(ctx context.Context, bindPassword, username, password string) (ldapEntry, error) {
	// An empty password makes a simple bind "unauthenticated", which many
	// servers accept. Never send one.
	if password == "" {
		return ldapEntry{}, auth.ErrInvalidCredentials
	}
	conn, err := c.connect(ctx, bindPassword)
	if err != nil {
		return ldapEntry{}, err
	}
	defer conn.Close()
	e, err := c.lookup(conn, username)
	if err != nil {
		return ldapEntry{}, err
	}
	if err := conn.Bind(e.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return ldapEntry{}, auth.ErrInvalidCredentials
		}
		return ldapEntry{}, fmt.Errorf("%w: user bind: %w", errUnreachable, err)
	}
	return e, nil
}
