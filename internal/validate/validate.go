// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package validate holds input-validation helpers shared by the domains.
package validate

import (
	"net/mail"
	"regexp"
	"slices"
	"strings"
)

// FieldErrors maps an input field to a message safe to show the user.
// The API layer renders it as a 422 with the fields listed.
type FieldErrors map[string]string

func (f FieldErrors) Error() string {
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + ": " + f[k]
	}
	return "invalid input: " + strings.Join(parts, "; ")
}

// Add records a problem with a field (the first one per field wins).
func (f FieldErrors) Add(field, msg string) {
	if _, ok := f[field]; !ok {
		f[field] = msg
	}
}

// Err returns f as an error, or nil if it is empty.
func (f FieldErrors) Err() error {
	if len(f) == 0 {
		return nil
	}
	return f
}

// Email reports whether s is a bare address (no display name or brackets).
func Email(s string) bool {
	if len(s) > 254 {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == ""
}

// These mirror CHECK constraints in the schema.
var (
	usernameRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	slugRe         = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	ticketPrefixRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)
)

// Username reports whether s is a valid username: 1 to 64 letters, digits,
// dots, hyphens or underscores, starting with a letter or digit. This fits
// AD sAMAccountName and POSIX uid conventions, and an email can't pass.
func Username(s string) bool { return usernameRe.MatchString(s) }

// Slug reports whether s is a valid department slug.
func Slug(s string) bool { return len(s) <= 63 && slugRe.MatchString(s) && !reservedSlugs[s] }

// reservedSlugs are top-level paths of the web UI, which puts departments
// at /<slug>/…; a department can't take one.
var reservedSlugs = map[string]bool{
	"account": true, "admin": true, "api": true, "app": true, "healthz": true, "login": true,
	"logout": true, "readyz": true, "set-password": true, "settings": true, "setup": true,
}

// SlugReserved reports whether s is a slug the web UI keeps for itself.
func SlugReserved(s string) bool { return reservedSlugs[s] }

// TicketPrefix reports whether s is a valid ticket-number prefix.
func TicketPrefix(s string) bool { return ticketPrefixRe.MatchString(s) }

// NonBlank reports whether s has content and is at most maxLen bytes.
func NonBlank(s string, maxLen int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= maxLen
}
