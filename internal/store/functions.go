// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"database/sql/driver"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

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

// WordSimilarity is the Go side of word_similarity. It runs once per
// candidate row, so it avoids allocating: the word's trigrams are computed
// once and cached, and each word of text is scanned with a three-rune
// window, marking the word's trigrams it contains in a bitmask.
func WordSimilarity(word, text string) float64 {
	q := wordTrigrams(word)
	if len(q) == 0 {
		return 0
	}
	if len(q) > 64 { // a word over 60 characters: not worth a fast path
		return wordSimilaritySlow(word, text)
	}
	if !isASCII(text) {
		text = cases.Fold().String(text)
	}
	best := 0
	inWord := false
	var a, b rune // the two runes before the current one
	var mask uint64
	see := func(t trigram) {
		for i := range q {
			if q[i] == t {
				mask |= 1 << i
				return
			}
		}
	}
	finish := func() {
		if inWord {
			see(trigram{a, b, ' '})
			best = max(best, bits.OnesCount64(mask))
		}
		inWord, mask = false, 0
	}
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			finish()
			continue
		}
		if r < utf8.RuneSelf && 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		if !inWord {
			inWord, a, b = true, ' ', ' '
		}
		see(trigram{a, b, r})
		a, b = b, r
	}
	finish()
	return float64(best) / float64(len(q))
}

type trigram [3]rune

// queryCache holds the trigrams of recently searched words: word_similarity
// gets the same word on every row of a query.
var queryCache sync.Map // string -> []trigram

func wordTrigrams(word string) []trigram {
	if v, ok := queryCache.Load(word); ok {
		return v.([]trigram)
	}
	var out []trigram
	for _, w := range trigramWords(word) {
		for _, t := range trigrams(w) {
			r := []rune(t)
			tg := trigram{r[0], r[1], r[2]}
			if !slices.Contains(out, tg) {
				out = append(out, tg)
			}
		}
	}
	if n := cacheSize.Add(1); n > 1024 { // bounded: forget everything now and then
		queryCache.Clear()
		cacheSize.Store(0)
	}
	queryCache.Store(word, out)
	return out
}

var cacheSize atomic.Int64

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// wordSimilaritySlow is the straightforward version: the reference the
// fast one is tested against, and the fallback for very long words.
func wordSimilaritySlow(word, text string) float64 {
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
