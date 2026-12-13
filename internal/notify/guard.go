// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// SSRF protection (ADR 17). Webhook URLs are typed by department admins,
// so a URL could point Linnet at its own host, the LAN, or a cloud
// metadata service. Every connection's actual address is checked as it is
// dialled, after DNS, so a name that resolves somewhere else later (DNS
// rebinding) is caught too. Special-purpose addresses are refused unless
// a system admin lists their network.

// ErrBlocked means the destination address isn't allowed.
var ErrBlocked = errors.New("destination is on a private or special network that isn't allowed")

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // this network
		"100.64.0.0/10",   // carrier-grade NAT
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // documentation
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"240.0.0.0/4",     // reserved, and broadcast
		"64:ff9b::/96",    // NAT64: would reach IPv4 inside
		"64:ff9b:1::/48",  // local NAT64
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4: embeds an IPv4 address
		"100::/64",        // discard
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// Allowed reports whether a webhook may connect to addr, given the
// private networks a system admin has allowed.
func Allowed(addr netip.Addr, allow []netip.Prefix) bool {
	addr = addr.Unmap()
	for _, p := range allow {
		if p.Contains(addr) {
			return true
		}
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsInterfaceLocalMulticast() || addr.IsUnspecified() || !addr.IsValid() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// Client limits.
const (
	connectTimeout  = 5 * time.Second
	requestTimeout  = 15 * time.Second
	maxResponseRead = 4 << 10
)

// Dialer connects only to allowed addresses: the resolved address of
// every connection is checked, so a name can't point somewhere private
// (DNS rebinding). For anything a department admin gives an address for
// (webhooks, Matrix, IMAP mailboxes).
func Dialer(allow []netip.Prefix, timeout time.Duration) *net.Dialer {
	return &net.Dialer{
		Timeout: timeout,
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrBlocked, address)
			}
			if !Allowed(ap.Addr(), allow) {
				return fmt.Errorf("%w: %s", ErrBlocked, ap.Addr())
			}
			return nil
		},
	}
}

// LiteralAllowed reports whether host, if it's an IP literal or localhost,
// may be reached; names are checked when dialled.
func LiteralAllowed(host string, allow []netip.Prefix) bool { return literalAllowed(host, allow) }

// testRoots lets tests trust an httptest TLS server; nil otherwise.
var testRoots = func() *tls.Config { return nil }

// newClient returns an HTTP client that only connects to allowed
// addresses, ignores proxy settings (a proxy would hide the destination)
// and never follows redirects (a redirect could point anywhere).
func newClient(allow []netip.Prefix) *http.Client {
	d := Dialer(allow, connectTimeout)
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            d.DialContext,
		TLSHandshakeTimeout:    connectTimeout,
		ResponseHeaderTimeout:  requestTimeout,
		MaxResponseHeaderBytes: 16 << 10,
		DisableKeepAlives:      true, // each delivery dials, and is checked, afresh
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        testRoots(),
	}
	return &http.Client{
		Transport: tr,
		Timeout:   requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// literalAllowed checks a URL host that is an IP literal, for an early,
// friendly error when a webhook is saved. Names are checked when dialled.
func literalAllowed(host string, allow []netip.Prefix) bool {
	a, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err == nil {
		return Allowed(a, allow)
	}
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return false
	}
	// Numeric spellings some resolvers read as an IP (2130706433,
	// 0x7f.1, 127.1) are ambiguous: refuse rather than guess.
	return strings.Trim(h, "0123456789abcdefx.") != "" || !strings.ContainsAny(h, "0123456789")
}

// AllowList gives the current private-network allowlist.
type AllowList func(ctx context.Context) ([]netip.Prefix, error)
