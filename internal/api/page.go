// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/kate-0713/linnet/internal/page"
)

// parsePage reads ?limit= (1 to 200, default 50) and ?cursor= (ADR 21).
func parsePage(w http.ResponseWriter, r *http.Request) (page.Request, bool) {
	p := page.Request{Limit: page.DefaultLimit, Cursor: r.URL.Query().Get("cursor")}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > page.MaxLimit {
			writeProblem(w, http.StatusBadRequest, "limit must be 1 to "+strconv.Itoa(page.MaxLimit))
			return p, false
		}
		p.Limit = n
	}
	return p, true
}

// pageJSON is every paged list's response: items, and next_cursor while
// there's more.
type pageJSON[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// badCursor answers 400 if err is a bad cursor, and reports whether it did.
func badCursor(w http.ResponseWriter, err error) bool {
	if errors.Is(err, page.ErrCursor) {
		writeProblem(w, http.StatusBadRequest, "invalid cursor: start again without one")
		return true
	}
	return false
}

func writePage[T any](w http.ResponseWriter, items []T, next string) {
	if items == nil {
		items = []T{}
	}
	writeJSON(w, http.StatusOK, pageJSON[T]{Items: items, NextCursor: next})
}
