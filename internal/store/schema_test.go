// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
)

var ctx = context.Background()

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func mustExec(t *testing.T, db *store.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

type column struct{ table, name, typ, sql string }

// schemaColumns lists every column of every table, with its table's DDL.
func schemaColumns(t *testing.T, db *store.DB) []column {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
		SELECT m.name, c.name, c.type, m.sql
		FROM sqlite_schema m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND m.name <> 'goose_db_version'
		ORDER BY m.name, c.cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.table, &c.name, &c.typ, &c.sql); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}

// The conventions in the baseline's header, checked over the whole schema
// so a later migration can't quietly break them.
func TestSchemaConventions(t *testing.T) {
	db := storetest.New(t)
	cols := schemaColumns(t, db)
	tables := map[string]string{}
	for _, c := range cols {
		tables[c.table] = c.sql
	}

	t.Run("every table is STRICT", func(t *testing.T) {
		rows, err := db.QueryContext(ctx, `SELECT name, strict FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var strict bool
			if err := rows.Scan(&name, &strict); err != nil {
				t.Fatal(err)
			}
			if !strict {
				t.Errorf("%s is not STRICT", name)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("timestamps are checked TEXT", func(t *testing.T) {
		for _, c := range cols {
			if !store.IsTimeColumn(c.name) {
				continue
			}
			check := fmt.Sprintf("CHECK (%s GLOB '????-??-??T??:??:??.??????Z')", c.name)
			if c.typ != "TEXT" || !strings.Contains(c.sql, check) {
				t.Errorf("%s.%s: want TEXT with %s", c.table, c.name, check)
			}
		}
	})

	t.Run("IDs are checked TEXT", func(t *testing.T) {
		for _, c := range cols {
			if c.name != "id" || c.table == "instance_settings" {
				continue
			}
			if c.typ != "TEXT" || !strings.Contains(c.sql, "CHECK (length(id) = 36)") {
				t.Errorf("%s.id: want TEXT with CHECK (length(id) = 36)", c.table)
			}
		}
	})

	t.Run("updated_at has a trigger", func(t *testing.T) {
		for _, c := range cols {
			if c.name != "updated_at" {
				continue
			}
			var n int
			name := c.table + "_set_updated_at"
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'trigger' AND name = ? AND tbl_name = ?`, name, c.table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("%s has updated_at but no %s trigger", c.table, name)
			}
		}
	})

	if len(tables) != 24 {
		t.Errorf("%d tables, want 24", len(tables))
	}
}

// Fixtures ---------------------------------------------------------------------

type fixture struct {
	db                      *store.DB
	user, dept, otherDept   uuid.UUID
	ticket, otherDeptTicket uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: storetest.New(t), user: newID(), dept: newID(), otherDept: newID()}
	mustExec(t, f.db, `INSERT INTO users (id, username, display_name) VALUES (?, 'kate', 'Kate')`, f.user)
	mustExec(t, f.db, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'Facilities', 'facilities', 'FAC')`, f.dept, f.otherDept)
	f.ticket = f.newTicket(t, f.dept, 1)
	f.otherDeptTicket = f.newTicket(t, f.otherDept, 1)
	return f
}

func (f *fixture) newTicket(t *testing.T, dept uuid.UUID, number int) uuid.UUID {
	t.Helper()
	id := newID()
	mustExec(t, f.db, `INSERT INTO tickets (id, department_id, number, title, requester_id, priority) VALUES (?, ?, ?, 'Printer', ?, 3)`, id, dept, number, f.user)
	return id
}

func (f *fixture) exec(q string, args ...any) error {
	_, err := f.db.ExecContext(ctx, q, args...)
	return err
}

func wantConstraint(t *testing.T, err error, want store.Constraint, what string) {
	t.Helper()
	if got := store.ConstraintOf(err); got != want {
		t.Errorf("%s: got %v (kind %d), want constraint kind %d", what, err, got, want)
	}
}

// Security-relevant constraints --------------------------------------------------

func TestAuditLogIsAppendOnly(t *testing.T) {
	f := newFixture(t)
	id := newID()
	if err := f.exec(`INSERT INTO audit_log (id, actor_id, action, details) VALUES (?, ?, 'user.create', '{"a":1}')`, id, f.user); err != nil {
		t.Fatal(err)
	}
	wantConstraint(t, f.exec(`UPDATE audit_log SET action = 'user.delete' WHERE id = ?`, id), store.Trigger, "update")
	wantConstraint(t, f.exec(`DELETE FROM audit_log WHERE id = ?`, id), store.Trigger, "delete")
	wantConstraint(t, f.exec(`DELETE FROM audit_log`), store.Trigger, "delete all")
	var n int
	if err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.create'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows = %d, %v", n, err)
	}
}

func TestTicketEventsCannotBeUpdated(t *testing.T) {
	f := newFixture(t)
	id := newID()
	if err := f.exec(`INSERT INTO ticket_events (id, ticket_id, department_id, type, visibility) VALUES (?, ?, ?, 'created', 'public')`, id, f.ticket, f.dept); err != nil {
		t.Fatal(err)
	}
	wantConstraint(t, f.exec(`UPDATE ticket_events SET visibility = 'internal' WHERE id = ?`, id), store.Trigger, "update")
}

// Composite foreign keys keep every ticket-owned row in its ticket's
// department, so no write path can attach data to another department's
// ticket.
func TestDepartmentScopedForeignKeys(t *testing.T) {
	f := newFixture(t)
	msg := newID()
	if err := f.exec(`INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES (?, ?, ?, ?, 'hi', 'public')`, msg, f.ticket, f.dept, f.user); err != nil {
		t.Fatal(err)
	}
	cat := newID()
	if err := f.exec(`INSERT INTO categories (id, department_id, name) VALUES (?, ?, 'Hardware')`, cat, f.otherDept); err != nil {
		t.Fatal(err)
	}
	tmpl := newID()
	if err := f.exec(`INSERT INTO ticket_templates (id, department_id, name, title, requester_id) VALUES (?, ?, 'Weekly', 'Check', ?)`, tmpl, f.otherDept, f.user); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		q    string
		args []any
	}{
		{"message claims another department", `INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES (?, ?, ?, ?, 'x', 'internal')`,
			[]any{newID(), f.ticket, f.otherDept, f.user}},
		{"event claims another department", `INSERT INTO ticket_events (id, ticket_id, department_id, type, visibility) VALUES (?, ?, ?, 'x', 'public')`,
			[]any{newID(), f.ticket, f.otherDept}},
		{"attachment claims another department", `INSERT INTO attachments (id, department_id, ticket_id, message_id, uploader_id, filename, content_type, size_bytes, sha256) VALUES (?, ?, ?, ?, ?, 'a.txt', 'text/plain', 1, zeroblob(32))`,
			[]any{newID(), f.otherDept, f.ticket, msg, f.user}},
		{"attachment on another ticket's message", `INSERT INTO attachments (id, department_id, ticket_id, message_id, uploader_id, filename, content_type, size_bytes, sha256) VALUES (?, ?, ?, ?, ?, 'a.txt', 'text/plain', 1, zeroblob(32))`,
			[]any{newID(), f.otherDept, f.otherDeptTicket, msg, f.user}},
		{"ticket uses another department's category", `UPDATE tickets SET category_id = ? WHERE id = ?`, []any{cat, f.ticket}},
		{"ticket uses another department's template", `UPDATE tickets SET template_id = ? WHERE id = ?`, []any{tmpl, f.ticket}},
		{"ticket moves department away from its messages", `UPDATE tickets SET department_id = ?, number = 99 WHERE id = ?`, []any{f.otherDept, f.ticket}},
	} {
		wantConstraint(t, f.exec(tc.q, tc.args...), store.ForeignKey, tc.name)
	}
}

// ON DELETE SET NULL (column), emulated with triggers: deleting a template
// or schedule clears the ticket's link and keeps the ticket and its
// department.
func TestDeletingTemplateOrScheduleClearsTicketLink(t *testing.T) {
	f := newFixture(t)
	tmpl, sched := newID(), newID()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	mustExec(t, f.db, `INSERT INTO ticket_templates (id, department_id, name, title, requester_id) VALUES (?, ?, 'Weekly', 'Check', ?)`, tmpl, f.dept, f.user)
	mustExec(t, f.db, `INSERT INTO recurring_schedules (id, department_id, template_id, rrule, timezone, starts_at, next_run_at) VALUES (?, ?, ?, 'FREQ=WEEKLY', 'UTC', ?, ?)`, sched, f.dept, tmpl, start, start)
	mustExec(t, f.db, `UPDATE tickets SET template_id = ?, schedule_id = ? WHERE id = ?`, tmpl, sched, f.ticket)
	mustExec(t, f.db, `UPDATE recurring_schedules SET last_ticket_id = ? WHERE id = ?`, f.ticket, sched)

	// The template is still used by a schedule.
	wantConstraint(t, f.exec(`DELETE FROM ticket_templates WHERE id = ?`, tmpl), store.ForeignKey, "template with a schedule")

	mustExec(t, f.db, `DELETE FROM recurring_schedules WHERE id = ?`, sched)
	mustExec(t, f.db, `DELETE FROM ticket_templates WHERE id = ?`, tmpl)

	var gotTmpl, gotSched uuid.NullUUID
	var dept uuid.UUID
	if err := f.db.QueryRowContext(ctx, `SELECT template_id, schedule_id, department_id FROM tickets WHERE id = ?`, f.ticket).Scan(&gotTmpl, &gotSched, &dept); err != nil {
		t.Fatal(err)
	}
	if gotTmpl.Valid || gotSched.Valid || dept != f.dept {
		t.Fatalf("after deletes: template %v, schedule %v, department %v", gotTmpl, gotSched, dept)
	}
}

func TestRolePermissionsAreStringArrays(t *testing.T) {
	f := newFixture(t)
	role := newID()
	if err := f.exec(`INSERT INTO roles (id, name, scope, permissions) VALUES (?, 'Helper', 'department', '["ticket.reply","ticket.note"]')`, role); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		err  error
		want store.Constraint
	}{
		{"object", f.exec(`INSERT INTO roles (id, name, scope, permissions) VALUES (?, 'A', 'global', '{"a":1}')`, newID()), store.Check},
		{"not JSON", f.exec(`INSERT INTO roles (id, name, scope, permissions) VALUES (?, 'B', 'global', 'ticket.reply')`, newID()), store.Check},
		{"null element", f.exec(`INSERT INTO roles (id, name, scope, permissions) VALUES (?, 'C', 'global', '["a",null]')`, newID()), store.Trigger},
		{"number element", f.exec(`UPDATE roles SET permissions = '[1]' WHERE id = ?`, role), store.Trigger},
		{"baseline element", f.exec(`INSERT INTO roles (id, key, name, scope, built_in, builtin_baseline) VALUES (?, 'x', 'D', 'global', 1, '[true]')`, newID()), store.Trigger},
		{"baseline on a custom role", f.exec(`UPDATE roles SET builtin_baseline = '[]' WHERE id = ?`, role), store.Check},
	} {
		wantConstraint(t, tc.err, tc.want, tc.name)
	}
}

// Behaviour --------------------------------------------------------------------

func TestUpdatedAtIsMaintained(t *testing.T) {
	f := newFixture(t)
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	// Even an UPDATE that sets updated_at itself gets the current time, as
	// the Postgres trigger did.
	mustExec(t, f.db, `UPDATE departments SET name = 'IT Support', updated_at = ? WHERE id = ?`, old, f.dept)
	var created, updated time.Time
	if err := f.db.QueryRowContext(ctx, `SELECT created_at, updated_at FROM departments WHERE id = ?`, f.dept).Scan(&created, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Before(created) || time.Since(updated) > time.Minute {
		t.Fatalf("created %v, updated %v", created, updated)
	}
	// Composite-key tables use rowid.
	role := newID()
	mustExec(t, f.db, `INSERT INTO roles (id, name, scope) VALUES (?, 'Tech', 'department')`, role)
	mustExec(t, f.db, `INSERT INTO memberships (user_id, department_id, role_id, updated_at) VALUES (?, ?, ?, ?)`, f.user, f.dept, role, old)
	mustExec(t, f.db, `UPDATE memberships SET source = 'group_sync' WHERE user_id = ?`, f.user)
	if err := f.db.QueryRowContext(ctx, `SELECT updated_at FROM memberships WHERE user_id = ?`, f.user).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	if !updated.After(old) {
		t.Fatalf("membership updated_at = %v", updated)
	}
}

func TestInstanceSettingsHasOneRow(t *testing.T) {
	f := newFixture(t)
	wantConstraint(t, f.exec(`INSERT INTO instance_settings (id) VALUES (2)`), store.Check, "second row")
	wantConstraint(t, f.exec(`INSERT INTO instance_settings (id) VALUES (1)`), store.Unique, "duplicate row")
}

func TestTimestampFormatIsEnforced(t *testing.T) {
	f := newFixture(t)
	for _, bad := range []string{"2026-12-10 09:00:00", "2026-12-10T09:00:00Z", "2026-12-10T09:00:00.000000+00:00", "yesterday"} {
		wantConstraint(t, f.exec(`UPDATE tickets SET due_at = ? WHERE id = ?`, bad, f.ticket), store.Check, bad)
	}
	if err := f.exec(`UPDATE tickets SET due_at = ? WHERE id = ?`, time.Now(), f.ticket); err != nil {
		t.Fatal(err)
	}
}

func TestJSONColumnsHoldObjects(t *testing.T) {
	f := newFixture(t)
	for _, v := range []string{"[]", "1", `"x"`, "{"} {
		wantConstraint(t, f.exec(`INSERT INTO auth_providers (id, kind, name, config) VALUES (?, 'ldap', ?, ?)`, newID(), "p"+v, v), store.Check, v)
	}
	if err := f.exec(`INSERT INTO auth_providers (id, kind, name, config) VALUES (?, 'ldap', 'AD', '{"url":"ldaps://dc"}')`, newID()); err != nil {
		t.Fatal(err)
	}
}

func TestBooleansAreZeroOrOne(t *testing.T) {
	f := newFixture(t)
	wantConstraint(t, f.exec(`UPDATE users SET active = 2 WHERE id = ?`, f.user), store.Check, "active = 2")
	var active bool
	if err := f.db.QueryRowContext(ctx, `SELECT active FROM users WHERE id = ?`, f.user).Scan(&active); err != nil || !active {
		t.Fatalf("active = %v, %v", active, err)
	}
	if err := f.exec(`UPDATE users SET active = ? WHERE id = ?`, false, f.user); err != nil {
		t.Fatal(err)
	}
}

// The GLOB checks must accept exactly what the PostgreSQL regular
// expressions accepted.
func TestFormatChecksMatchPostgresPatterns(t *testing.T) {
	f := newFixture(t)
	type check struct {
		name    string
		pattern string
		extra   func(string) bool
		insert  func(string) error
	}
	n := 0
	unique := func() int { n++; return n }
	checks := []check{
		{
			name:    "users.username",
			pattern: `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`,
			insert: func(v string) error {
				return f.exec(`INSERT INTO users (id, username, display_name) VALUES (?, ?, 'x')`, newID(), v)
			},
		},
		{
			name:    "departments.slug",
			pattern: `^[a-z0-9]+(-[a-z0-9]+)*$`,
			extra:   func(v string) bool { return len(v) <= 63 },
			insert: func(v string) error {
				return f.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'x', ?, ?)`, newID(), v, fmt.Sprintf("P%d", unique()))
			},
		},
		{
			name:    "departments.ticket_prefix",
			pattern: `^[A-Z][A-Z0-9]{0,9}$`,
			insert: func(v string) error {
				return f.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'x', ?, ?)`, newID(), fmt.Sprintf("s%d", unique()), v)
			},
		},
		{
			name:    "roles.key",
			pattern: `^[a-z][a-z0-9_.]*$`,
			insert: func(v string) error {
				return f.exec(`INSERT INTO roles (id, key, name, scope, built_in) VALUES (?, ?, ?, 'global', 1)`, newID(), v, fmt.Sprintf("r%d", unique()))
			},
		},
		{
			name:    "audit_log.action",
			pattern: `^[a-z_]+(\.[a-z_]+)+$`,
			insert: func(v string) error {
				return f.exec(`INSERT INTO audit_log (id, action) VALUES (?, ?)`, newID(), v)
			},
		},
		{
			name:    "ticket_events.type",
			pattern: `^[a-z_]+$`,
			insert: func(v string) error {
				return f.exec(`INSERT INTO ticket_events (id, ticket_id, department_id, type, visibility) VALUES (?, ?, ?, ?, 'public')`, newID(), f.ticket, f.dept, v)
			},
		},
	}
	inputs := []string{
		"", "a", "A", "0", "_", ".", "-", "a.b", "a..b", ".a", "a.", "a-b", "a--b", "-a", "a-", "a_b", "_a",
		"user.create", "user.mfa_reset", "role.permission.add", "User.create", "user.create1",
		"IT", "I", "1T", "IT9", "ITSUPPORT1", "ITSUPPORT12", "it", "I-T",
		"kate", "kate.o-grady_2", "Kate", ".kate", "-kate", "kate ograd", "kåte", "k@te",
		"it-support", "it--support", "IT-support", "it_support", "a1-b2-c3",
		"technician", "system.admin", "dept_admin", "9lives", "auditor.read",
		"created", "status_changed", "Created", "status-changed",
		strings.Repeat("a", 63), strings.Repeat("a", 64), strings.Repeat("a", 65),
		"a" + strings.Repeat("-b", 31), "a" + strings.Repeat("-b", 32),
	}
	for _, c := range checks {
		re := regexp.MustCompile(c.pattern)
		for _, v := range inputs {
			want := re.MatchString(v) && (c.extra == nil || c.extra(v))
			err := c.insert(v)
			switch {
			case want && err != nil && store.ConstraintOf(err) != store.Unique:
				t.Errorf("%s rejected %q, which %s accepts: %v", c.name, v, c.pattern, err)
			case !want && err == nil:
				t.Errorf("%s accepted %q, which %s rejects", c.name, v, c.pattern)
			case !want && store.ConstraintOf(err) != store.Check:
				t.Errorf("%s: %q failed with %v, want a CHECK violation", c.name, v, err)
			}
		}
	}
}

func TestDefaultTimestampsScanAsTime(t *testing.T) {
	f := newFixture(t)
	var created time.Time
	if err := f.db.QueryRowContext(ctx, `SELECT created_at FROM users WHERE id = ?`, f.user).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if time.Since(created) > time.Minute || created.Location() != time.UTC {
		t.Fatalf("created_at = %v", created)
	}
}

// The ticket_details view still reads through the driver's conversions.
func TestTicketDetailsView(t *testing.T) {
	f := newFixture(t)
	var prefix, requester string
	var created time.Time
	var assignee sql.NullString
	if err := f.db.QueryRowContext(ctx, `SELECT ticket_prefix, requester_username, assignee_username, created_at FROM ticket_details WHERE id = ?`, f.ticket).
		Scan(&prefix, &requester, &assignee, &created); err != nil {
		t.Fatal(err)
	}
	if prefix != "IT" || requester != "kate" || assignee.Valid || created.IsZero() {
		t.Fatalf("got %s %s %v %v", prefix, requester, assignee, created)
	}
}
