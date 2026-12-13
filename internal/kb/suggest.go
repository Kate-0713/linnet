// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package kb

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/ftsquery"
)

const (
	// MaxSuggestions is how many articles Suggest returns at most.
	MaxSuggestions  = 5
	maxSuggestWords = 10
)

// Suggestion is an article that may answer a ticket being written.
type Suggestion struct {
	ID    uuid.UUID
	Title string
}

// suggestTerms are the FTS5 queries for the words worth looking for. Unlike
// a search, any one of them is enough: a ticket title is a sentence.
func suggestTerms(text string) []string {
	var out []string
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		if len(w) < 3 {
			continue
		}
		// Parse drops stop words and quotes the rest.
		if m := ftsquery.Parse(w).Match; m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
		if len(out) == maxSuggestWords {
			break
		}
	}
	return out
}

// Suggest finds published articles for requesters that share words with
// text, those matching most in the title first. Everyone gets the same
// answer, editors included: it's what a requester is shown.
func (s *Service) Suggest(ctx context.Context, c Caller, text string) ([]Suggestion, error) {
	if c.Perms.Empty() {
		return nil, ErrNotFound
	}
	terms := suggestTerms(text)
	out := []Suggestion{}
	if len(terms) == 0 {
		return out, nil
	}
	args := []any{c.DepartmentID}
	arg := func(v string) string {
		args = append(args, v)
		return "?" + strconv.Itoa(len(args))
	}
	in := func(match string) string {
		return "(EXISTS (SELECT 1 FROM kb_revisions_fts WHERE kb_revisions_fts MATCH " + arg(match) +
			" AND kb_revisions_fts.rowid = r.rowid))"
	}
	score := make([]string, len(terms))
	for i, t := range terms {
		score[i] = "2 * " + in("title : ("+t+")") + " + " + in("body_md : ("+t+")")
	}
	query := "SELECT id, title FROM (SELECT a.id, r.title, " + strings.Join(score, " + ") + " AS score" +
		" FROM kb_articles a JOIN kb_revisions r ON r.id = a.current_revision_id" +
		" WHERE a.department_id = ?1 AND a.archived_at IS NULL AND a.visibility = 'requesters')" +
		" WHERE score > 0 ORDER BY score DESC, title, id LIMIT " + strconv.Itoa(MaxSuggestions)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("suggest articles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var x Suggestion
		if err := rows.Scan(&x.ID, &x.Title); err != nil {
			return nil, fmt.Errorf("scan suggestion: %w", err)
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("suggest articles: %w", err)
	}
	return out, nil
}
