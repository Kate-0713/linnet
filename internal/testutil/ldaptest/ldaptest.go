// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ldaptest runs a small in-memory LDAP directory for tests: real
// TLS (ldaps:// and StartTLS), simple binds, and searches with properly
// evaluated filters, including Active Directory's nested-group rule.
package ldaptest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
	"github.com/hashicorp/go-hclog"
	"github.com/jimlambrt/gldap"
)

// inChain is Active Directory's LDAP_MATCHING_RULE_IN_CHAIN.
const inChain = "1.2.840.113556.1.4.1941"

// Entry is a directory object. Attribute names are case-insensitive.
type Entry struct {
	DN    string
	Attrs map[string][]string
}

// Get returns an attribute's values.
func (e Entry) Get(name string) []string {
	for k, v := range e.Attrs {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return nil
}

// Directory is a running test server.
type Directory struct {
	Addr   string // host:port
	CACert string // PEM to trust

	mu       sync.Mutex
	entries  []Entry
	binds    atomic.Int64
	searches atomic.Int64
	srv      *gldap.Server
	tls      *tls.Config
}

// Start runs a directory with ldaps:// (useTLS) or plain ldap:// that
// offers StartTLS, and stops it when the test ends.
func Start(t *testing.T, useTLS bool) *Directory {
	t.Helper()
	caPEM, srvCfg := certs(t)
	d := &Directory{CACert: caPEM, tls: srvCfg}
	srv, err := gldap.NewServer(gldap.WithLogger(hclog.NewNullLogger()))
	if err != nil {
		t.Fatal(err)
	}
	mux, _ := gldap.NewMux()
	_ = mux.Bind(d.bind)
	_ = mux.Search(d.search)
	_ = mux.ExtendedOperation(d.startTLS, gldap.ExtendedOperationStartTLS)
	_ = mux.DefaultRoute(func(w *gldap.ResponseWriter, r *gldap.Request) {
		_ = w.Write(r.NewResponse(gldap.WithResponseCode(gldap.ResultUnwillingToPerform)))
	})
	if err := srv.Router(mux); err != nil {
		t.Fatal(err)
	}
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d.Addr = l.Addr().String()
	_ = l.Close()
	var opts []gldap.Option
	if useTLS {
		opts = append(opts, gldap.WithTLSConfig(srvCfg))
	}
	go func() { _ = srv.Run(d.Addr, opts...) }()
	for !srv.Ready() {
		time.Sleep(time.Millisecond)
	}
	d.srv = srv
	t.Cleanup(func() { _ = srv.Stop() })
	return d
}

// URL is the directory's address, using localhost so the certificate
// matches.
func (d *Directory) URL(scheme string) string {
	_, port, _ := net.SplitHostPort(d.Addr)
	return scheme + "://localhost:" + port
}

// Add stores entries.
func (d *Directory) Add(es ...Entry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entries = append(d.entries, es...)
}

// Set replaces an attribute on an entry.
func (d *Directory) Set(dn, attr string, values ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.entries {
		if strings.EqualFold(d.entries[i].DN, dn) {
			d.entries[i].Attrs[attr] = values
		}
	}
}

// Binds counts bind requests received.
func (d *Directory) Binds() int64 { return d.binds.Load() }

// Searches counts search requests received.
func (d *Directory) Searches() int64 { return d.searches.Load() }

func (d *Directory) bind(w *gldap.ResponseWriter, r *gldap.Request) {
	d.binds.Add(1)
	resp := r.NewBindResponse(gldap.WithResponseCode(gldap.ResultInvalidCredentials))
	defer func() { _ = w.Write(resp) }()
	m, err := r.GetSimpleBindMessage()
	if err != nil || m.Password == "" {
		return // no anonymous or unauthenticated binds
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.entries {
		if strings.EqualFold(e.DN, m.UserName) {
			if pw := e.Get("userPassword"); len(pw) > 0 && pw[0] == string(m.Password) {
				resp.SetResultCode(gldap.ResultSuccess)
			}
			return
		}
	}
}

func (d *Directory) startTLS(w *gldap.ResponseWriter, r *gldap.Request) {
	res := r.NewExtendedResponse(gldap.WithResponseCode(gldap.ResultSuccess))
	res.SetResponseName(gldap.ExtendedOperationStartTLS)
	if err := w.Write(res); err != nil {
		return
	}
	_ = r.StartTLS(d.tls)
}

func (d *Directory) search(w *gldap.ResponseWriter, r *gldap.Request) {
	d.searches.Add(1)
	done := r.NewSearchDoneResponse(gldap.WithResponseCode(gldap.ResultSuccess))
	defer func() { _ = w.Write(done) }()
	m, err := r.GetSearchMessage()
	if err != nil {
		done.SetResultCode(gldap.ResultProtocolError)
		return
	}
	f, err := ldap.CompileFilter(m.Filter)
	if err != nil {
		done.SetResultCode(gldap.ResultFilterError)
		return
	}
	d.mu.Lock()
	var hits []Entry
	for _, e := range d.entries {
		if under(e.DN, m.BaseDN) && d.match(f, e) {
			hits = append(hits, e)
		}
	}
	d.mu.Unlock()
	for i, e := range hits {
		if m.SizeLimit > 0 && int64(i) >= m.SizeLimit {
			done.SetResultCode(gldap.ResultSizeLimitExceeded)
			return
		}
		res := r.NewSearchResponseEntry(e.DN)
		for k, v := range e.Attrs {
			if strings.EqualFold(k, "userPassword") {
				continue
			}
			res.AddAttribute(k, v)
		}
		_ = w.Write(res)
	}
}

func under(dn, base string) bool {
	return strings.HasSuffix(strings.ToLower(dn), strings.ToLower(base))
}

// match evaluates a compiled filter against an entry (called with mu held).
func (d *Directory) match(p *ber.Packet, e Entry) bool {
	switch p.Tag {
	case ldap.FilterAnd:
		for _, c := range p.Children {
			if !d.match(c, e) {
				return false
			}
		}
		return true
	case ldap.FilterOr:
		for _, c := range p.Children {
			if d.match(c, e) {
				return true
			}
		}
		return false
	case ldap.FilterNot:
		return !d.match(p.Children[0], e)
	case ldap.FilterPresent:
		return len(e.Get(p.Data.String())) > 0
	case ldap.FilterEqualityMatch:
		attr, want := p.Children[0].Value.(string), p.Children[1].Data.String()
		for _, v := range e.Get(attr) {
			if strings.EqualFold(v, want) {
				return true
			}
		}
		return false
	case ldap.FilterExtensibleMatch:
		var rule, attr, value string
		for _, c := range p.Children {
			switch c.Tag {
			case 1:
				rule = c.Data.String()
			case 2:
				attr = c.Data.String()
			case 3:
				value = c.Data.String()
			}
		}
		if rule == inChain && strings.EqualFold(attr, "member") {
			return d.memberInChain(e, value, 0)
		}
		return false
	}
	return false
}

// memberInChain reports whether dn is a member of group, directly or
// through nested groups.
func (d *Directory) memberInChain(group Entry, dn string, depth int) bool {
	if depth > 10 {
		return false
	}
	for _, m := range group.Get("member") {
		if strings.EqualFold(m, dn) {
			return true
		}
		for _, sub := range d.entries {
			if strings.EqualFold(sub.DN, m) && d.memberInChain(sub, dn, depth+1) {
				return true
			}
		}
	}
	return false
}

// certs makes a CA and a localhost server certificate.
func certs(t *testing.T) (string, *tls.Config) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ldaptest CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	return caPEM, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	}
}

// Person builds a user entry.
func Person(dn, username, password string, attrs map[string][]string) Entry {
	a := map[string][]string{"objectClass": {"top", "person", "user"}, "userPassword": {password}}
	if username != "" {
		a["sAMAccountName"] = []string{username}
	}
	for k, v := range attrs {
		a[k] = v
	}
	return Entry{DN: dn, Attrs: a}
}

// Group builds a group entry.
func Group(dn string, members ...string) Entry {
	cn := strings.TrimPrefix(strings.SplitN(dn, ",", 2)[0], "CN=")
	return Entry{DN: dn, Attrs: map[string][]string{"objectClass": {"top", "group"}, "cn": {cn}, "member": members}}
}

// GUID is a raw 16-byte objectGUID, little-endian like Active Directory.
func GUID(b [16]byte) string { return string(b[:]) }
