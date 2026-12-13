// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/ftsquery"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// List finds tickets matching f, one page at a time, and returns the
// cursor for the next page ("" at the end).
//
// The SQL is built here rather than by sqlc because filters and sort
// orders combine freely. Two rules keep it safe:
//
//   - every user value is a ?n parameter; only fixed strings from this
//     file are ever concatenated into the SQL, and free text reaches FTS5
//     only as quoted strings (ftsquery.Parse);
//   - department scoping, the requester restriction and internal-note
//     filtering are added unconditionally, before any user filter.
func (s *Service) List(ctx context.Context, c Caller, f Filter) ([]Ticket, string, error) {
	limit := min(max(f.Limit, 1), MaxPageSize)
	text := strings.TrimSpace(f.Text)
	sort := f.Sort
	switch {
	case sort == "" && text != "":
		sort = SortRelevance
	case sort == "":
		sort = SortNewest
	case sort == SortRelevance && text == "":
		return nil, "", validate.FieldErrors{"sort": "relevance needs search text"}
	}
	order, ok := sortOrders[sort]
	if !ok {
		return nil, "", validate.FieldErrors{"sort": "must be newest, oldest, updated, priority or relevance"}
	}

	b := &sqlBuilder{}
	// Scope first: nothing below can widen it.
	b.where("t.department_id = " + b.arg(c.DepartmentID))
	if !c.Perms.Has(rbac.TicketRead) {
		b.where("t.requester_id = " + b.arg(c.UserID))
	}

	if len(f.Statuses) > 0 {
		ss := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			if !st.Valid() {
				return nil, "", validate.FieldErrors{"status": "unknown status " + string(st)}
			}
			ss[i] = string(st)
		}
		b.where("t.status IN (" + argList(b, ss) + ")")
	}
	if len(f.Priorities) > 0 {
		ps := make([]int64, len(f.Priorities))
		for i, p := range f.Priorities {
			ps[i] = priorityNum[p]
		}
		b.where("t.priority IN (" + argList(b, ps) + ")")
	}

	switch {
	case f.Unassigned:
		b.where("t.assignee_id IS NULL")
	case f.Assignee != nil:
		b.where("t.assignee_id = " + b.arg(*f.Assignee))
	case f.AssigneeName != "":
		// An unknown username simply matches nothing.
		b.where("t.assignee_id = (SELECT id FROM users WHERE lower(username) = lower(" + b.arg(f.AssigneeName) + "))")
	}
	switch {
	case f.Requester != nil:
		b.where("t.requester_id = " + b.arg(*f.Requester))
	case f.RequesterName != "":
		b.where("t.requester_id = (SELECT id FROM users WHERE lower(username) = lower(" + b.arg(f.RequesterName) + "))")
	}
	switch {
	case f.NoCategory:
		b.where("t.category_id IS NULL")
	case f.Category != nil:
		b.where("t.category_id = " + b.arg(*f.Category))
	case f.CategoryName != "":
		b.where("t.category_id IN (SELECT id FROM categories WHERE department_id = " + b.arg(c.DepartmentID) +
			" AND lower(name) = lower(" + b.arg(f.CategoryName) + "))")
	}

	if len(f.Tags) > 0 || f.NoTags {
		// Staff-only: a requester filtering their own tickets by tag would
		// learn which tags they carry.
		if !c.canSeeTags() {
			return nil, "", validate.FieldErrors{"q": "tag: is only available to staff"}
		}
		dept := b.arg(c.DepartmentID)
		for _, names := range f.Tags {
			b.where("t.id IN (SELECT tt.ticket_id FROM ticket_tags tt JOIN tags g ON g.id = tt.tag_id" +
				" WHERE tt.department_id = " + dept + " AND casefold(g.name) IN (" + casefoldArgs(b, names) + "))")
		}
		if f.NoTags {
			b.where("t.id NOT IN (SELECT ticket_id FROM ticket_tags WHERE department_id = " + dept + ")")
		}
	}

	// SLA filters read the sla package's timers table: a read-only join,
	// like the view the list uses.
	switch f.SLA {
	case "":
	case SLABreached, SLAAtRisk:
		if !c.canSeeTags() { // SLA clocks are staff-only, like tags
			return nil, "", validate.FieldErrors{"q": "sla: is only available to staff"}
		}
		cond := "st.breached_at IS NOT NULL"
		if f.SLA == SLAAtRisk {
			cond = "st.warned_at IS NOT NULL AND st.breached_at IS NULL AND st.resumed_at IS NOT NULL"
		}
		b.where("t.id IN (SELECT st.ticket_id FROM sla_timers st WHERE st.department_id = " + b.arg(c.DepartmentID) + " AND " + cond + ")")
	default:
		return nil, "", validate.FieldErrors{"q": "sla: must be breached or at_risk"}
	}

	now := s.now()
	loc, err := s.location(ctx)
	if err != nil {
		return nil, "", err
	}
	dateRange := func(col string, r *DateRange) {
		if r == nil {
			return
		}
		from, to := r.bounds(now, loc)
		if from != nil {
			b.where(col + " >= " + b.arg(*from))
		}
		if to != nil {
			b.where(col + " < " + b.arg(*to))
		}
	}
	dateRange("t.created_at", f.Created)
	dateRange("t.updated_at", f.Updated)
	dateRange("t.due_at", f.DueOn)

	switch f.Due {
	case "", DueAny:
		if f.Due == DueAny {
			b.where("t.due_at IS NOT NULL")
		}
	case DueNone:
		b.where("t.due_at IS NULL")
	case DueOverdue:
		b.where("t.due_at < " + b.arg(now) + " AND t.status NOT IN ('resolved', 'closed')")
	case DueWeek:
		b.where("t.due_at >= " + b.arg(now) + " AND t.due_at < " + b.arg(now.Add(7*24*time.Hour)))
	default:
		return nil, "", validate.FieldErrors{"due": "must be overdue, week, none or any"}
	}

	// rank is the relevance of the ticket's own text: 3 when both title and
	// description match, 2 for the title alone, 1 for the description, 0
	// for a match only through a message, a number or a fuzzy title.
	//
	// Not bm25(): its term weights come from the whole index, every
	// department's tickets included, and the rank decides the order and
	// travels in the cursor, so it would leak something about other
	// departments' text. This rank depends on the ticket alone. Each part
	// is a set built once per query, not a search per row.
	rank := "0.0" // not "0": ORDER BY 0 would mean a column number
	if text != "" {
		q := ftsquery.Parse(text)
		b.where(s.textMatch(b, c, text, q))
		if q.Match != "" && sort == SortRelevance { // other sorts never read it
			in := func(col string) string {
				return "(t.rowid IN (SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH " + b.arg(col+" : ("+q.Match+")") + "))"
			}
			rank = "(2 * " + in("title") + " + " + in("description_md") + ")"
		}
	}

	if f.Cursor != "" {
		cond, err := order.after(b, f.Cursor, sort, rank)
		if err != nil {
			return nil, "", err
		}
		b.where(cond)
	}

	// Filter, rank and page on the tickets table alone, then fetch the
	// page's rows from the view: building view rows (with their joins) for
	// every match before sorting is what made a common word slow.
	inner := "SELECT t.id, " + rank + " AS relevance FROM tickets t" +
		" WHERE " + strings.Join(b.conds, " AND ") +
		" ORDER BY " + order.orderBy("t", "relevance") +
		" LIMIT " + b.arg(limit+1)
	sql := "SELECT " + ticketDetailColumns + ", k.relevance FROM (" + inner + ") k" +
		" JOIN ticket_details td ON td.id = k.id" +
		" ORDER BY " + order.orderBy("td", "k.relevance")

	rows, err := s.db.QueryContext(ctx, sql, b.args...)
	if err != nil {
		return nil, "", fmt.Errorf("search tickets: %w", err)
	}
	defer rows.Close()
	var (
		out   []Ticket
		ranks []float64
	)
	for rows.Next() {
		var (
			r ticketsdb.TicketDetail
			k float64
		)
		if err := rows.Scan(
			&r.ID, &r.DepartmentID, &r.Number, &r.Title, &r.DescriptionMd, &r.RequesterID, &r.AssigneeID,
			&r.Status, &r.Impact, &r.Urgency, &r.Priority, &r.PriorityOverridden, &r.DueAt, &r.ResolvedAt,
			&r.ClosedAt, &r.CreatedAt, &r.UpdatedAt, &r.TicketPrefix, &r.RequesterUsername,
			&r.RequesterDisplayName, &r.AssigneeUsername, &r.AssigneeDisplayName, &r.CategoryID, &r.CategoryName,
			&r.TemplateID, &r.ScheduleID, &r.CatchUp, &r.Version, &k,
		); err != nil {
			return nil, "", fmt.Errorf("scan ticket: %w", err)
		}
		out = append(out, toTicket(r))
		ranks = append(ranks, k)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("search tickets: %w", err)
	}

	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(sort, out[limit-1], ranks[limit-1])
	}
	if c.canSeeTags() {
		if err := s.loadInternal(ctx, s.q, c.DepartmentID, out); err != nil {
			return nil, "", err
		}
	}
	return out, next, nil
}

// ticketDetailColumns matches the Scan order in List (and sqlc's GetTicket).
const ticketDetailColumns = "td.id, td.department_id, td.number, td.title, td.description_md, td.requester_id, " +
	"td.assignee_id, td.status, td.impact, td.urgency, td.priority, td.priority_overridden, td.due_at, " +
	"td.resolved_at, td.closed_at, td.created_at, td.updated_at, td.ticket_prefix, td.requester_username, " +
	"td.requester_display_name, td.assignee_username, td.assignee_display_name, td.category_id, td.category_name, " +
	"td.template_id, td.schedule_id, td.catch_up, td.version"

var ticketNumberRe = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9]{0,9}-)?([0-9]{1,18})$`)

// textMatch builds the full-text condition. A ticket matches through any
// of:
//
//   - its title and description (websearch syntax: "phrases", OR, -not);
//   - a message the caller may see, so text that only appears in an
//     internal note never matches for a requester;
//   - a typo-tolerant title match (word similarity) for a single word;
//   - its number, as IT-42 or 42.
//
// Each source yields a set of ticket rowids, built once; the condition is
// membership in their union, not a search per row.
func (s *Service) textMatch(b *sqlBuilder, c Caller, text string, q ftsquery.Query) string {
	dept := b.arg(c.DepartmentID)
	var sets, conds []string
	switch {
	case q.Match != "":
		m := b.arg(q.Match)
		sets = append(sets,
			"SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH "+m,
			"SELECT mt.rowid FROM messages m JOIN tickets mt ON mt.id = m.ticket_id"+
				" WHERE m.department_id = "+dept+
				" AND ("+b.arg(c.Perms.Has(rbac.TicketReadInternal))+" OR m.visibility = 'public')"+
				" AND m.rowid IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH "+m+")")
	case q.Exclude != "":
		conds = append(conds, "t.rowid NOT IN (SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH "+b.arg(q.Exclude)+")")
	}
	// Only for a single plain word: with several words, a fuzzy match on
	// one of them would let in titles the other words should rule out, and
	// it would undo a -exclusion or a quoted phrase.
	if !strings.ContainsAny(text, "\"- \t") {
		fuzzy := "SELECT ft.rowid FROM tickets ft WHERE ft.department_id = " + dept +
			" AND word_similarity(" + b.arg(text) + ", ft.title) >= 0.6"
		if tq := trigramQuery(text); tq != "" {
			fuzzy += " AND ft.rowid IN (SELECT rowid FROM tickets_title_trgm WHERE tickets_title_trgm MATCH " + b.arg(tq) + ")"
		}
		sets = append(sets, fuzzy)
	}
	if m := ticketNumberRe.FindStringSubmatch(text); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			sets = append(sets, "SELECT rowid FROM tickets WHERE department_id = "+dept+" AND number = "+b.arg(n))
		}
	}
	if len(sets) > 0 {
		conds = append(conds, "t.rowid IN ("+strings.Join(sets, " UNION ")+")")
	}
	if len(conds) == 0 {
		return "0" // only stop words or punctuation: nothing to find
	}
	return "(" + strings.Join(conds, " OR ") + ")"
}

// trigramQuery narrows the fuzzy title match to titles sharing at least
// one of the word's inner trigrams, through the trigram index. It returns
// "" when that could drop a real match, and the caller scans the
// department's titles instead.
//
// word_similarity counts the word's distinct trigrams, including the three
// padded ones at its edges ("  p", " pr", "nt " for "print"), which the
// index can't look up. A match needs at least 0.6 of them. With three or
// more distinct inner trigrams there are six or more in all, so a match
// needs at least four, one of them inner. With fewer it can match through
// the padded ones alone: "prnt" against "print", or "gkgkg", whose inner
// trigrams repeat. The proof also needs the index and word_similarity to
// fold letters alike, which holds for ASCII letters and digits; anything
// else is scanned. TestTrigramPrefilterNeverDropsAMatch checks the claim.
func trigramQuery(word string) string {
	for i := 0; i < len(word); i++ {
		if !isASCIIAlnum(word[i]) {
			return ""
		}
	}
	w := strings.ToLower(word)
	var parts []string
	for i := 0; i+3 <= len(w); i++ {
		if p := `"` + w[i:i+3] + `"`; !slices.Contains(parts, p) {
			parts = append(parts, p)
		}
	}
	if len(parts) < 3 {
		return ""
	}
	return strings.Join(parts, " OR ")
}

func isASCIIAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

type sqlBuilder struct {
	args  []any
	conds []string
}

// arg adds a parameter and returns its placeholder. Placeholders are
// numbered (?3), so one can appear several times and in any order.
func (b *sqlBuilder) arg(v any) string {
	b.args = append(b.args, v)
	return "?" + strconv.Itoa(len(b.args))
}

// argList adds one parameter per element, for IN (...).
func argList[T any](b *sqlBuilder, vs []T) string {
	ps := make([]string, len(vs))
	for i, v := range vs {
		ps[i] = b.arg(v)
	}
	return strings.Join(ps, ", ")
}

func (b *sqlBuilder) where(cond string) { b.conds = append(b.conds, cond) }

// Keyset pagination: the cursor carries the last row's sort key and ID, so
// pages stay stable while tickets are added or updated.
// by names columns as t.x and the relevance as {rank}; orderBy renders it
// for a table alias and a relevance column.
type sortOrder struct {
	by    string
	after func(b *sqlBuilder, cursor, sort, rank string) (string, error)
}

func (o sortOrder) orderBy(table, rank string) string {
	return strings.NewReplacer("t.", table+".", "{rank}", rank).Replace(o.by)
}

type cursor struct {
	Sort     string    `json:"s"`
	ID       uuid.UUID `json:"id"`
	Updated  time.Time `json:"u,omitzero"`
	Priority int64     `json:"p,omitempty"`
	Rank     float64   `json:"r,omitempty"`
}

func encodeCursor(sort string, t Ticket, rank float64) string {
	c := cursor{Sort: sort, ID: t.ID}
	switch sort {
	case SortUpdated:
		c.Updated = t.UpdatedAt
	case SortPriority:
		c.Priority = priorityNum[t.Priority]
	case SortRelevance:
		c.Rank = rank
	}
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(s, sort string) (cursor, error) {
	bad := fmt.Errorf("%w: it's from a different sort order or list", page.ErrCursor)
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) > 512 {
		return cursor{}, bad
	}
	var c cursor
	if json.Unmarshal(raw, &c) != nil || c.Sort != sort || c.ID == uuid.Nil {
		return cursor{}, bad
	}
	return c, nil
}

var sortOrders = map[string]sortOrder{
	SortNewest: {
		by: "t.id DESC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			return "t.id < " + b.arg(c.ID), err
		},
	},
	SortOldest: {
		by: "t.id ASC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			return "t.id > " + b.arg(c.ID), err
		},
	},
	SortUpdated: {
		by: "t.updated_at DESC, t.id DESC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			return "(t.updated_at, t.id) < (" + b.arg(c.Updated) + ", " + b.arg(c.ID) + ")", err
		},
	},
	SortRelevance: {
		// Best match first; the rank is recomputed identically on each page,
		// so (rank, id) is a stable keyset while the text doesn't change.
		by: "{rank} DESC, t.id DESC",
		after: func(b *sqlBuilder, s, sort, rank string) (string, error) {
			c, err := decodeCursor(s, sort)
			r := b.arg(c.Rank)
			return "(" + rank + " < " + r + " OR (" + rank + " = " + r + " AND t.id < " + b.arg(c.ID) + "))", err
		},
	},
	SortPriority: {
		// Most urgent first; newest first within a priority.
		by: "t.priority ASC, t.id DESC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			p := b.arg(c.Priority)
			return "(t.priority > " + p + " OR (t.priority = " + p + " AND t.id < " + b.arg(c.ID) + "))", err
		},
	},
}

// SetTimezone sets where the instance timezone comes from (settings in
// production). Without it, days are UTC.
func (s *Service) SetTimezone(f func(context.Context) (*time.Location, error)) { s.tz = f }

func (s *Service) location(ctx context.Context) (*time.Location, error) {
	if s.tz == nil {
		return time.UTC, nil
	}
	loc, err := s.tz(ctx)
	if err != nil {
		return nil, fmt.Errorf("instance timezone: %w", err)
	}
	return loc, nil
}

// casefoldArgs is a parameter list with each value case-folded in SQL,
// as tag names are compared (Unicode-aware, unlike lower()).
func casefoldArgs(b *sqlBuilder, vs []string) string {
	ps := make([]string, len(vs))
	for i, v := range vs {
		ps[i] = "casefold(" + b.arg(v) + ")"
	}
	return strings.Join(ps, ", ")
}
