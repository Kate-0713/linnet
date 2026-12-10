// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"database/sql/driver"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"modernc.org/sqlite"
)

// SQL functions registered on Linnet's private driver. They exist only on
// connections Linnet opens, so they appear in queries, never in the schema:
// the database stays usable from any SQLite shell.

// casefold(x) is Unicode simple case folding, for case-insensitive
// matching beyond ASCII: SQLite's lower() and LIKE fold ASCII only.
func casefold(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	switch v := args[0].(type) {
	case string:
		return cases.Fold().String(v), nil
	case []byte:
		return cases.Fold().String(string(v)), nil
	default: // NULL and numbers pass through, as with lower()
		return v, nil
	}
}

// word_similarity(word, text) is pg_trgm's word similarity for a single
// word: the share of the word's trigrams found in the best-matching word of
// text, from 0 to 1. Search uses it for typo-tolerant title matching
// (threshold 0.6, as on Postgres): "printr" scores 0.71 against "Printer",
// a transposition like "pritner" only 0.5.
//
// pg_trgm also considers runs of several words; for the one-word queries
// search sends here, the best match is a single word, so this gives the
// same answer.
func wordSimilarity(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	word, ok1 := args[0].(string)
	text, ok2 := args[1].(string)
	if !ok1 || !ok2 {
		return nil, nil
	}
	return WordSimilarity(word, text), nil
}

// WordSimilarity is the Go side of word_similarity, exported for tests.
func WordSimilarity(word, text string) float64 {
	want := map[string]bool{}
	for _, w := range trigramWords(word) {
		for _, t := range trigrams(w) {
			want[t] = true
		}
	}
	if len(want) == 0 {
		return 0
	}
	best := 0
	for _, w := range trigramWords(text) {
		seen := map[string]bool{}
		n := 0
		for _, t := range trigrams(w) {
			if want[t] && !seen[t] {
				seen[t] = true
				n++
			}
		}
		best = max(best, n)
	}
	return float64(best) / float64(len(want))
}

// trigramWords splits s into lower-cased runs of letters and digits, as
// pg_trgm does.
func trigramWords(s string) []string {
	return strings.FieldsFunc(cases.Fold().String(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// trigrams pads a word with two spaces in front and one behind, as pg_trgm
// does, and returns its three-rune windows.
func trigrams(w string) []string {
	r := []rune("  " + w + " ")
	out := make([]string, 0, len(r)-2)
	for i := 0; i+3 <= len(r); i++ {
		out = append(out, string(r[i:i+3]))
	}
	return out
}
