// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package departments_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

type env struct {
	t     *testing.T
	pool  *store.DB
	svc   *departments.Service
	actor audit.Actor
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := storetest.New(t)
	ctx := context.Background()
	if err := rbac.NewStore(pool).EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, pool: pool, svc: departments.NewService(pool, nil)}
	e.actor = audit.Actor{UserID: e.user("admin"), Username: "admin"}
	return e
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.ExecContext(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

func (e *env) user(name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO users (id, username, display_name) VALUES (?1, ?2, ?2)`, id, name)
	return id
}

func (e *env) role(key string) uuid.UUID {
	var id uuid.UUID
	if err := e.pool.QueryRowContext(context.Background(), `SELECT id FROM roles WHERE key = ?1`, key).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) dept(name, slug, prefix string) departments.Department {
	e.t.Helper()
	d, err := e.svc.Create(context.Background(), e.actor, departments.Input{Name: name, Slug: slug, TicketPrefix: prefix})
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) audited(action string) int {
	var n int
	_ = e.pool.QueryRowContext(context.Background(), `SELECT count(*) FROM audit_log WHERE action = ?1`, action).Scan(&n)
	return n
}

func fieldErr(t *testing.T, err error, field string) {
	t.Helper()
	var fe validate.FieldErrors
	if !errors.As(err, &fe) || fe[field] == "" {
		t.Fatalf("err = %v, want field error on %s", err, field)
	}
}

func ptr[T any](v T) *T { return &v }

func TestCreateAndUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	it := e.dept("  IT  ", "it", "IT")
	if it.Name != "IT" || it.AutoCloseDays != 7 || it.Archived || it.HasTickets {
		t.Errorf("department = %+v", it)
	}
	if e.audited("department.created") != 1 {
		t.Error("creation not audited")
	}

	t.Run("validation and clashes", func(t *testing.T) {
		_, err := e.svc.Create(ctx, e.actor, departments.Input{Name: "", Slug: "Bad Slug", TicketPrefix: "it"})
		fieldErr(t, err, "slug")
		fieldErr(t, err, "ticket_prefix")
		fieldErr(t, err, "name")
		_, err = e.svc.Create(ctx, e.actor, departments.Input{Name: "IT 2", Slug: "it", TicketPrefix: "IT2"})
		fieldErr(t, err, "slug")
		_, err = e.svc.Create(ctx, e.actor, departments.Input{Name: "IT 2", Slug: "it-2", TicketPrefix: "IT"})
		fieldErr(t, err, "ticket_prefix")
	})

	t.Run("department admin may only change settings", func(t *testing.T) {
		if _, err := e.svc.Update(ctx, e.actor, false, it.ID, departments.Patch{Name: ptr("Tech")}); !errors.Is(err, departments.ErrForbidden) {
			t.Fatalf("err = %v", err)
		}
		got, err := e.svc.Update(ctx, e.actor, false, it.ID, departments.Patch{AutoCloseDays: ptr(14)})
		if err != nil || got.AutoCloseDays != 14 {
			t.Fatalf("got %+v, %v", got, err)
		}
		_, err = e.svc.Update(ctx, e.actor, false, it.ID, departments.Patch{AutoCloseDays: ptr(0)})
		fieldErr(t, err, "auto_close_days")
	})

	t.Run("system admin renames", func(t *testing.T) {
		got, err := e.svc.Update(ctx, e.actor, true, it.ID, departments.Patch{Name: ptr("IT Services"), Slug: ptr("it-services"), TicketPrefix: ptr("ITS")})
		if err != nil || got.Name != "IT Services" || got.Slug != "it-services" || got.TicketPrefix != "ITS" {
			t.Fatalf("got %+v, %v", got, err)
		}
		if e.audited("department.updated") != 2 {
			t.Errorf("updates audited %d times, want 2", e.audited("department.updated"))
		}
	})

	t.Run("prefix locked once tickets exist", func(t *testing.T) {
		e.exec(`INSERT INTO ticket_counters (department_id, last_number) VALUES (?1, 1)`, it.ID)
		if _, err := e.svc.Update(ctx, e.actor, true, it.ID, departments.Patch{TicketPrefix: ptr("IT")}); !errors.Is(err, departments.ErrPrefixLocked) {
			t.Fatalf("err = %v", err)
		}
		if _, err := e.svc.Update(ctx, e.actor, true, it.ID, departments.Patch{Name: ptr("IT")}); err != nil {
			t.Errorf("rename still allowed: %v", err)
		}
	})

	t.Run("archive and restore", func(t *testing.T) {
		if err := e.svc.SetArchived(ctx, e.actor, it.ID, true); err != nil {
			t.Fatal(err)
		}
		if d, _ := e.svc.Get(ctx, it.ID); !d.Archived {
			t.Error("not archived")
		}
		active, _ := e.svc.ListAll(ctx, false)
		all, _ := e.svc.ListAll(ctx, true)
		if len(active) != 0 || len(all) != 1 {
			t.Errorf("active=%d all=%d", len(active), len(all))
		}
		if err := e.svc.SetArchived(ctx, e.actor, it.ID, false); err != nil {
			t.Fatal(err)
		}
		if e.audited("department.archived") != 1 || e.audited("department.restored") != 1 {
			t.Error("archive/restore not audited")
		}
		if err := e.svc.SetArchived(ctx, e.actor, uuid.Must(uuid.NewV7()), true); !errors.Is(err, departments.ErrNotFound) {
			t.Errorf("unknown: %v", err)
		}
	})
}

func TestMembers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	it := e.dept("IT", "it", "IT")
	sam := e.user("Sam")
	tech, requester, sysAdmin := e.role(rbac.RoleTechnician), e.role(rbac.RoleRequester), e.role(rbac.RoleSystemAdmin)

	m, err := e.svc.AddMember(ctx, e.actor, it.ID, "SAM", tech)
	if err != nil || m.UserID != sam || m.RoleKey != rbac.RoleTechnician || m.Source != "manual" {
		t.Fatalf("add = %+v, %v", m, err)
	}

	tests := []struct {
		name string
		do   func() error
		want error
	}{
		{"add twice", func() error { _, err := e.svc.AddMember(ctx, e.actor, it.ID, "sam", tech); return err }, departments.ErrAlreadyMember},
		{"add yourself", func() error { _, err := e.svc.AddMember(ctx, e.actor, it.ID, "admin", tech); return err }, departments.ErrSelf},
		{"change your own role", func() error { _, err := e.svc.SetMemberRole(ctx, e.actor, it.ID, e.actor.UserID, tech); return err }, departments.ErrSelf},
		{"remove yourself", func() error { return e.svc.RemoveMember(ctx, e.actor, it.ID, e.actor.UserID) }, departments.ErrSelf},
		{"change a non-member", func() error {
			_, err := e.svc.SetMemberRole(ctx, e.actor, it.ID, uuid.Must(uuid.NewV7()), tech)
			return err
		}, departments.ErrNotMember},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.do(); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}

	t.Run("unknown user", func(t *testing.T) {
		_, err := e.svc.AddMember(ctx, e.actor, it.ID, "nobody", tech)
		fieldErr(t, err, "username")
	})
	t.Run("global role refused", func(t *testing.T) {
		e.user("alex")
		_, err := e.svc.AddMember(ctx, e.actor, it.ID, "alex", sysAdmin)
		fieldErr(t, err, "role_id")
	})

	t.Run("group-synced membership becomes manual when changed", func(t *testing.T) {
		e.exec(`UPDATE memberships SET source = 'group_sync' WHERE user_id = ?1`, sam)
		m, err := e.svc.SetMemberRole(ctx, e.actor, it.ID, sam, requester)
		if err != nil || m.RoleKey != rbac.RoleRequester || m.Source != "manual" {
			t.Fatalf("got %+v, %v", m, err)
		}
	})

	t.Run("remove", func(t *testing.T) {
		if err := e.svc.RemoveMember(ctx, e.actor, it.ID, sam); err != nil {
			t.Fatal(err)
		}
		if ms, _ := e.svc.Members(ctx, it.ID); len(ms) != 0 {
			t.Errorf("members = %v", ms)
		}
		if err := e.svc.RemoveMember(ctx, e.actor, it.ID, sam); !errors.Is(err, departments.ErrNotMember) {
			t.Errorf("second remove: %v", err)
		}
	})

	for _, a := range []string{"department.member_added", "department.member_role_changed", "department.member_removed"} {
		if e.audited(a) != 1 {
			t.Errorf("%s audited %d times", a, e.audited(a))
		}
	}
}

func TestCategoriesService(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	it, fac := e.dept("IT", "it", "IT"), e.dept("Facilities", "facilities", "FAC")

	hw, err := e.svc.CreateCategory(ctx, e.actor, it.ID, " Hardware ")
	if err != nil || hw.Name != "Hardware" {
		t.Fatalf("create = %+v, %v", hw, err)
	}
	_, err = e.svc.CreateCategory(ctx, e.actor, it.ID, "HARDWARE")
	fieldErr(t, err, "name")
	if _, err := e.svc.CreateCategory(ctx, e.actor, fac.ID, "Hardware"); err != nil {
		t.Errorf("same name in another department: %v", err)
	}
	if _, err := e.svc.UpdateCategory(ctx, e.actor, fac.ID, hw.ID, ptr("x"), nil); !errors.Is(err, departments.ErrNotFound) {
		t.Errorf("edit via another department: %v", err)
	}

	got, err := e.svc.UpdateCategory(ctx, e.actor, it.ID, hw.ID, ptr("Devices"), ptr(true))
	if err != nil || got.Name != "Devices" || !got.Archived {
		t.Fatalf("update = %+v, %v", got, err)
	}
	if cs, _ := e.svc.Categories(ctx, it.ID, false); len(cs) != 0 {
		t.Errorf("archived category listed: %v", cs)
	}
	if cs, _ := e.svc.Categories(ctx, it.ID, true); len(cs) != 1 {
		t.Errorf("archived category missing with include: %v", cs)
	}
}

func TestTagsService(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	it, fac := e.dept("IT", "it", "IT"), e.dept("Facilities", "facilities", "FAC")

	vip, err := e.svc.CreateTag(ctx, e.actor, it.ID, " VIP ", "")
	if err != nil || vip.Name != "VIP" || vip.Colour != "grey" {
		t.Fatalf("create = %+v, %v", vip, err)
	}
	for _, tc := range []struct{ name, colour, field string }{
		{"vip", "red", "name"},        // case-insensitive duplicate
		{"", "red", "name"},           // blank
		{"a,b", "red", "name"},        // breaks tag:a,b
		{`say "hi"`, "red", "name"},   // breaks quoting
		{"fine", "#ff0000", "colour"}, // palette keys only
		{strings.Repeat("x", departments.MaxTagNameLen+1), "red", "name"},
	} {
		_, err := e.svc.CreateTag(ctx, e.actor, it.ID, tc.name, tc.colour)
		fieldErr(t, err, tc.field)
	}
	if _, err := e.svc.CreateTag(ctx, e.actor, fac.ID, "VIP", "purple"); err != nil {
		t.Errorf("same name in another department: %v", err)
	}
	if _, err := e.svc.UpdateTag(ctx, e.actor, fac.ID, vip.ID, departments.TagPatch{Name: ptr("x")}); !errors.Is(err, departments.ErrNotFound) {
		t.Errorf("edit via another department: %v", err)
	}

	got, err := e.svc.UpdateTag(ctx, e.actor, it.ID, vip.ID, departments.TagPatch{Name: ptr("Priority customer"), Colour: ptr("purple"), Archived: ptr(true)})
	if err != nil || got.Name != "Priority customer" || got.Colour != "purple" || !got.Archived {
		t.Fatalf("update = %+v, %v", got, err)
	}
	_, err = e.svc.UpdateTag(ctx, e.actor, it.ID, vip.ID, departments.TagPatch{Colour: ptr("mauve")})
	fieldErr(t, err, "colour")
	if ts, _ := e.svc.Tags(ctx, it.ID, false); len(ts) != 0 {
		t.Errorf("archived tag listed: %v", ts)
	}
	if ts, _ := e.svc.Tags(ctx, it.ID, true); len(ts) != 1 {
		t.Errorf("archived tag missing with include: %v", ts)
	}
	var n int
	if err := e.pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('department.tag_created', 'department.tag_updated')`).Scan(&n); err != nil || n != 3 {
		t.Errorf("audit entries = %d, %v", n, err)
	}
}

func TestGroupMappings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	it := e.dept("IT", "it", "IT")
	ldap, oidc := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO auth_providers (id, kind, name) VALUES (?1, 'ldap', 'Zentyal'), (?2, 'oidc', 'Entra')`, ldap, oidc)
	tech, admin, sysAdmin := e.role(rbac.RoleTechnician), e.role(rbac.RoleDepartmentAdmin), e.role(rbac.RoleSystemAdmin)

	techs, err := e.svc.CreateGroupMapping(ctx, e.actor, it.ID, departments.MappingInput{ProviderID: ldap, GroupName: "IT Techs", RoleID: tech, Precedence: 10})
	if err != nil || techs.ProviderName != "Zentyal" || techs.RoleName != "Technician" {
		t.Fatalf("create = %+v, %v", techs, err)
	}
	admins, err := e.svc.CreateGroupMapping(ctx, e.actor, it.ID, departments.MappingInput{ProviderID: ldap, GroupName: "IT Admins", RoleID: admin, Precedence: 20})
	if err != nil {
		t.Fatal(err)
	}

	invalid := []struct {
		name, field string
		in          departments.MappingInput
	}{
		{"same precedence for the same provider", "precedence", departments.MappingInput{ProviderID: ldap, GroupName: "Other", RoleID: tech, Precedence: 10}},
		{"same group twice", "group_name", departments.MappingInput{ProviderID: ldap, GroupName: "IT Techs", RoleID: tech, Precedence: 30}},
		{"unknown provider", "provider_id", departments.MappingInput{ProviderID: uuid.Must(uuid.NewV7()), GroupName: "x", RoleID: tech, Precedence: 1}},
		{"global role", "role_id", departments.MappingInput{ProviderID: ldap, GroupName: "x", RoleID: sysAdmin, Precedence: 1}},
		{"blank group", "group_name", departments.MappingInput{ProviderID: ldap, GroupName: " ", RoleID: tech, Precedence: 1}},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.svc.CreateGroupMapping(ctx, e.actor, it.ID, tt.in)
			fieldErr(t, err, tt.field)
		})
	}
	t.Run("same precedence on another provider is fine", func(t *testing.T) {
		if _, err := e.svc.CreateGroupMapping(ctx, e.actor, it.ID, departments.MappingInput{ProviderID: oidc, GroupName: "it-techs", RoleID: tech, Precedence: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("listed highest precedence first per provider", func(t *testing.T) {
		ms, _ := e.svc.GroupMappings(ctx, it.ID)
		var zentyal []string
		for _, m := range ms {
			if m.ProviderID == ldap {
				zentyal = append(zentyal, m.GroupName)
			}
		}
		if len(zentyal) != 2 || zentyal[0] != "IT Admins" {
			t.Errorf("order = %v", zentyal)
		}
	})

	t.Run("update and delete", func(t *testing.T) {
		got, err := e.svc.UpdateGroupMapping(ctx, e.actor, it.ID, techs.ID, "IT Technicians", tech, 5)
		if err != nil || got.GroupName != "IT Technicians" || got.Precedence != 5 {
			t.Fatalf("update = %+v, %v", got, err)
		}
		_, err = e.svc.UpdateGroupMapping(ctx, e.actor, it.ID, techs.ID, "IT Technicians", tech, 20)
		fieldErr(t, err, "precedence")
		if err := e.svc.DeleteGroupMapping(ctx, e.actor, it.ID, admins.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.DeleteGroupMapping(ctx, e.actor, it.ID, admins.ID); !errors.Is(err, departments.ErrNotFound) {
			t.Errorf("second delete: %v", err)
		}
	})
}

func TestReorderGroupMappings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	it, fac := e.dept("IT", "it", "IT"), e.dept("Facilities", "fac", "FAC")
	ldap, oidc := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO auth_providers (id, kind, name) VALUES (?1, 'ldap', 'Zentyal'), (?2, 'oidc', 'Entra')`, ldap, oidc)
	tech := e.role(rbac.RoleTechnician)
	add := func(d uuid.UUID, p uuid.UUID, group string, prec int) uuid.UUID {
		m, err := e.svc.CreateGroupMapping(ctx, e.actor, d, departments.MappingInput{ProviderID: p, GroupName: group, RoleID: tech, Precedence: prec})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	a, b, c := add(it.ID, ldap, "A", 1), add(it.ID, ldap, "B", 2), add(it.ID, ldap, "C", 3)
	other := add(it.ID, oidc, "X", 1)
	elsewhere := add(fac.ID, ldap, "A", 1)
	order := func(d, p uuid.UUID) []string {
		ms, _ := e.svc.GroupMappings(ctx, d)
		var out []string
		for _, m := range ms {
			if m.ProviderID == p {
				out = append(out, fmt.Sprintf("%s=%d", m.GroupName, m.Precedence))
			}
		}
		return out
	}

	// A full swap, which one-at-a-time updates couldn't do.
	if err := e.svc.ReorderGroupMappings(ctx, e.actor, it.ID, ldap, []uuid.UUID{a, b, c}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(order(it.ID, ldap)); got != "[A=3 B=2 C=1]" {
		t.Errorf("order = %s", got)
	}

	for _, tc := range []struct {
		name string
		dept uuid.UUID
		ids  []uuid.UUID
	}{
		{"missing one", it.ID, []uuid.UUID{a, b}},
		{"repeated", it.ID, []uuid.UUID{a, b, b}},
		{"another provider's mapping", it.ID, []uuid.UUID{a, b, other}},
		{"another department's mapping", it.ID, []uuid.UUID{a, b, elsewhere}},
		{"none at all", it.ID, nil},
		{"through another department", fac.ID, []uuid.UUID{a, b, c}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := e.svc.ReorderGroupMappings(ctx, e.actor, tc.dept, ldap, tc.ids)
			fieldErr(t, err, "ids")
			if got := fmt.Sprint(order(it.ID, ldap)); got != "[A=3 B=2 C=1]" {
				t.Errorf("changed anyway: %s", got)
			}
		})
	}
	if got := fmt.Sprint(order(fac.ID, ldap), order(it.ID, oidc)); got != "[A=1] [X=1]" {
		t.Errorf("others changed: %s", got)
	}
}
