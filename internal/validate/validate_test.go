// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package validate

import (
	"strings"
	"testing"
)

func TestEmail(t *testing.T) {
	tests := map[string]bool{
		"kate@example.org":                  true,
		"kate+helpdesk@example.co.uk":       true,
		"":                                  false,
		"kate":                              false,
		"Kate <kate@example.org>":           false,
		"<kate@example.org>":                false,
		" kate@example.org":                 false,
		strings.Repeat("a", 250) + "@x.org": false,
	}
	for in, want := range tests {
		if got := Email(in); got != want {
			t.Errorf("Email(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestUsername(t *testing.T) {
	tests := map[string]bool{
		"kate": true, "Kate.OGrady": true, "k_o-1": true, "1kate": true,
		strings.Repeat("a", 64): true, strings.Repeat("a", 65): false,
		"": false, ".kate": false, "-kate": false, "kate@example.org": false,
		"kate o": false, "kat\u00e9": false, "DOMAIN\\kate": false,
	}
	for in, want := range tests {
		if got := Username(in); got != want {
			t.Errorf("Username(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSlugAndPrefix(t *testing.T) {
	slugs := map[string]bool{"it": true, "side-work-client-a": true, "IT": false, "-it": false, "it--x": false, "": false, strings.Repeat("a", 64): false,
		"login": false, "account": false, "setup": false, "api": false, "logins": true}
	for in, want := range slugs {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %v, want %v", in, got, want)
		}
	}
	prefixes := map[string]bool{"IT": true, "CA1": true, "it": false, "1T": false, "ABCDEFGHIJK": false, "": false}
	for in, want := range prefixes {
		if got := TicketPrefix(in); got != want {
			t.Errorf("TicketPrefix(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestFieldErrors(t *testing.T) {
	f := FieldErrors{}
	if f.Err() != nil {
		t.Fatal("empty FieldErrors must be nil error")
	}
	f.Add("email", "is required")
	f.Add("email", "second message ignored")
	f.Add("department.slug", "is invalid")
	if got, want := f.Err().Error(), "invalid input: department.slug: is invalid; email: is required"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}
