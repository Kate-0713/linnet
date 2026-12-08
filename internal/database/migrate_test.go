// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package database

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kate-0713/linnet/internal/testutil/pgtest"
)

var quiet = slog.New(slog.DiscardHandler)

func latestVersion(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	p, err := newProvider(pool, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	srcs := p.ListSources()
	return srcs[len(srcs)-1].Version
}

func dbVersion(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	p, err := newProvider(pool, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	v, err := p.GetDBVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMigrateIsIdempotent(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()

	for i := range 2 {
		if err := Migrate(ctx, pool, quiet); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	if got, want := dbVersion(t, pool), latestVersion(t, pool); got != want {
		t.Errorf("version = %d, want %d", got, want)
	}
}

// Several replicas starting at once must serialise on the advisory lock
// rather than race each other through the same migration.
func TestMigrateConcurrentReplicas(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	const replicas = 4
	var wg sync.WaitGroup
	errs := make(chan error, replicas)
	for range replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Separate pools: separate sessions, like separate processes.
			p, err := pgxpool.New(ctx, pool.Config().ConnString())
			if err != nil {
				errs <- err
				return
			}
			defer p.Close()
			errs <- Migrate(ctx, p, quiet)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("replica migrate: %v", err)
		}
	}
	if got, want := dbVersion(t, pool), latestVersion(t, pool); got != want {
		t.Errorf("version = %d, want %d", got, want)
	}
}

// Down migrations are for development only (production rolls forward), but
// they must still work so a developer can iterate on a migration.
func TestMigrateDownAndUpAgain(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()

	if err := Migrate(ctx, pool, quiet); err != nil {
		t.Fatal(err)
	}
	p, err := newProvider(pool, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d tables left after full down migration", n)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

// fixture IDs shared by the constraint cases.
type fixture struct {
	user, user2, oidc, ldap, dept, deptRole, globalRole uuid.UUID
}

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func seed(t *testing.T, pool *pgxpool.Pool) fixture {
	t.Helper()
	f := fixture{
		user: newID(), user2: newID(), oidc: newID(), ldap: newID(),
		dept: newID(), deptRole: newID(), globalRole: newID(),
	}
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, username, email, display_name) VALUES ($1, 'Kate', 'Kate@Example.org', 'Kate'), ($2, 'sam', 'sam@example.org', 'Sam')`, []any{f.user, f.user2}},
		{`INSERT INTO auth_providers (id, kind, name) VALUES ($1, 'oidc', 'Entra'), ($2, 'ldap', 'Zentyal')`, []any{f.oidc, f.ldap}},
		{`INSERT INTO identities (id, user_id, provider, subject, password_hash) VALUES ($1, $2, 'local', 'kate', '$argon2id$stub')`, []any{newID(), f.user}},
		{`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, 'IT', 'it', 'IT')`, []any{f.dept}},
		{`INSERT INTO roles (id, key, name, scope, permissions, built_in) VALUES
			($1, 'technician', 'Technician', 'department', '{ticket.read,ticket.reply,ticket.note}', true),
			($2, 'system.admin', 'System admin', 'global', '{}', true)`, []any{f.deptRole, f.globalRole}},
		{`INSERT INTO memberships (user_id, department_id, role_id) VALUES ($1, $2, $3)`, []any{f.user, f.dept, f.deptRole}},
	}
	for _, s := range stmts {
		if _, err := pool.Exec(context.Background(), s.sql, s.args...); err != nil {
			t.Fatalf("seed %q: %v", s.sql, err)
		}
	}
	return f
}

func TestSchemaConstraints(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool, quiet); err != nil {
		t.Fatal(err)
	}
	f := seed(t, pool)

	const (
		ok         = ""
		unique     = "23505"
		check      = "23514"
		foreignKey = "23503"
	)
	tests := []struct {
		name           string
		sql            string
		args           []any
		wantCode       string
		wantConstraint string
	}{
		// users
		{"email unique ignoring case", `INSERT INTO users (id, username, email, display_name) VALUES ($1, $1::uuid::text, 'kate@example.org', 'Dup')`, []any{newID()}, unique, "users_email_lower_key"},
		{"email optional", `INSERT INTO users (id, username, display_name) VALUES ($1, $1::uuid::text, 'No Mail')`, []any{newID()}, ok, ""},
		{"username unique ignoring case", `INSERT INTO users (id, username, display_name) VALUES ($1, 'KATE', 'Dup')`, []any{newID()}, unique, "users_username_lower_key"},
		{"username required", `INSERT INTO users (id, display_name) VALUES ($1, 'Anon')`, []any{newID()}, "23502", ""},
		{"username format enforced", `INSERT INTO users (id, username, display_name) VALUES ($1, 'kate@example.org', 'At')`, []any{newID()}, check, "users_username_format"},
		{"blank email rejected", `INSERT INTO users (id, username, email, display_name) VALUES ($1, $1::uuid::text, '  ', 'Blank')`, []any{newID()}, check, "users_email_not_blank"},
		{"mfa enabled needs secret", `UPDATE users SET mfa_enabled_at = now() WHERE id = $1`, []any{f.user}, check, "users_mfa_enabled_needs_secret"},

		// identities
		{"local identity cannot reference provider", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES ($1, $2, 'local', $3, 'x')`, []any{newID(), f.user2, f.oidc}, check, "identities_provider_link"},
		{"oidc identity needs provider", `INSERT INTO identities (id, user_id, provider, subject) VALUES ($1, $2, 'oidc', 'sub-1')`, []any{newID(), f.user}, check, "identities_provider_link"},
		{"oidc identity cannot hold password", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject, password_hash) VALUES ($1, $2, 'oidc', $3, 'sub-1', 'h')`, []any{newID(), f.user, f.oidc}, check, "identities_password_local_only"},
		{"oidc identity cannot point at ldap provider", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES ($1, $2, 'oidc', $3, 'sub-1')`, []any{newID(), f.user, f.ldap}, foreignKey, "identities_provider_kind_fk"},
		{"oidc identity valid", `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES ($1, $2, 'oidc', $3, 'sub-1')`, []any{newID(), f.user, f.oidc}, ok, ""},
		{"one local identity per user", `INSERT INTO identities (id, user_id, provider, subject) VALUES ($1, $2, 'local', 'kate2')`, []any{newID(), f.user}, unique, "identities_one_local_per_user"},
		{"local login unique ignoring case", `INSERT INTO identities (id, user_id, provider, subject) VALUES ($1, $2, 'local', 'KATE')`, []any{newID(), f.user2}, unique, "identities_local_subject_key"},
		{"same subject at two providers is fine",
			`INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES ($1, $2, 'oidc', $3, 's'), ($4, $5, 'ldap', $6, 's')`,
			[]any{newID(), f.user, f.oidc, newID(), f.user2, f.ldap}, ok, ""},

		// departments
		{"slug format enforced", `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, 'Fac', 'Facilities!', 'FAC')`, []any{newID()}, check, "departments_slug_check"},
		{"ticket prefix format enforced", `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, 'Fac', 'facilities', 'fac')`, []any{newID()}, check, "departments_ticket_prefix_check"},
		{"ticket prefix unique", `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, 'IT 2', 'it-2', 'IT')`, []any{newID()}, unique, "departments_ticket_prefix_key"},

		// roles
		{"built-in role needs key", `INSERT INTO roles (id, name, scope, built_in) VALUES ($1, 'Odd', 'department', true)`, []any{newID()}, check, "roles_builtin_has_key"},
		{"permissions cannot contain NULL", `INSERT INTO roles (id, name, scope, permissions) VALUES ($1, 'Nully', 'department', ARRAY['ticket.read', NULL])`, []any{newID()}, check, "roles_permissions_check"},
		{"role in use cannot change scope", `UPDATE roles SET scope = 'global' WHERE id = $1`, []any{f.deptRole}, foreignKey, "memberships_role_scope_fk"},
		{"role in use cannot be deleted", `DELETE FROM roles WHERE id = $1`, []any{f.deptRole}, foreignKey, "memberships_role_scope_fk"},

		// memberships
		{"one role per user per department", `INSERT INTO memberships (user_id, department_id, role_id) VALUES ($1, $2, $3)`, []any{f.user, f.dept, f.deptRole}, unique, "memberships_pkey"},
		{"membership cannot use global role", `INSERT INTO memberships (user_id, department_id, role_id) VALUES ($1, $2, $3)`, []any{f.user2, f.dept, f.globalRole}, foreignKey, "memberships_role_scope_fk"},
		{"membership role_scope cannot be overridden", `INSERT INTO memberships (user_id, department_id, role_id, role_scope) VALUES ($1, $2, $3, 'global')`, []any{f.user2, f.dept, f.globalRole}, check, "memberships_role_scope_check"},
		{"membership valid", `INSERT INTO memberships (user_id, department_id, role_id, source) VALUES ($1, $2, $3, 'group_sync')`, []any{f.user2, f.dept, f.deptRole}, ok, ""},

		// global roles
		{"global assignment cannot use department role", `INSERT INTO user_global_roles (user_id, role_id) VALUES ($1, $2)`, []any{f.user2, f.deptRole}, foreignKey, "user_global_roles_role_scope_fk"},
		{"global assignment valid", `INSERT INTO user_global_roles (user_id, role_id) VALUES ($1, $2)`, []any{f.user2, f.globalRole}, ok, ""},

		// group mappings
		{"group mapping cannot use global role", `INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES ($1, $2, $3, 'it-admins', $4, 1)`, []any{newID(), f.dept, f.oidc, f.globalRole}, foreignKey, "group_mappings_role_scope_fk"},
		{"group mapping valid", `INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES ($1, $2, $3, 'it-techs', $4, 1)`, []any{newID(), f.dept, f.ldap, f.deptRole}, ok, ""},
		{"group mapping needs precedence", `INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id) VALUES ($1, $2, $3, 'it-techs', $4)`, []any{newID(), f.dept, f.ldap, f.deptRole}, "23502", ""},
		{"precedence unique per department and provider",
			`INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES ($1, $2, $3, 'a', $4, 5), ($5, $2, $3, 'b', $4, 5)`,
			[]any{newID(), f.dept, f.ldap, f.deptRole, newID()}, unique, "group_mappings_precedence_key"},
		{"same precedence on another provider is fine",
			`INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence) VALUES ($1, $2, $3, 'a', $4, 5), ($5, $2, $6, 'b', $4, 5)`,
			[]any{newID(), f.dept, f.ldap, f.deptRole, newID(), f.oidc}, ok, ""},
		{"custom role cannot have a baseline", `INSERT INTO roles (id, name, scope, builtin_baseline) VALUES ($1, 'C', 'department', '{}')`, []any{newID()}, check, "roles_baseline_builtin_only"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Each case runs in its own rolled-back transaction against the shared seed.
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()

			_, err = tx.Exec(ctx, tt.sql, tt.args...)
			if tt.wantCode == ok {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Fatalf("want SQLSTATE %s (%s), got %v", tt.wantCode, tt.wantConstraint, err)
			}
			if pgErr.Code != tt.wantCode || pgErr.ConstraintName != tt.wantConstraint {
				t.Errorf("got %s on %q, want %s on %q (%s)", pgErr.Code, pgErr.ConstraintName, tt.wantCode, tt.wantConstraint, pgErr.Message)
			}
		})
	}
}

func TestUpdatedAtTrigger(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool, quiet); err != nil {
		t.Fatal(err)
	}
	id := newID()
	// Backdate both columns, then update: the trigger must move updated_at only.
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, username, display_name, created_at, updated_at) VALUES ($1, $1::uuid::text, 'T', now() - interval '1 day', now() - interval '1 day')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET display_name = 'T2' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	var created, updated time.Time
	if err := pool.QueryRow(ctx, `SELECT created_at, updated_at FROM users WHERE id = $1`, id).Scan(&created, &updated); err != nil {
		t.Fatal(err)
	}
	if !updated.After(created.Add(23 * time.Hour)) {
		t.Errorf("updated_at %v not advanced past created_at %v", updated, created)
	}
}

// Migration 00002 backfills existing rows before adding NOT NULL and unique
// constraints.
func TestMigration2Backfill(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()
	p, err := newProvider(pool, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}

	dept, prov, role := newID(), newID(), newID()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, 'IT', 'it', 'IT')`, []any{dept}},
		{`INSERT INTO auth_providers (id, kind, name) VALUES ($1, 'ldap', 'Zentyal')`, []any{prov}},
		{`INSERT INTO roles (id, key, name, scope, permissions, built_in) VALUES ($1, 'technician', 'Technician', 'department', '{ticket.read}', true)`, []any{role}},
		{`INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id) VALUES ($1, $2, $3, 'a', $4), ($5, $2, $3, 'b', $4)`, []any{newID(), dept, prov, role, newID()}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("migrate to latest: %v", err)
	}

	var baseline []string
	if err := pool.QueryRow(ctx, `SELECT builtin_baseline FROM roles WHERE id = $1`, role).Scan(&baseline); err != nil {
		t.Fatal(err)
	}
	if len(baseline) != 1 || baseline[0] != "ticket.read" {
		t.Errorf("baseline = %v, want [ticket.read]", baseline)
	}
	var precedences []int32
	if err := pool.QueryRow(ctx, `SELECT array_agg(precedence ORDER BY group_name) FROM group_mappings`).Scan(&precedences); err != nil {
		t.Fatal(err)
	}
	if len(precedences) != 2 || precedences[0] == precedences[1] {
		t.Errorf("precedences = %v, want two distinct values", precedences)
	}
}

// Migration 00004 derives usernames for existing users and re-keys local
// identities to the user ID.
func TestMigration4Usernames(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()
	p, err := newProvider(pool, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.UpTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	kate, kate2, odd, noLocal := newID(), newID(), newID(), newID()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, display_name) VALUES ($1, 'a'), ($2, 'b'), ($3, 'c'), ($4, 'd')`, []any{kate, kate2, odd, noLocal}},
		{`INSERT INTO identities (id, user_id, provider, subject) VALUES
			($1, $2, 'local', 'kate@example.org'), ($3, $4, 'local', 'KATE@other.org'), ($5, $6, 'local', '..j o+e@x')`,
			[]any{newID(), kate, newID(), kate2, newID(), odd}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	want := map[uuid.UUID]string{kate: "kate", kate2: "KATE-2", odd: "joe", noLocal: "user"}
	for id, name := range want {
		var got, subject string
		if err := pool.QueryRow(ctx, `SELECT username FROM users WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != name {
			t.Errorf("username = %q, want %q", got, name)
		}
		err := pool.QueryRow(ctx, `SELECT subject FROM identities WHERE user_id = $1 AND provider = 'local'`, id).Scan(&subject)
		if err == nil && subject != id.String() {
			t.Errorf("local subject = %q, want the user ID", subject)
		}
	}
}

// Migration 00005 turns on require_mfa for an existing System admin role.
func TestMigration5RequireMFABackfill(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()
	p, err := newProvider(pool, Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO roles (id, key, name, scope, built_in, builtin_baseline) VALUES
		($1, 'system.admin', 'System admin', 'global', true, '{system.admin}'),
		($2, 'technician', 'Technician', 'department', true, '{}')`, newID(), newID()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT key, require_mfa FROM roles`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var req bool
		if err := rows.Scan(&key, &req); err != nil {
			t.Fatal(err)
		}
		if req != (key == "system.admin") {
			t.Errorf("%s require_mfa = %v", key, req)
		}
	}
}
