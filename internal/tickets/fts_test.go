// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/kate-0713/linnet/internal/store"
)

func TestParseFTS(t *testing.T) {
	for _, tc := range []struct {
		text    string
		match   string
		exclude string
	}{
		{"printer", `("printer")`, ""},
		{"printer jam", `("printer" AND "jam")`, ""},
		{`"paper jam"`, `("paper jam")`, ""},
		{"jam -toner", `(("jam") NOT "toner")`, ""},
		{`jam -"toner smudges" -ink`, `(("jam") NOT "toner smudges" NOT "ink")`, ""},
		{"vpn OR laptop", `("vpn") OR ("laptop")`, ""},
		{"vpn or laptop", `("vpn") OR ("laptop")`, ""},
		{"a b OR c", `("b") OR ("c")`, ""}, // "a" is a stop word
		{"printer broken OR vpn", `("printer" AND "broken") OR ("vpn")`, ""},
		{"OR printer OR", `("printer")`, ""},
		{"printer OR OR vpn", `("printer") OR ("vpn")`, ""},
		{"-toner", "", `"toner"`},
		{"-toner -ink", "", `"toner" OR "ink"`},
		{"printer OR -toner", `("printer")`, ""},
		{"the printer is broken", `("printer" AND "broken")`, ""},
		{`"the printer"`, `("the printer")`, ""}, // phrases keep stop words
		{"the and of", "", ""},
		{"- -- ! ...", "", ""},
		{"", "", ""},
		// FTS5 syntax is quoted, never interpreted.
		{"title:secret", `("title:secret")`, ""},
		{"NEAR(a b)", `("NEAR(a" AND "b)")`, ""},
		{"print*", `("print*")`, ""},
		{`say "hi`, `("say" AND "hi")`, ""},
		{`x"y`, `("x" AND "y")`, ""},
		{"AND NOT", "", ""}, // both stop words
		{"Café Straße", `("Café" AND "Straße")`, ""},
	} {
		got := parseFTS(tc.text)
		if got.Match != tc.match || got.Exclude != tc.exclude {
			t.Errorf("parseFTS(%q) = %q / %q, want %q / %q", tc.text, got.Match, got.Exclude, tc.match, tc.exclude)
		}
	}
}

func TestTrigramQuery(t *testing.T) {
	for _, tc := range []struct{ word, want string }{
		{"printr", `"pri" OR "rin" OR "int" OR "ntr"`},
		{"Kerberos", `"ker" OR "erb" OR "rbe" OR "ber" OR "ero" OR "ros"`},
		{"vpn01", `"vpn" OR "pn0" OR "n01"`},
		{"prnt", ""},    // too short: may match through padded trigrams only
		{"gkgkg", ""},   // inner trigrams repeat: only two distinct
		{"aaaaaaa", ""}, // one distinct inner trigram
		{"abcab", `"abc" OR "bca" OR "cab"`},
		{"café1", ""},  // not ASCII
		{"e.mail", ""}, // punctuation splits words in word_similarity
		{"vpn_01", ""}, // as above
		{"", ""},
	} {
		if got := trigramQuery(tc.word); got != tc.want {
			t.Errorf("trigramQuery(%q) = %q, want %q", tc.word, got, tc.want)
		}
	}
}

// The trigram index can only narrow the fuzzy match safely if every title
// word_similarity accepts shares an inner trigram with the word. This
// checks that claim on typos of real words (dropped, doubled, swapped and
// changed letters) and on random titles.
func TestTrigramPrefilterNeverDropsAMatch(t *testing.T) {
	for _, letters := range []string{"abcdefghijklmnopqrstuvwxyz0123456789", "abc", "ab"} {
		// Small alphabets make repeated trigrams, the case that broke the
		// first version of the proof.
		checkPrefilter(t, letters)
	}
}

func checkPrefilter(t *testing.T, letters string) {
	t.Helper()
	rng := rand.New(rand.NewPCG(5, uint64(len(letters))))
	randWord := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = letters[rng.IntN(len(letters))]
		}
		return string(b)
	}
	typo := func(w string) string {
		i := rng.IntN(len(w))
		switch rng.IntN(4) {
		case 0:
			return w[:i] + w[i+1:]
		case 1:
			return w[:i] + w[i:i+1] + w[i:]
		case 2:
			if i+1 < len(w) {
				return w[:i] + w[i+1:i+2] + w[i:i+1] + w[i+2:]
			}
			return w
		default:
			return w[:i] + randWord(1) + w[i+1:]
		}
	}
	checked := 0
	for range 200000 {
		word := randWord(5 + rng.IntN(8))
		var title string
		if rng.IntN(2) == 0 {
			title = randWord(3) + " " + typo(typo(word)) + " " + randWord(4)
		} else {
			title = randWord(2+rng.IntN(10)) + " " + randWord(2+rng.IntN(10))
		}
		if rng.IntN(2) == 0 {
			word = strings.ToUpper(word)
		}
		if store.WordSimilarity(word, title) < 0.6 {
			continue
		}
		checked++
		q := trigramQuery(word)
		found := false
		for _, part := range strings.Split(q, " OR ") {
			if strings.Contains(strings.ToLower(title), strings.Trim(part, `"`)) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%q matches %q (%.2f) but shares no trigram from %s", word, title, store.WordSimilarity(word, title), q)
		}
	}
	if checked < 1000 {
		t.Fatalf("%s: only %d matching pairs checked", letters, checked)
	}
}
