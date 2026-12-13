// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// Summary is a change in a list.
type Summary struct {
	Number    int64
	Key       string
	Title     string
	Type      Type
	Risk      Risk
	Status    Status
	Planned   *Window
	UpdatedAt time.Time
}

// Filter narrows a list. Empty fields don't.
type Filter struct {
	Text     string // a number (C12, IT-C12) or words in the title
	Statuses []Status
	Type     Type
	Risk     Risk
	Approval ApprovalFilter
	Page     page.Request
}

// ApprovalFilter narrows a list to changes still wanting approval.
type ApprovalFilter string

const (
	// ApprovalNeeded is every change awaiting approval, and every emergency
	// change started that hasn't got it yet.
	ApprovalNeeded ApprovalFilter = "needed"
	// ApprovalMine is those the caller is listed on and can decide now.
	ApprovalMine ApprovalFilter = "mine"
)

// approvalRows selects a listed change's approvals, within its department.
const approvalRows = "SELECT 1 FROM change_approvals a WHERE a.change_id = c.id AND a.department_id = c.department_id"

const listKind = "changes"

type cursor struct {
	Number int64 `json:"n"`
}

var keyRe = regexp.MustCompile(`(?i)^(?:(?:[a-z0-9]+-)?c)?([0-9]{1,18})$`)

// List returns the department's changes, newest first. Text matches the
// number or the title only, never the plans.
func (s *Service) List(ctx context.Context, c Caller, f Filter) ([]Summary, string, error) {
	if !c.Perms.Has(rbac.ChangeRead) {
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
	where := []string{"c.department_id = " + arg(c.DepartmentID)}
	if len(f.Statuses) > 0 {
		marks := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			if !slices.Contains(statuses, st) {
				return nil, "", validate.FieldErrors{"status": "unknown status"}
			}
			marks[i] = arg(string(st))
		}
		where = append(where, "c.status IN ("+strings.Join(marks, ", ")+")")
	}
	if f.Type != "" && f.Type != Standard && f.Type != Normal && f.Type != Emergency {
		return nil, "", validate.FieldErrors{"type": "unknown type"}
	}
	if f.Risk != "" && !f.Risk.valid() {
		return nil, "", validate.FieldErrors{"risk": "unknown risk"}
	}
	if f.Type != "" {
		where = append(where, "c.type = "+arg(string(f.Type)))
	}
	if f.Risk != "" {
		where = append(where, "c.risk = "+arg(string(f.Risk)))
	}
	if text := strings.TrimSpace(f.Text); text != "" {
		match := "instr(casefold(c.title), casefold(" + arg(text) + ")) > 0"
		if m := keyRe.FindStringSubmatch(text); m != nil {
			n, err := strconv.ParseInt(m[1], 10, 64)
			if err == nil {
				match = "(" + match + " OR c.number = " + arg(n) + ")"
			}
		}
		where = append(where, match)
	}
	switch f.Approval {
	case "":
	case ApprovalNeeded:
		where = append(where, "(c.status = 'awaiting_approval' OR (c.type = 'emergency'"+
			" AND c.status IN ('in_progress', 'completed', 'failed', 'rolled_back')"+
			" AND (NOT EXISTS ("+approvalRows+")"+
			" OR EXISTS ("+approvalRows+" AND a.decision IS NOT 'approved'))))")
	case ApprovalMine:
		if !c.Perms.Has(rbac.ChangeApprove) {
			return []Summary{}, "", nil
		}
		where = append(where, "EXISTS ("+approvalRows+" AND a.decision IS NULL AND a.approver_id = "+arg(c.UserID)+")",
			"(c.status = 'awaiting_approval' OR (c.type = 'emergency' AND c.status IN ('completed', 'failed', 'rolled_back')))")
	default:
		return nil, "", validate.FieldErrors{"approval": "unknown approval filter"}
	}
	if f.Page.Cursor != "" {
		var at cursor
		if err := page.Decode(f.Page.Cursor, listKind, &at); err != nil {
			return nil, "", err
		}
		where = append(where, "c.number < "+arg(at.Number))
	}
	query := "SELECT c.number, d.ticket_prefix, c.title, c.type, c.risk, c.status," +
		" c.planned_start_at, c.planned_end_at, c.updated_at" +
		" FROM changes c JOIN departments d ON d.id = c.department_id" +
		" WHERE " + strings.Join(where, " AND ") +
		" ORDER BY c.number DESC LIMIT " + arg(limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list changes: %w", err)
	}
	defer rows.Close()
	out := []Summary{}
	for rows.Next() {
		var (
			x          Summary
			prefix     string
			start, end sql.NullTime
		)
		if err := rows.Scan(&x.Number, &prefix, &x.Title, &x.Type, &x.Risk, &x.Status, &start, &end, &x.UpdatedAt); err != nil {
			return nil, "", fmt.Errorf("scan change: %w", err)
		}
		x.Key = Key(prefix, x.Number)
		if start.Valid && end.Valid {
			x.Planned = &Window{Start: start.Time, End: end.Time}
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("list changes: %w", err)
	}
	out, next := page.Trim(out, limit, listKind, func(x Summary) any { return cursor{Number: x.Number} })
	return out, next, nil
}
