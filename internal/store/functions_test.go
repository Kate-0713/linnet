// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// The scores match pg_trgm's word_similarity for one-word queries.
func TestWordSimilarity(t *testing.T) {
	for _, tc := range []struct {
		word, text string
		want       float64
	}{
		{"printr", "Printer jammed again", 5.0 / 7},
		{"printer", "Printer jammed again", 1},
		{"PRINTER", "printer", 1},
		{"pritner", "Printer jammed again", 4.0 / 8},
		{"vpn", "VPN drops every hour", 1},
		{"vpm", "VPN drops every hour", 2.0 / 4},
		{"just", "Made just now", 1},
		{"straße", "STRASSE sign", 1}, // ß folds to ss
		{"x", "", 0},
		{"", "anything", 0},
		{"!!", "anything", 0},
	} {
		if got := WordSimilarity(tc.word, tc.text); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("WordSimilarity(%q, %q) = %.3f, want %.3f", tc.word, tc.text, got, tc.want)
		}
	}
	if WordSimilarity("printr", "Printer") < 0.6 || WordSimilarity("pritner", "Printer") >= 0.6 {
		t.Error("the 0.6 threshold no longer separates a dropped letter from a transposition")
	}
}

func TestWordSimilaritySQL(t *testing.T) {
	db := rawDB(t)
	var got float64
	var null bool
	if err := db.QueryRowContext(ctx, `SELECT word_similarity('printr', 'Printer jammed'), word_similarity(NULL, 'x') IS NULL`).Scan(&got, &null); err != nil {
		t.Fatal(err)
	}
	if math.Abs(got-5.0/7) > 1e-9 || !null {
		t.Fatalf("word_similarity = %v, NULL in gives NULL: %v", got, null)
	}
}

// The fast path agrees with the straightforward one on random text,
// including mixed case, digits, punctuation and non-ASCII letters.
func TestWordSimilarityFastMatchesSlow(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	alphabet := []rune("abcdeprintABCDE019 .-_éßÉ")
	gen := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		return b.String()
	}
	for range 20000 {
		w, text := gen(1+rng.IntN(8)), gen(rng.IntN(40))
		if fast, slow := WordSimilarity(w, text), wordSimilaritySlow(w, text); math.Abs(fast-slow) > 1e-9 {
			t.Fatalf("WordSimilarity(%q, %q) = %v, reference says %v", w, text, fast, slow)
		}
	}
}

func BenchmarkWordSimilarity(b *testing.B) {
	for b.Loop() {
		WordSimilarity("printr", "Printer on floor 2 jammed again after the toner swap")
	}
}
