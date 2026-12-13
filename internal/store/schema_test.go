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
		FROM sqlite_schema m
		JOIN pragma_table_list l ON l.name = m.name AND l.schema = 'main' AND l.type = 'table',
		     pragma_table_info(m.name) c
		WHERE m.name NOT LIKE 'sqlite_%' AND m.name <> 'goose_db_version'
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
			if c.name != "id" || c.table == "instance_settings" || c.table == "backup_schedule" || c.table == "attachment_storage" { // singletons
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

	if len(tables) != 57 {
		t.Errorf("%d tables, want 57", len(tables))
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
	otherPolicy := newID()
	if err := f.exec(`INSERT INTO sla_policies (id, department_id, name, position, resolve_mins) VALUES (?, ?, 'Default', 0, 60)`, otherPolicy, f.otherDept); err != nil {
		t.Fatal(err)
	}
	otherTag := newID()
	if err := f.exec(`INSERT INTO tags (id, department_id, name) VALUES (?, ?, 'vip')`, otherTag, f.otherDept); err != nil {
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
		{"ticket tagged with another department's tag", `INSERT INTO ticket_tags (ticket_id, department_id, tag_id) VALUES (?, ?, ?)`,
			[]any{f.ticket, f.dept, otherTag}},
		{"ticket tag claims another department", `INSERT INTO ticket_tags (ticket_id, department_id, tag_id) VALUES (?, ?, ?)`,
			[]any{f.ticket, f.otherDept, otherTag}},
		{"ticket uses another department's SLA policy", `UPDATE tickets SET sla_policy_id = ? WHERE id = ?`, []any{otherPolicy, f.ticket}},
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

// The constraints behind identity, RBAC scoping and memberships, ported
// from the Postgres migration tests. Each case runs in its own rolled-back
// transaction against a shared seed. want names the constraint where
// SQLite reports one: the index or table.columns of a unique violation, or
// a named CHECK; SQLite doesn't name foreign keys or unnamed checks.
func TestSchemaConstraints(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	type seedIDs struct{ user, user2, oidc, ldap, dept, deptRole, globalRole uuid.UUID }
	f := seedIDs{newID(), newID(), newID(), newID(), newID(), newID(), newID()}
	for _, s := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, username, email, display_name) VALUES (?1, 'Kate', 'Kate@Example.org', 'Kate'), (?2, 'sam', 'sam@example.org', 'Sam')`, []any{f.user, f.user2}},
		{`INSERT INTO auth_providers (id, kind, name) VALUES (?1, 'oidc', 'Entra'), (?2, 'ldap', 'Zentyal')`, []any{f.oidc, f.ldap}},
		{`INSERT INTO identities (id, user_id, provider, subject, password_hash) VALUES (?1, ?2, 'local', 'kate', '$argon2id$stub')`, []any{newID(), f.user}},
		{`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'IT', 'it', 'IT')`, []any{f.dept}},
		{`INSERT INTO roles (id, key, name, scope, permissions, built_in) VALUES
			(?1, 'technician', 'Technician', 'department', '["ticket.read","ticket.reply","ticket.note"]', 1),
			(?2, 'system.admin', 'System admin', 'global', '[]', 1)`, []any{f.deptRole, f.globalRole}},
		{`INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, []any{f.user, f.dept, f.deptRole}},
	} {
		mustExec(t, db, s.sql, s.args...)
	}

	const ok = store.NotConstraint
	const (
		unique     = store.Unique
		check      = store.Check
		foreignKey = store.ForeignKey
		notNull    = store.NotNull
		trigger    = store.Trigger
	)
	tests := []struct {
		name     string
		sql      string
		args     []any
		wantKind store.Constraint
		want     string
	}{
		// users
		{"email unique ignoring case", `INSERT INTO users (id, username, email, display_name) VALUES (?1, ?1, 'kate@example.org', 'Dup')`, []any{newID()}, unique, "users_email_lower_key"},
		{"email optional", `INSERT INTO users (id, username, display_name) VALUES (?1, ?1, 'No Mail')`, []any{newID()}, ok, ""},
		{"username unique ignoring case", `INSERT INTO users (id, username, display_name) VALUES (?1, 'KATE', 'Dup')`, []any{newID()}, unique, "users_username_lower_key"},
		{"username required", `INSERT INTO users (id, display_name) VALUES (?1, 'Anon')`, []any{newID()}, notNull, ""},
		{"username format enforced", `INSERT INTO users (id, username, display_name) VALUES (?1, 'kate@example.org', 'At')`, []any{newID()}, check, ""},
		{"blank email rejected", `INSERT INTO users (id, username, email, display_name) VALUES (?1, ?1, '  ', 'Blank')`, []any{newID()}, check, ""},
		{"mfa enabled needs secret", `UPDATE users SET mfa_enabled_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?1`, []any{f.user}, check, "users_mfa_enabled_needs_secret"},

		// identities
		{"local identity cannot reference provider", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES (?1, ?2, 'local', ?3, 'x')`, []any{newID(), f.user2, f.oidc}, check, "identities_provider_link"},
		{"oidc identity needs provider", `INSERT INTO identities (id, user_id, provider, subject) VALUES (?1, ?2, 'oidc', 'sub-1')`, []any{newID(), f.user}, check, "identities_provider_link"},
		{"oidc identity cannot hold password", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject, password_hash) VALUES (?1, ?2, 'oidc', ?3, 'sub-1', 'h')`, []any{newID(), f.user, f.oidc}, check, "identities_password_local_only"},
		{"oidc identity cannot point at ldap provider", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES (?1, ?2, 'oidc', ?3, 'sub-1')`, []any{newID(), f.user, f.ldap}, foreignKey, ""},
		{"oidc identity valid", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES (?1, ?2, 'oidc', ?3, 'sub-1')`, []any{newID(), f.user, f.oidc}, ok, ""},
		{"one local identity per user", `INSERT INTO identities (id, user_id, provider, subject) VALUES (?1, ?2, 'local', 'kate2')`, []any{newID(), f.user}, unique, "identities.user_id"}, // a column index is named by its column,
		{"local login unique ignoring case", `INSERT INTO identities (id, user_id, provider, subject) VALUES (?1, ?2, 'local', 'KATE')`, []any{newID(), f.user2}, unique, "identities_local_subject_key"},
		{"same subject at two providers is fine",
			`INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES (?1, ?2, 'oidc', ?3, 's'), (?4, ?5, 'ldap', ?6, 's')`,
			[]any{newID(), f.user, f.oidc, newID(), f.user2, f.ldap}, ok, ""},

		// departments
		{"slug format enforced", `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'Fac', 'Facilities!', 'FAC')`, []any{newID()}, check, ""},
		{"ticket prefix format enforced", `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'Fac', 'facilities', 'fac')`, []any{newID()}, check, ""},
		{"ticket prefix unique", `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'IT 2', 'it-2', 'IT')`, []any{newID()}, unique, "departments.ticket_prefix"},

		// roles
		{"built-in role needs key", `INSERT INTO roles (id, name, scope, built_in) VALUES (?1, 'Odd', 'department', 1)`, []any{newID()}, check, "roles_builtin_has_key"},
		{"permissions cannot contain NULL", `INSERT INTO roles (id, name, scope, permissions) VALUES (?1, 'Nully', 'department', '["ticket.read", null]')`, []any{newID()}, trigger, ""},
		{"role in use cannot change scope", `UPDATE roles SET scope = 'global' WHERE id = ?1`, []any{f.deptRole}, foreignKey, ""},
		{"role in use cannot be deleted", `DELETE FROM roles WHERE id = ?1`, []any{f.deptRole}, foreignKey, ""},

		// memberships
		{"one role per user per department", `INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, []any{f.user, f.dept, f.deptRole}, unique, "memberships.user_id,memberships.department_id"},
		{"membership cannot use global role", `INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, []any{f.user2, f.dept, f.globalRole}, foreignKey, ""},
		{"membership role_scope cannot be overridden", `INSERT INTO memberships (user_id, department_id, role_id, role_scope) VALUES (?1, ?2, ?3, 'global')`, []any{f.user2, f.dept, f.globalRole}, check, ""},
		{"membership valid", `INSERT INTO memberships (user_id, department_id, role_id, source) VALUES (?1, ?2, ?3, 'group_sync')`, []any{f.user2, f.dept, f.deptRole}, ok, ""},

		// global roles
		{"global assignment cannot use department role", `INSERT INTO user_global_roles (user_id, role_id) VALUES (?1, ?2)`, []any{f.user2, f.deptRole}, foreignKey, ""},
		{"global assignment valid", `INSERT INTO user_global_roles (user_id, role_id) VALUES (?1, ?2)`, []any{f.user2, f.globalRole}, ok, ""},

		// group mappings
		{"group mapping cannot use global role", `INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES (?1, ?2, ?3, 'it-admins', ?4, 1)`, []any{newID(), f.dept, f.oidc, f.globalRole}, foreignKey, ""},
		{"group mapping valid", `INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES (?1, ?2, ?3, 'it-techs', ?4, 1)`, []any{newID(), f.dept, f.ldap, f.deptRole}, ok, ""},
		{"group mapping needs precedence", `INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id) VALUES (?1, ?2, ?3, 'it-techs', ?4)`, []any{newID(), f.dept, f.ldap, f.deptRole}, notNull, ""},
		{"precedence unique per department and provider",
			`INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES (?1, ?2, ?3, 'a', ?4, 5), (?5, ?2, ?3, 'b', ?4, 5)`,
			[]any{newID(), f.dept, f.ldap, f.deptRole, newID()}, unique, "group_mappings.department_id,group_mappings.auth_provider_id,group_mappings.precedence"},
		{"same precedence on another provider is fine",
			`INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES (?1, ?2, ?3, 'a', ?4, 5), (?5, ?2, ?6, 'b', ?4, 5)`,
			[]any{newID(), f.dept, f.ldap, f.deptRole, newID(), f.oidc}, ok, ""},
		{"custom role cannot have a baseline", `INSERT INTO roles (id, name, scope, builtin_baseline) VALUES (?1, 'C', 'department', '[]')`, []any{newID()}, check, "roles_baseline_builtin_only"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, tt.sql, tt.args...)
			if tt.wantKind == ok {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if got := store.ConstraintOf(err); got != tt.wantKind {
				t.Fatalf("got %v (kind %d), want kind %d", err, got, tt.wantKind)
			}
			switch {
			case tt.want == "":
			case tt.wantKind == unique:
				if got := store.UniqueTarget(err); got != tt.want {
					t.Errorf("unique violation on %q, want %q", got, tt.want)
				}
			case !strings.Contains(err.Error(), tt.want):
				t.Errorf("%v doesn't name %s", err, tt.want)
			}
		})
	}
}
