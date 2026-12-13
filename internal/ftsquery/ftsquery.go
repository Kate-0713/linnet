// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ftsquery turns search text into SQLite FTS5 queries (ADR 9).
package ftsquery

import (
	"strings"
	"unicode"
)

// Query is free text translated for SQLite FTS5, keeping the syntax of
// Postgres's websearch_to_tsquery (ADR 9): words must all match, "quoted
// text" is a phrase, OR between two terms means either, and a leading -
// excludes a word or phrase.
//
// Every term goes to FTS5 as a quoted string with its quotes doubled, so
// nothing a user types is read as FTS5 syntax (column filters, NEAR, *
// prefixes, bare operators). The only operators in the output are the AND,
// OR and NOT this code writes.
type Query struct {
	// Match is the FTS5 query, or "" if no group has a word to look for.
	Match string
	// Exclude is set when the text has only exclusions ("-toner"). FTS5
	// can't express a bare NOT, so the caller matches tickets whose text
	// doesn't match Exclude instead.
	Exclude string
}

// Parse translates text. Groups are separated by OR and joined with OR;
// within a group, words are ANDed and exclusions attached with NOT. FTS5
// gives NOT, AND and OR the same precedence order as tsquery (NOT binds
// tightest, then AND, then OR), so "a b OR c" means (a AND b) OR c on both.
//
// Two differences from Postgres, both at the edges: a group made only of
// exclusions next to other groups ("printer OR -toner") is dropped rather
// than matching everything without the word; and a query made only of
// exclusions excludes by the ticket's own text, not its messages.
func Parse(text string) Query {
	type group struct{ pos, neg []string }
	groups := []group{{}}
	pendingOr := false
	for _, tok := range ftsTokens(text) {
		if tok.or {
			// OR between two terms starts a new group; a leading,
			// trailing or doubled OR is ignored, as in websearch syntax.
			if len(groups[len(groups)-1].pos)+len(groups[len(groups)-1].neg) > 0 {
				pendingOr = true
			}
			continue
		}
		if pendingOr {
			groups = append(groups, group{})
			pendingOr = false
		}
		g := &groups[len(groups)-1]
		if tok.neg {
			g.neg = append(g.neg, tok.term)
		} else {
			g.pos = append(g.pos, tok.term)
		}
	}

	var ors, negOnly []string
	for _, g := range groups {
		if len(g.pos) == 0 {
			negOnly = append(negOnly, g.neg...)
			continue
		}
		q := strings.Join(g.pos, " AND ")
		if len(g.neg) > 0 {
			q = "(" + q + ") NOT " + strings.Join(g.neg, " NOT ")
		}
		ors = append(ors, "("+q+")")
	}
	if len(ors) > 0 {
		return Query{Match: strings.Join(ors, " OR ")}
	}
	if len(negOnly) > 0 {
		return Query{Exclude: strings.Join(negOnly, " OR ")}
	}
	return Query{}
}

type ftsToken struct {
	term string // a quoted FTS5 string
	neg  bool
	or   bool
}

// ftsTokens splits text into quoted phrases, words and OR. Stop words and
// words with no letters or digits are dropped, as to_tsvector drops them;
// a phrase keeps its stop words, since FTS5 matches phrases word for word.
func ftsTokens(text string) []ftsToken {
	var out []ftsToken
	r := []rune(text)
	for i := 0; i < len(r); {
		if unicode.IsSpace(r[i]) {
			i++
			continue
		}
		neg := false
		if r[i] == '-' && i+1 < len(r) && !unicode.IsSpace(r[i+1]) {
			neg = true
			i++
		}
		if r[i] == '"' {
			end := i + 1
			for end < len(r) && r[end] != '"' {
				end++
			}
			phrase := string(r[i+1 : min(end, len(r))])
			i = end + 1
			if hasWordRune(phrase) {
				out = append(out, ftsToken{term: quoteFTS(phrase), neg: neg})
			}
			continue
		}
		end := i
		for end < len(r) && !unicode.IsSpace(r[end]) && r[end] != '"' {
			end++
		}
		word := string(r[i:end])
		i = end
		switch {
		case !neg && strings.EqualFold(word, "or"):
			out = append(out, ftsToken{or: true})
		case !hasWordRune(word) || stopWords[strings.ToLower(word)]:
		default:
			out = append(out, ftsToken{term: quoteFTS(word), neg: neg})
		}
	}
	return out
}

func quoteFTS(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func hasWordRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

// stopWords is the Snowball English list Postgres's english configuration
// uses, so "the printer is broken" needs only "printer" and "broken".
var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`i me my myself we our ours ourselves you your yours yourself
		yourselves he him his himself she her hers herself it its itself they them their theirs
		themselves what which who whom this that these those am is are was were be been being have
		has had having do does did doing a an the and but if or because as until while of at by for
		with about against between into through during before after above below to from up down in
		out on off over under again further then once here there when where why how all any both
		each few more most other some such no nor not only own same so than too very s t can will
		just don should now`) {
		m[w] = true
	}
	return m
}()
