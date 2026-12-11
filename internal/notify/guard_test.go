// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"net/netip"
	"testing"
)

func TestAllowed(t *testing.T) {
	t.Parallel()
	lan := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("fd00:1::/64")}
	for _, tc := range []struct {
		addr  string
		allow []netip.Prefix
		want  bool
	}{
		{"93.184.216.34", nil, true},
		{"2606:4700::1111", nil, true},
		{"127.0.0.1", nil, false},
		{"::1", nil, false},
		{"10.1.2.3", nil, false},
		{"172.16.0.1", nil, false},
		{"192.168.1.10", nil, false},
		{"169.254.169.254", nil, false}, // cloud metadata
		{"100.64.0.1", nil, false},      // CGNAT
		{"0.0.0.0", nil, false},
		{"224.0.0.1", nil, false},
		{"255.255.255.255", nil, false},
		{"198.18.0.1", nil, false},
		{"fe80::1", nil, false},
		{"fd00::1", nil, false},
		{"::ffff:127.0.0.1", nil, false}, // v4-mapped loopback
		{"::ffff:10.0.0.1", nil, false},
		{"64:ff9b::a00:1", nil, false}, // NAT64 to 10.0.0.1
		{"2002:a00:1::", nil, false},   // 6to4
		{"192.168.1.10", lan, true},
		{"::ffff:192.168.1.10", lan, true},
		{"192.168.2.10", lan, false},
		{"fd00:1::5", lan, true},
		{"fd00:2::5", lan, false},
		{"127.0.0.1", lan, false},
	} {
		if got := Allowed(netip.MustParseAddr(tc.addr), tc.allow); got != tc.want {
			t.Errorf("Allowed(%s, %v) = %v, want %v", tc.addr, tc.allow, got, tc.want)
		}
	}
}

func TestLiteralAllowed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"example.com", true}, // names are checked when dialled
		{"localhost", false},
		{"LOCALHOST.", false},
		{"127.0.0.1", false},
		{"::1", false},
		{"8.8.8.8", true},
		{"0x7f.1", false}, // odd spellings of 127.0.0.1 are refused outright
		{"127.1", false},
		{"cafe.example", true},
		{"add.be", true},
		{"2130706433", false},
	} {
		if got := literalAllowed(tc.host, nil); got != tc.want {
			t.Errorf("literalAllowed(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestSign(t *testing.T) {
	t.Parallel()
	body := []byte(`{"a":1}`)
	sig := Sign([]byte("whsec_x"), 1700000000, body)
	if !Verify([]byte("whsec_x"), 1700000000, body, sig) {
		t.Fatal("own signature doesn't verify")
	}
	for name, ok := range map[string]bool{
		"other secret": Verify([]byte("whsec_y"), 1700000000, body, sig),
		"other time":   Verify([]byte("whsec_x"), 1700000001, body, sig),
		"other body":   Verify([]byte("whsec_x"), 1700000000, []byte(`{"a":2}`), sig),
		"garbage":      Verify([]byte("whsec_x"), 1700000000, body, "sha256=zz"),
	} {
		if ok {
			t.Errorf("%s verified", name)
		}
	}
	if a, b := newSecret(), newSecret(); a == b || len(a) < 40 {
		t.Errorf("weak secrets %q %q", a, b)
	}
}
