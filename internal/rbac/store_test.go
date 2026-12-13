// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

var testActor = audit.Actor{Username: "tester"}

func migrated(t *testing.T) *store.DB {
	t.Helper()
	pool := storetest.New(t)
	return pool
}

func exec(t *testing.T, pool *store.DB, sql string, args ...any) {
	t.Helper()
	if _, err := pool.ExecContext(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// stringList scans a JSON permission array; some tests shadow package store.
type stringList = store.StringList

func perms(t *testing.T, pool *store.DB, key string) []string {
	t.Helper()
	var p store.StringList
	if err := pool.QueryRowContext(context.Background(), `SELECT permissions FROM roles WHERE key = ?1`, key).Scan(&p); err != nil {
		t.Fatalf("role %s: %v", key, err)
	}
	return p
}

func roleID(t *testing.T, pool *store.DB, key string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRowContext(context.Background(), `SELECT id FROM roles WHERE key = ?1`, key).Scan(&id); err != nil {
		t.Fatalf("role %s: %v", key, err)
	}
	return id
}

func TestPermissionsFor(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}

	var (
		it, fac, archived = newID(), newID(), newID()

		tech, requester, admin, auditor, both, inactive, nobody, rogue = newID(), newID(), newID(), newID(), newID(), newID(), newID(), newID()
		rogueRole                                                      = newID()
	)
	exec(t, pool, `INSERT INTO departments (id, name, slug, ticket_prefix, archived_at) VALUES
		(?1, 'IT', 'it', 'IT', NULL), (?2, 'Facilities', 'facilities', 'FAC', NULL), (?3, 'Old', 'old', 'OLD', strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))`, it, fac, archived)
	for _, u := range []uuid.UUID{tech, requester, admin, auditor, both, nobody, rogue} {
		exec(t, pool, `INSERT INTO users (id, username, display_name) VALUES (?1, ?1, 'u')`, u)
	}
	exec(t, pool, `INSERT INTO users (id, username, display_name, active) VALUES (?1, ?1, 'gone', false)`, inactive)
	// A custom department role that someone stuffed a global permission into
	// by hand, bypassing Validate.
	exec(t, pool, `INSERT INTO roles (id, name, scope, permissions) VALUES (?1, 'Rogue', 'department', '["ticket.read","system.admin"]')`, rogueRole)

	techRole, reqRole := roleID(t, pool, rbac.RoleTechnician), roleID(t, pool, rbac.RoleRequester)
	member := func(u, d, r uuid.UUID) {
		exec(t, pool, `INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, u, d, r)
	}
	member(tech, it, techRole)
	member(tech, fac, reqRole) // technician in IT, requester in Facilities
	member(tech, archived, techRole)
	member(requester, it, reqRole)
	member(inactive, it, techRole)
	member(both, it, reqRole)
	member(rogue, it, rogueRole)
	exec(t, pool, `INSERT INTO user_global_roles (user_id, role_id) VALUES (?1, ?2), (?3, ?4), (?5, ?4)`,
		admin, roleID(t, pool, rbac.RoleSystemAdmin), auditor, roleID(t, pool, rbac.RoleAuditor), both)

	effective := func(key string) []rbac.Permission {
		for _, r := range rbac.BuiltinRoles() {
			if r.Key == key {
				return rbac.NewSet(r.Permissions...).List()
			}
		}
		t.Fatalf("no role %s", key)
		return nil
	}
	none := []rbac.Permission{}

	tests := []struct {
		name    string
		user    uuid.UUID
		dept    uuid.UUID
		want    []rbac.Permission
		wantErr error
	}{
		{"technician in own department", tech, it, effective(rbac.RoleTechnician), nil},
		{"same user is only a requester in another department", tech, fac, effective(rbac.RoleRequester), nil},
		{"requester", requester, it, effective(rbac.RoleRequester), nil},
		{"no membership means nothing", requester, fac, none, nil},
		{"user with no roles at all", nobody, it, none, nil},
		{"inactive user gets nothing", inactive, it, none, nil},
		{"members lose access to archived department", tech, archived, none, nil},
		{"system admin everywhere", admin, fac, rbac.All(), nil},
		{"system admin in archived department", admin, archived, rbac.All(), nil},
		{"auditor reads everywhere", auditor, fac, effective(rbac.RoleAuditor), nil},
		{"global and department roles combine", both, it, rbac.NewSet(rbac.TicketCreate, rbac.TicketReplyOwn, rbac.TicketReadInternal, rbac.KBReadInternal, rbac.ChangeRead).List(), nil},
		{"global perm in department role is ignored", rogue, it, rbac.NewSet(rbac.TicketRead).List(), nil},
		{"unknown department", tech, newID(), nil, rbac.ErrNotFound},
		{"unknown user", newID(), it, nil, rbac.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := store.PermissionsFor(ctx, tt.user, tt.dept)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.List(), tt.want) {
				t.Errorf("got  %v\nwant %v", got.List(), tt.want)
			}
		})
	}
}

// Global roles don't count towards what a department role grants.
func TestMemberPermissionsFor(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	it, old := newID(), newID()
	exec(t, pool, `INSERT INTO departments (id, name, slug, ticket_prefix, archived_at) VALUES
		(?1, 'IT', 'it', 'IT', NULL), (?2, 'Old', 'old', 'OLD', strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))`, it, old)
	member, admin, gone := newID(), newID(), newID()
	exec(t, pool, `INSERT INTO users (id, username, display_name) VALUES (?1, ?1, 'u'), (?2, ?2, 'u')`, member, admin)
	exec(t, pool, `INSERT INTO users (id, username, display_name, active) VALUES (?1, ?1, 'gone', false)`, gone)
	approver := roleID(t, pool, rbac.RoleChangeApprover)
	for _, m := range [][2]uuid.UUID{{member, it}, {member, old}, {gone, it}} {
		exec(t, pool, `INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, m[0], m[1], approver)
	}
	exec(t, pool, `INSERT INTO user_global_roles (user_id, role_id) VALUES (?1, ?2)`, admin, roleID(t, pool, rbac.RoleSystemAdmin))

	for name, tt := range map[string]struct {
		user, dept uuid.UUID
		approves   bool
	}{
		"member":              {member, it, true},
		"global role only":    {admin, it, false},
		"deactivated":         {gone, it, false},
		"archived department": {member, old, false},
	} {
		got, err := store.MemberPermissionsFor(ctx, tt.user, tt.dept)
		if err != nil || got.Has(rbac.ChangeApprove) != tt.approves {
			t.Errorf("%s: %v, %v", name, got.List(), err)
		}
	}
	// The same admin still holds it through their global role.
	if got, err := store.PermissionsFor(ctx, admin, it); err != nil || !got.Has(rbac.ChangeApprove) {
		t.Errorf("admin: %v, %v", got.List(), err)
	}
}

func TestEnsureBuiltinRoles(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)

	t.Run("concurrent first start", func(t *testing.T) {
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Go(func() { errs <- store.EnsureBuiltinRoles(ctx) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		var n int
		if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM roles WHERE built_in`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != len(rbac.BuiltinRoles()) {
			t.Errorf("%d built-in roles, want %d", n, len(rbac.BuiltinRoles()))
		}
	})

	t.Run("admin edits survive restart", func(t *testing.T) {
		exec(t, pool, `UPDATE roles SET permissions = '["ticket.create"]' WHERE key = 'requester'`)
		if err := store.EnsureBuiltinRoles(ctx); err != nil {
			t.Fatal(err)
		}
		if got := perms(t, pool, rbac.RoleRequester); !slices.Equal(got, []string{"ticket.create"}) {
			t.Errorf("permissions = %v, want admin's edit kept", got)
		}
	})

	t.Run("locked system admin is reset", func(t *testing.T) {
		exec(t, pool, `UPDATE roles SET permissions = '[]' WHERE key = 'system.admin'`)
		if err := store.EnsureBuiltinRoles(ctx); err != nil {
			t.Fatal(err)
		}
		if got := perms(t, pool, rbac.RoleSystemAdmin); !slices.Equal(got, []string{"system.admin"}) {
			t.Errorf("permissions = %v", got)
		}
	})

	t.Run("renamed built-in keeps admin's name and id", func(t *testing.T) {
		id := roleID(t, pool, rbac.RoleTechnician)
		exec(t, pool, `UPDATE roles SET name = 'Engineer' WHERE key = 'technician'`)
		if err := store.EnsureBuiltinRoles(ctx); err != nil {
			t.Fatal(err)
		}
		var name string
		var gotID uuid.UUID
		if err := pool.QueryRowContext(ctx, `SELECT id, name FROM roles WHERE key = 'technician'`).Scan(&gotID, &name); err != nil {
			t.Fatal(err)
		}
		if name != "Engineer" || gotID != id {
			t.Errorf("got (%s, %s), want (%s, Engineer)", gotID, name, id)
		}
	})
}

func TestEnsureBuiltinRolesNameCollision(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	// An admin made a custom role called "Auditor" before the built-in existed.
	exec(t, pool, `INSERT INTO roles (id, name, scope) VALUES (?1, 'Auditor', 'department')`, newID())

	if err := rbac.NewStore(pool).EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := pool.QueryRowContext(ctx, `SELECT name FROM roles WHERE key = 'auditor'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Auditor (built-in)" {
		t.Errorf("name = %q", name)
	}
}

// An upgrade that changes a built-in definition merges into admin edits.
func TestEnsureRolesUpgradeMerge(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)

	v1 := []rbac.BuiltinRole{{Key: "technician", Name: "Technician", Scope: rbac.ScopeDepartment,
		Permissions: []rbac.Permission{rbac.TicketRead, rbac.TicketReply, rbac.TicketNote}}}
	if err := store.EnsureRoles(ctx, v1); err != nil {
		t.Fatal(err)
	}
	// The admin takes notes away from technicians and lets them assign.
	exec(t, pool, `UPDATE roles SET permissions = '["ticket.assign","ticket.read","ticket.reply"]' WHERE key = 'technician'`)

	// v2 adds ticket.update and drops ticket.reply.
	v2 := []rbac.BuiltinRole{{Key: "technician", Name: "Technician", Scope: rbac.ScopeDepartment,
		Permissions: []rbac.Permission{rbac.TicketRead, rbac.TicketNote, rbac.TicketUpdate}}}
	if err := store.EnsureRoles(ctx, v2); err != nil {
		t.Fatal(err)
	}
	if got, want := perms(t, pool, "technician"), []string{"ticket.assign", "ticket.read", "ticket.update"}; !slices.Equal(got, want) {
		t.Errorf("permissions = %v, want %v", got, want)
	}
	var baseline stringList
	if err := pool.QueryRowContext(ctx, `SELECT builtin_baseline FROM roles WHERE key = 'technician'`).Scan(&baseline); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ticket.note", "ticket.read", "ticket.update"}; !slices.Equal(baseline, want) {
		t.Errorf("baseline = %v, want %v", baseline, want)
	}
}

func TestUpdateRole(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	custom := newID()
	exec(t, pool, `INSERT INTO roles (id, name, scope, permissions) VALUES (?1, 'Triage', 'department', '["ticket.read"]')`, custom)

	p := func(ps ...rbac.Permission) []rbac.Permission { return ps }
	tests := []struct {
		name    string
		id      uuid.UUID
		newName string
		perms   []rbac.Permission
		wantErr error
	}{
		{"built-in technician is editable", roleID(t, pool, rbac.RoleTechnician), "Engineer", p(rbac.TicketRead, rbac.TicketReply), nil},
		{"built-in auditor is editable", roleID(t, pool, rbac.RoleAuditor), "Auditor", p(rbac.TicketRead), nil},
		{"custom role is editable", custom, "Triage desk", p(rbac.TicketRead, rbac.TicketAssign), nil},
		{"system admin permissions are locked", roleID(t, pool, rbac.RoleSystemAdmin), "System admin", p(), rbac.ErrRoleLocked},
		{"system admin cannot even be renamed", roleID(t, pool, rbac.RoleSystemAdmin), "Root", p(rbac.SystemAdmin), rbac.ErrRoleLocked},
		{"unknown permission rejected", custom, "Triage", p("ticket.nuke"), rbac.ErrInvalidPermissions},
		{"global permission in department role rejected", roleID(t, pool, rbac.RoleTechnician), "Technician", p(rbac.SystemAdmin), rbac.ErrInvalidPermissions},
		{"name clash rejected", custom, "Requester", p(rbac.TicketRead), rbac.ErrRoleNameTaken},
		{"unknown role", newID(), "X", p(rbac.TicketRead), rbac.ErrRoleNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := store.UpdateRole(ctx, testActor, tt.id, tt.newName, tt.perms)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}

	t.Run("edits take effect for members", func(t *testing.T) {
		u, d := newID(), newID()
		exec(t, pool, `INSERT INTO users (id, username, display_name) VALUES (?1, ?1, 'T')`, u)
		exec(t, pool, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'IT', 'it', 'IT')`, d)
		exec(t, pool, `INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, u, d, roleID(t, pool, rbac.RoleTechnician))
		got, err := store.PermissionsFor(ctx, u, d)
		if err != nil {
			t.Fatal(err)
		}
		if got.Has(rbac.TicketNote) || got.Has(rbac.TicketReadInternal) || !got.Has(rbac.TicketReply) {
			t.Errorf("edited technician resolves to %v", got.List())
		}
	})
}

func TestDeleteRole(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	unused, held := newID(), newID()
	exec(t, pool, `INSERT INTO roles (id, name, scope) VALUES (?1, 'Unused', 'department'), (?2, 'Held', 'department')`, unused, held)
	u, d := newID(), newID()
	exec(t, pool, `INSERT INTO users (id, username, display_name) VALUES (?1, ?1, 'T')`, u)
	exec(t, pool, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'IT', 'it', 'IT')`, d)
	exec(t, pool, `INSERT INTO memberships (user_id, department_id, role_id) VALUES (?1, ?2, ?3)`, u, d, held)

	tests := []struct {
		name    string
		id      uuid.UUID
		wantErr error
	}{
		{"built-in technician", roleID(t, pool, rbac.RoleTechnician), rbac.ErrBuiltinRole},
		{"built-in system admin", roleID(t, pool, rbac.RoleSystemAdmin), rbac.ErrBuiltinRole},
		{"custom role still held", held, rbac.ErrRoleInUse},
		{"unused custom role", unused, nil},
		{"already deleted", unused, rbac.ErrRoleNotFound},
		{"unknown", newID(), rbac.ErrRoleNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := store.DeleteRole(ctx, testActor, tt.id); !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestRequireMFA(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	requireMFA := func(key string) bool {
		t.Helper()
		var v bool
		if err := pool.QueryRowContext(ctx, `SELECT require_mfa FROM roles WHERE key = ?1`, key).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	t.Run("initial values", func(t *testing.T) {
		for _, r := range rbac.BuiltinRoles() {
			if got := requireMFA(r.Key); got != (r.Key == rbac.RoleSystemAdmin) {
				t.Errorf("%s require_mfa = %v", r.Key, got)
			}
		}
	})

	t.Run("settable on the locked system admin role", func(t *testing.T) {
		if err := store.SetRequireMFA(ctx, testActor, roleID(t, pool, rbac.RoleSystemAdmin), false); err != nil {
			t.Fatal(err)
		}
		if requireMFA(rbac.RoleSystemAdmin) {
			t.Error("not changed")
		}
	})

	t.Run("admin's setting survives restart", func(t *testing.T) {
		if err := store.SetRequireMFA(ctx, testActor, roleID(t, pool, rbac.RoleTechnician), true); err != nil {
			t.Fatal(err)
		}
		if err := store.EnsureBuiltinRoles(ctx); err != nil {
			t.Fatal(err)
		}
		if requireMFA(rbac.RoleSystemAdmin) || !requireMFA(rbac.RoleTechnician) {
			t.Error("EnsureBuiltinRoles overwrote require_mfa")
		}
	})

	t.Run("unknown role", func(t *testing.T) {
		if err := store.SetRequireMFA(ctx, testActor, newID(), true); !errors.Is(err, rbac.ErrRoleNotFound) {
			t.Fatalf("err = %v", err)
		}
	})
}

// Permission changes are audited; refused changes leave no entry.
func TestRoleChangesAreAudited(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	actions := func() []string {
		t.Helper()
		rows, err := pool.QueryContext(ctx, `SELECT action || ':' || actor_username FROM audit_log ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var a string
			_ = rows.Scan(&a)
			out = append(out, a)
		}
		return out
	}
	custom := newID()
	exec(t, pool, `INSERT INTO roles (id, name, scope) VALUES (?1, 'Custom', 'department')`, custom)

	_ = store.UpdateRole(ctx, testActor, roleID(t, pool, rbac.RoleSystemAdmin), "x", nil) // locked: refused
	_ = store.UpdateRole(ctx, testActor, custom, "Custom", []rbac.Permission{"ticket.nope"})
	if err := store.UpdateRole(ctx, testActor, custom, "Custom", []rbac.Permission{rbac.TicketRead}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRequireMFA(ctx, testActor, custom, true); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteRole(ctx, testActor, custom); err != nil {
		t.Fatal(err)
	}
	want := []string{"role.updated:tester", "role.require_mfa_changed:tester", "role.deleted:tester"}
	if got := actions(); !slices.Equal(got, want) {
		t.Errorf("audit = %v, want %v", got, want)
	}
}

func TestCreateRole(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}

	triage, err := store.CreateRole(ctx, testActor, " Triage ", rbac.ScopeDepartment, []rbac.Permission{rbac.TicketRead, rbac.TicketAssign}, true)
	if err != nil || triage.Name != "Triage" || triage.BuiltIn || !triage.RequireMFA || len(triage.Permissions) != 2 {
		t.Fatalf("role = %+v, %v", triage, err)
	}
	if _, err := store.CreateRole(ctx, testActor, "Helpdesk lead", rbac.ScopeGlobal, []rbac.Permission{rbac.TicketRead, rbac.TicketReadInternal}, false); err != nil {
		t.Errorf("global role: %v", err)
	}

	invalid := []struct {
		name, field, roleName string
		scope                 rbac.Scope
		perms                 []rbac.Permission
	}{
		{"name clash with built-in", "name", "technician", rbac.ScopeDepartment, nil},
		{"blank name", "name", " ", rbac.ScopeDepartment, nil},
		{"global permission in department role", "permissions", "X", rbac.ScopeDepartment, []rbac.Permission{rbac.SystemAdmin}},
		{"unknown permission", "permissions", "Y", rbac.ScopeDepartment, []rbac.Permission{"ticket.nuke"}},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.CreateRole(ctx, testActor, tt.roleName, tt.scope, tt.perms, false)
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe[tt.field] == "" {
				t.Fatalf("err = %v, want field error on %s", err, tt.field)
			}
		})
	}
	var n int
	_ = pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'role.created'`).Scan(&n)
	if n != 2 {
		t.Errorf("role.created audited %d times, want 2", n)
	}
}

func TestGlobalRoleGrants(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	user := func(name string, active bool) uuid.UUID {
		id := newID()
		exec(t, pool, `INSERT INTO users (id, username, display_name, active) VALUES (?1, ?2, ?2, ?3)`, id, name, active)
		return id
	}
	admin, sam, gone := user("admin", true), user("sam", true), user("gone", true)
	adminRole, auditor, tech := roleID(t, pool, rbac.RoleSystemAdmin), roleID(t, pool, rbac.RoleAuditor), roleID(t, pool, rbac.RoleTechnician)
	root := audit.Actor{UserID: newID(), Username: "root"} // an actor who isn't one of these users
	if err := store.GrantGlobalRole(ctx, root, admin, adminRole); err != nil {
		t.Fatal(err)
	}

	t.Run("grant auditor", func(t *testing.T) {
		if err := store.GrantGlobalRole(ctx, root, sam, auditor); err != nil {
			t.Fatal(err)
		}
		if err := store.GrantGlobalRole(ctx, root, sam, auditor); err != nil {
			t.Fatalf("repeat grant: %v", err)
		}
		perms, _ := store.GlobalPermissionsFor(ctx, sam)
		if !perms.Has(rbac.TicketReadInternal) || perms.Has(rbac.TicketReply) {
			t.Errorf("auditor perms = %v", perms.List())
		}
		grants, _ := store.GlobalRolesFor(ctx, []uuid.UUID{sam, admin})
		if len(grants[sam]) != 1 || grants[sam][0].Key != rbac.RoleAuditor || len(grants[admin]) != 1 {
			t.Errorf("grants = %+v", grants)
		}
		var n int
		_ = pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.global_role_granted' AND target_id = ?1`, sam).Scan(&n)
		if n != 1 {
			t.Errorf("grant audited %d times, want 1 (repeat is a no-op)", n)
		}
	})

	refusals := []struct {
		name string
		do   func() error
		want error
	}{
		{"grant a department role", func() error { return store.GrantGlobalRole(ctx, root, sam, tech) }, validate.FieldErrors{}},
		{"grant to yourself", func() error { return store.GrantGlobalRole(ctx, audit.Actor{UserID: sam}, sam, adminRole) }, rbac.ErrSelf},
		{"revoke your own", func() error { return store.RevokeGlobalRole(ctx, audit.Actor{UserID: admin}, admin, adminRole) }, rbac.ErrSelf},
		{"unknown user", func() error { return store.GrantGlobalRole(ctx, root, newID(), auditor) }, rbac.ErrUserNotFound},
		{"unknown role", func() error { return store.GrantGlobalRole(ctx, root, sam, newID()) }, rbac.ErrRoleNotFound},
		{"revoke the last admin", func() error { return store.RevokeGlobalRole(ctx, root, admin, adminRole) }, rbac.ErrLastAdmin},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.do()
			var fe validate.FieldErrors
			if errors.As(tt.want, &fe) {
				if !errors.As(err, &fe) {
					t.Fatalf("err = %v, want field error", err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}

	t.Run("a deactivated admin doesn't count", func(t *testing.T) {
		if err := store.GrantGlobalRole(ctx, root, gone, adminRole); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `UPDATE users SET active = false WHERE id = ?1`, gone)
		if err := store.RevokeGlobalRole(ctx, root, admin, adminRole); !errors.Is(err, rbac.ErrLastAdmin) {
			t.Fatalf("err = %v", err)
		}
		// Revoking it from the inactive one is fine.
		if err := store.RevokeGlobalRole(ctx, root, gone, adminRole); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("two admins revoking each other at once", func(t *testing.T) {
		if err := store.GrantGlobalRole(ctx, root, sam, adminRole); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Go(func() { errs[0] = store.RevokeGlobalRole(ctx, audit.Actor{UserID: admin}, sam, adminRole) })
		wg.Go(func() { errs[1] = store.RevokeGlobalRole(ctx, audit.Actor{UserID: sam}, admin, adminRole) })
		wg.Wait()
		ok, last := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, rbac.ErrLastAdmin):
				last++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}
		if ok != 1 || last != 1 {
			t.Errorf("succeeded=%d refused=%d, want 1 and 1", ok, last)
		}
	})
}
