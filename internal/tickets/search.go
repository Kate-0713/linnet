// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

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
//     only as quoted strings (parseFTS);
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
	b.where("td.department_id = " + b.arg(c.DepartmentID))
	if !c.Perms.Has(rbac.TicketRead) {
		b.where("td.requester_id = " + b.arg(c.UserID))
	}

	if len(f.Statuses) > 0 {
		ss := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			if !st.Valid() {
				return nil, "", validate.FieldErrors{"status": "unknown status " + string(st)}
			}
			ss[i] = string(st)
		}
		b.where("td.status IN (" + argList(b, ss) + ")")
	}
	if len(f.Priorities) > 0 {
		ps := make([]int64, len(f.Priorities))
		for i, p := range f.Priorities {
			ps[i] = priorityNum[p]
		}
		b.where("td.priority IN (" + argList(b, ps) + ")")
	}

	switch {
	case f.Unassigned:
		b.where("td.assignee_id IS NULL")
	case f.Assignee != nil:
		b.where("td.assignee_id = " + b.arg(*f.Assignee))
	case f.AssigneeName != "":
		// An unknown username simply matches nothing.
		b.where("td.assignee_id = (SELECT id FROM users WHERE lower(username) = lower(" + b.arg(f.AssigneeName) + "))")
	}
	switch {
	case f.Requester != nil:
		b.where("td.requester_id = " + b.arg(*f.Requester))
	case f.RequesterName != "":
		b.where("td.requester_id = (SELECT id FROM users WHERE lower(username) = lower(" + b.arg(f.RequesterName) + "))")
	}
	switch {
	case f.NoCategory:
		b.where("td.category_id IS NULL")
	case f.Category != nil:
		b.where("td.category_id = " + b.arg(*f.Category))
	case f.CategoryName != "":
		b.where("td.category_id IN (SELECT id FROM categories WHERE department_id = " + b.arg(c.DepartmentID) +
			" AND lower(name) = lower(" + b.arg(f.CategoryName) + "))")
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
	dateRange("td.created_at", f.Created)
	dateRange("td.updated_at", f.Updated)
	dateRange("td.due_at", f.DueOn)

	switch f.Due {
	case "", DueAny:
		if f.Due == DueAny {
			b.where("td.due_at IS NOT NULL")
		}
	case DueNone:
		b.where("td.due_at IS NULL")
	case DueOverdue:
		b.where("td.due_at < " + b.arg(now) + " AND td.status NOT IN ('resolved', 'closed')")
	case DueWeek:
		b.where("td.due_at >= " + b.arg(now) + " AND td.due_at < " + b.arg(now.Add(7*24*time.Hour)))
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
	// departments' text. This rank depends on the ticket alone.
	rank := "0.0" // not "0": ORDER BY 0 would mean a column number
	if text != "" {
		q := parseFTS(text)
		b.where(s.textMatch(b, c, text, q))
		if q.Match != "" {
			in := func(col string) string {
				return "EXISTS (SELECT 1 FROM tickets_fts WHERE tickets_fts MATCH " + b.arg(col+" : ("+q.Match+")") +
					" AND tickets_fts.rowid = t.rowid)"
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

	sql := "SELECT " + ticketDetailColumns + ", " + rank + " FROM ticket_details td JOIN tickets t ON t.id = td.id" +
		" WHERE " + strings.Join(b.conds, " AND ") +
		" ORDER BY " + strings.ReplaceAll(order.by, "{rank}", rank) +
		" LIMIT " + b.arg(limit+1)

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
			&r.TemplateID, &r.ScheduleID, &r.CatchUp, &k,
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
	return out, next, nil
}

// ticketDetailColumns matches the Scan order in List (and sqlc's GetTicket).
const ticketDetailColumns = "td.id, td.department_id, td.number, td.title, td.description_md, td.requester_id, " +
	"td.assignee_id, td.status, td.impact, td.urgency, td.priority, td.priority_overridden, td.due_at, " +
	"td.resolved_at, td.closed_at, td.created_at, td.updated_at, td.ticket_prefix, td.requester_username, " +
	"td.requester_display_name, td.assignee_username, td.assignee_display_name, td.category_id, td.category_name, " +
	"td.template_id, td.schedule_id, td.catch_up"

var ticketNumberRe = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9]{0,9}-)?([0-9]{1,18})$`)

// textMatch builds the full-text condition:
//
//   - title and description (websearch syntax: "phrases", OR, -not);
//   - any message the caller may see, so text that only appears in an
//     internal note never matches for a requester;
//   - typo-tolerant title matching (word similarity) for a single word;
//   - a ticket number, as IT-42 or 42.
func (s *Service) textMatch(b *sqlBuilder, c Caller, text string, q ftsQuery) string {
	var conds []string
	switch {
	case q.Match != "":
		m := b.arg(q.Match)
		conds = append(conds,
			"t.rowid IN (SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH "+m+")",
			"EXISTS (SELECT 1 FROM messages m WHERE m.ticket_id = td.id AND m.department_id = td.department_id"+
				" AND ("+b.arg(c.Perms.Has(rbac.TicketReadInternal))+" OR m.visibility = 'public')"+
				" AND m.rowid IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH "+m+"))")
	case q.Exclude != "":
		conds = append(conds, "t.rowid NOT IN (SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH "+b.arg(q.Exclude)+")")
	}
	// Only for a single plain word: with several words, a fuzzy match on
	// one of them would let in titles the other words should rule out, and
	// it would undo a -exclusion or a quoted phrase.
	if !strings.ContainsAny(text, "\"- \t") {
		conds = append(conds, "word_similarity("+b.arg(text)+", td.title) >= 0.6")
	}
	if m := ticketNumberRe.FindStringSubmatch(text); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			conds = append(conds, "td.number = "+b.arg(n))
		}
	}
	if len(conds) == 0 {
		return "0" // only stop words or punctuation: nothing to find
	}
	return "(" + strings.Join(conds, " OR ") + ")"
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
// by may contain {rank}, replaced with the relevance expression.
type sortOrder struct {
	by    string
	after func(b *sqlBuilder, cursor, sort, rank string) (string, error)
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
	bad := validate.FieldErrors{"cursor": "is invalid or from a different sort order"}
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
		by: "td.id DESC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			return "td.id < " + b.arg(c.ID), err
		},
	},
	SortOldest: {
		by: "td.id ASC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			return "td.id > " + b.arg(c.ID), err
		},
	},
	SortUpdated: {
		by: "td.updated_at DESC, td.id DESC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			return "(td.updated_at, td.id) < (" + b.arg(c.Updated) + ", " + b.arg(c.ID) + ")", err
		},
	},
	SortRelevance: {
		// Best match first; the rank is recomputed identically on each page,
		// so (rank, id) is a stable keyset while the text doesn't change.
		by: "{rank} DESC, td.id DESC",
		after: func(b *sqlBuilder, s, sort, rank string) (string, error) {
			c, err := decodeCursor(s, sort)
			r := b.arg(c.Rank)
			return "(" + rank + " < " + r + " OR (" + rank + " = " + r + " AND td.id < " + b.arg(c.ID) + "))", err
		},
	},
	SortPriority: {
		// Most urgent first; newest first within a priority.
		by: "td.priority ASC, td.id DESC",
		after: func(b *sqlBuilder, s, sort, _ string) (string, error) {
			c, err := decodeCursor(s, sort)
			p := b.arg(c.Priority)
			return "(td.priority > " + p + " OR (td.priority = " + p + " AND td.id < " + b.arg(c.ID) + "))", err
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
