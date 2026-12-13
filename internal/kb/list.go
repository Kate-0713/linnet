// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package kb

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/ftsquery"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
)

// Summary is an article in a list.
type Summary struct {
	ID           uuid.UUID
	Slug         string // empty until first published
	Title        string // the latest for editors, the published for readers
	Visibility   Visibility
	CategoryID   uuid.NullUUID
	CategoryName string
	PublishedAt  *time.Time
	// For editors only.
	Draft    bool // never published, or changed since
	Archived bool
}

// Filter narrows a list.
type Filter struct {
	Text     string // search words, as for tickets
	Category *uuid.UUID
	Archived bool // editors: the archive instead of the rest
	Page     page.Request
}

const listKind = "kb"

type cursor struct {
	Rank  int       `json:"r"`
	Title string    `json:"t"`
	ID    uuid.UUID `json:"i"`
}

// List finds articles the caller may see, by title, or best match first
// when there is search text.
//
// As in the ticket list, user values are only ever parameters, and scope
// and visibility are applied before any filter. Readers are matched
// against the published revision only, so text in a draft never matches.
// The rank isn't bm25(), whose weights come from every department's text.
func (s *Service) List(ctx context.Context, c Caller, f Filter) ([]Summary, string, error) {
	if c.Perms.Empty() {
		return nil, "", ErrNotFound
	}
	limit := f.Page.Limit
	if limit <= 0 {
		limit = page.DefaultLimit
	}
	limit = min(limit, page.MaxLimit)

	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return "?" + strconv.Itoa(len(args))
	}
	// shown is the revision whose title the caller sees.
	shown := "a.current_revision_id"
	if c.editor() {
		shown = "(SELECT x.id FROM kb_revisions x WHERE x.article_id = a.id ORDER BY x.number DESC LIMIT 1)"
	}
	where := []string{"a.department_id = " + arg(c.DepartmentID)}
	switch {
	case c.editor() && f.Archived:
		where = append(where, "a.archived_at IS NOT NULL")
	case c.editor():
		where = append(where, "a.archived_at IS NULL")
	default:
		where = append(where, "a.archived_at IS NULL", "a.current_revision_id IS NOT NULL")
		if !c.Perms.Has(rbac.KBReadInternal) {
			where = append(where, "a.visibility = 'requesters'")
		}
	}
	if f.Category != nil {
		where = append(where, "a.category_id = "+arg(*f.Category))
	}

	rank := "0"
	if text := strings.TrimSpace(f.Text); text != "" {
		q := ftsquery.Parse(text)
		// An editor finds an article by its draft or by what's published.
		ids := "(r.rowid, (SELECT p.rowid FROM kb_revisions p WHERE p.id = a.current_revision_id))"
		in := func(match string) string {
			return "EXISTS (SELECT 1 FROM kb_revisions_fts WHERE kb_revisions_fts MATCH " + arg(match) +
				" AND kb_revisions_fts.rowid IN " + ids + ")"
		}
		var any []string
		switch {
		case q.Match != "":
			any = append(any, in(q.Match))
			rank = "(2 * " + in("title : ("+q.Match+")") + " + " + in("body_md : ("+q.Match+")") + ")"
		case q.Exclude != "":
			any = append(any, "NOT "+in(q.Exclude))
		}
		// Typo-tolerant title match, for a single plain word.
		if !strings.ContainsAny(text, "\"- \t") {
			any = append(any, "word_similarity("+arg(text)+", r.title) >= 0.6")
		}
		if len(any) == 0 {
			any = []string{"0"} // only stop words or punctuation
		}
		where = append(where, "("+strings.Join(any, " OR ")+")")
	}

	inner := "SELECT a.id, a.slug, r.title, a.visibility, a.category_id, c.name AS category_name, a.published_at," +
		" (a.current_revision_id IS NOT r.id) AS draft, (a.archived_at IS NOT NULL) AS archived," +
		" " + rank + " AS rank, casefold(r.title) AS sort_title" +
		" FROM kb_articles a" +
		" JOIN kb_revisions r ON r.id = " + shown +
		" LEFT JOIN categories c ON c.id = a.category_id" +
		" WHERE " + strings.Join(where, " AND ")
	query := "SELECT * FROM (" + inner + ") k"
	if f.Page.Cursor != "" {
		var at cursor
		if err := page.Decode(f.Page.Cursor, listKind, &at); err != nil {
			return nil, "", err
		}
		r, t, id := arg(at.Rank), arg(at.Title), arg(at.ID)
		query += " WHERE k.rank < " + r + " OR (k.rank = " + r +
			" AND (k.sort_title > " + t + " OR (k.sort_title = " + t + " AND k.id > " + id + ")))"
	}
	query += " ORDER BY k.rank DESC, k.sort_title, k.id LIMIT " + arg(limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list articles: %w", err)
	}
	defer rows.Close()
	type row struct {
		Summary
		key cursor
	}
	var found []row
	for rows.Next() {
		var (
			x         row
			category  sql.NullString
			published sql.NullString
			slug      sql.NullString
		)
		if err := rows.Scan(&x.ID, &slug, &x.Title, &x.Visibility, &x.CategoryID, &category, &published,
			&x.Draft, &x.Archived, &x.key.Rank, &x.key.Title); err != nil {
			return nil, "", fmt.Errorf("scan article: %w", err)
		}
		x.Slug, x.CategoryName = slug.String, category.String
		if published.Valid {
			at, err := time.Parse(time.RFC3339Nano, published.String)
			if err != nil {
				return nil, "", fmt.Errorf("published_at: %w", err)
			}
			x.PublishedAt = &at
		}
		if !c.editor() {
			x.Draft = false
		}
		x.key.ID = x.ID
		found = append(found, x)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("list articles: %w", err)
	}
	found, next := page.Trim(found, limit, listKind, func(x row) any { return x.key })
	out := make([]Summary, len(found))
	for i, x := range found {
		out[i] = x.Summary
	}
	return out, next, nil
}
