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
//   - every user value is a $n parameter; only fixed strings from this
//     file are ever concatenated into the SQL;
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
		b.where("td.status = ANY(" + b.arg(ss) + "::text[])")
	}
	if len(f.Priorities) > 0 {
		ps := make([]int16, len(f.Priorities))
		for i, p := range f.Priorities {
			ps[i] = priorityNum[p]
		}
		b.where("td.priority = ANY(" + b.arg(ps) + "::smallint[])")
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

	// rank is the relevance of the ticket's own text (title and
	// description); tickets matched only through a message rank 0.
	rank := "0::real"
	if text != "" {
		tsq := "websearch_to_tsquery('english', " + b.arg(text) + ")"
		b.where(s.textMatch(b, c, text, tsq))
		rank = "ts_rank(t.search_vector, " + tsq + ")"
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

	rows, err := s.db.Query(ctx, sql, b.args...)
	if err != nil {
		return nil, "", fmt.Errorf("search tickets: %w", err)
	}
	defer rows.Close()
	var (
		out   []Ticket
		ranks []float32
	)
	for rows.Next() {
		var (
			r ticketsdb.TicketDetail
			k float32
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
//   - title and description, weighted (websearch syntax: "phrases", OR, -not);
//   - any message the caller may see, so text that only appears in an
//     internal note never matches for a requester;
//   - typo-tolerant title matching (pg_trgm word similarity) for a single word;
//   - a ticket number, as IT-42 or 42.
func (s *Service) textMatch(b *sqlBuilder, c Caller, text, q string) string {
	conds := []string{
		"t.search_vector @@ " + q,
		"EXISTS (SELECT 1 FROM messages m WHERE m.ticket_id = td.id AND m.department_id = td.department_id" +
			" AND m.search_vector @@ " + q +
			" AND (" + b.arg(c.Perms.Has(rbac.TicketReadInternal)) + " OR m.visibility = 'public'))",
	}
	// Only for a single plain word: with several words, a fuzzy match on
	// one of them would let in titles the other words should rule out, and
	// it would undo a -exclusion or a quoted phrase.
	if !strings.ContainsAny(text, "\"- \t") {
		conds = append(conds, b.arg(text)+" <% td.title")
	}
	if m := ticketNumberRe.FindStringSubmatch(text); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			conds = append(conds, "td.number = "+b.arg(n))
		}
	}
	return "(" + strings.Join(conds, " OR ") + ")"
}

type sqlBuilder struct {
	args  []any
	conds []string
}

func (b *sqlBuilder) arg(v any) string {
	b.args = append(b.args, v)
	return "$" + strconv.Itoa(len(b.args))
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
	Priority int16     `json:"p,omitempty"`
	Rank     float32   `json:"r,omitempty"`
}

func encodeCursor(sort string, t Ticket, rank float32) string {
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
			r := b.arg(c.Rank) + "::real"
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
