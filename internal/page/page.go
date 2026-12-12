// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package page is the API's pagination convention (ADR 21): keyset
// pagination with opaque cursors. A list answers {items, next_cursor};
// the client passes next_cursor back as ?cursor= until it's absent.
package page

import (
	"encoding/base64"
	"encoding/json"
	"errors"
)

// Page sizes.
const (
	DefaultLimit = 50
	MaxLimit     = 200
	maxCursor    = 512 // bytes, decoded
)

// ErrCursor means a cursor is malformed or belongs to another list.
var ErrCursor = errors.New("page: invalid cursor")

type envelope struct {
	Kind string          `json:"k"`
	V    json.RawMessage `json:"v"`
}

// Encode makes an opaque cursor for a list of the given kind ("members",
// "messages"…) from the last row's key. The kind stops a cursor from one
// list being used on another. Cursors aren't secret or signed: they hold
// sort keys of rows the caller has already seen, and every query still
// filters by department and permissions.
func Encode(kind string, key any) string {
	v, _ := json.Marshal(key)
	raw, _ := json.Marshal(envelope{Kind: kind, V: v})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Decode reads a cursor made by Encode for kind into key.
func Decode(s, kind string, key any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) > maxCursor {
		return ErrCursor
	}
	var e envelope
	if json.Unmarshal(raw, &e) != nil || e.Kind != kind || json.Unmarshal(e.V, key) != nil {
		return ErrCursor
	}
	return nil
}

// Request is a page request: how many, and after which cursor ("" for
// the first page).
type Request struct {
	Limit  int
	Cursor string
}

// Trim cuts rows fetched with Limit+1 to Limit and reports whether there
// is another page; key makes the cursor from the last row kept.
func Trim[T any](rows []T, limit int, kind string, key func(T) any) ([]T, string) {
	if len(rows) <= limit {
		return rows, ""
	}
	rows = rows[:limit]
	return rows, Encode(kind, key(rows[limit-1]))
}
