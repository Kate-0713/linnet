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

// These mirror the CHECK constraints on departments.
var (
	slugRe         = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	ticketPrefixRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)
)

// Slug reports whether s is a valid department slug.
func Slug(s string) bool { return len(s) <= 63 && slugRe.MatchString(s) }

// TicketPrefix reports whether s is a valid ticket-number prefix.
func TicketPrefix(s string) bool { return ticketPrefixRe.MatchString(s) }

// NonBlank reports whether s has content and is at most maxLen bytes.
func NonBlank(s string, maxLen int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= maxLen
}
