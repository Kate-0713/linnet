// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

func TestV3Implications(t *testing.T) {
	t.Parallel()
	tests := []struct {
		have rbac.Permission
		want []rbac.Permission
	}{
		{rbac.KBReadInternal, []rbac.Permission{rbac.KBReadInternal}},
		{rbac.KBWrite, []rbac.Permission{rbac.KBReadInternal, rbac.KBWrite}},
		{rbac.KBPublish, []rbac.Permission{rbac.KBPublish, rbac.KBReadInternal, rbac.KBWrite}},
		{rbac.ChangeRead, []rbac.Permission{rbac.ChangeRead}},
		{rbac.ChangeCreate, []rbac.Permission{rbac.ChangeCreate, rbac.ChangeRead}},
		{rbac.ChangeApprove, []rbac.Permission{rbac.ChangeApprove, rbac.ChangeRead}},
		{rbac.ChangeManage, []rbac.Permission{rbac.ChangeManage, rbac.ChangeRead}},
	}
	for _, tt := range tests {
		t.Run(string(tt.have), func(t *testing.T) {
			want := slices.Sorted(slices.Values(tt.want))
			if got := rbac.NewSet(tt.have).List(); !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

// The approver role may be given to a client, so it must never reach
// internal content or other people's tickets.
func TestChangeApproverSeesNothingInternal(t *testing.T) {
	t.Parallel()
	for _, r := range rbac.BuiltinRoles() {
		if r.Key != rbac.RoleChangeApprover {
			continue
		}
		set := rbac.NewSet(r.Permissions...)
		for _, p := range []rbac.Permission{rbac.TicketRead, rbac.TicketReadInternal, rbac.KBReadInternal} {
			if set.Has(p) {
				t.Errorf("change approver has %s", p)
			}
		}
		if !set.Has(rbac.ChangeApprove) {
			t.Error("change approver can't approve")
		}
		return
	}
	t.Fatal("no change approver role")
}

func TestNoTokenScopeApproves(t *testing.T) {
	t.Parallel()
	if rbac.AllowedBy(rbac.TokenScopes()).Has(rbac.ChangeApprove) {
		t.Error("a token scope allows change.approve")
	}
}

func TestReviewRole(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	// A custom role from before v3, as migration 21 leaves it.
	old := newID()
	exec(t, pool, `INSERT INTO roles (id, name, scope, permissions, reviewed_permissions)
		VALUES (?1, 'Triage', 'department', '["ticket.read"]',
		'["dept.admin","recurring.manage","system.admin","ticket.assign","ticket.create","ticket.note","ticket.read","ticket.read_internal","ticket.read_own","ticket.reply","ticket.reply_own","ticket.update"]')`, old)

	get := func() rbac.Role {
		t.Helper()
		r, err := store.GetRole(ctx, old)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	v3 := []rbac.Permission{
		rbac.ChangeApprove, rbac.ChangeCreate, rbac.ChangeManage, rbac.ChangeRead,
		rbac.KBPublish, rbac.KBReadInternal, rbac.KBWrite,
	}
	if got := get(); !slices.Equal(got.NewPermissions, v3) || len(got.Permissions) != 1 {
		t.Fatalf("new = %v, held = %v; want every v3 permission offered and none given", got.NewPermissions, got.Permissions)
	}

	p := func(ps ...rbac.Permission) []rbac.Permission { return ps }
	var fe validate.FieldErrors
	for name, in := range map[string][2][]rbac.Permission{
		"add something not on offer": {p(rbac.DeptAdmin), nil},
		"dismiss an unknown one":     {nil, p("nope")},
		"both add and dismiss":       {p(rbac.KBWrite), p(rbac.KBWrite)},
	} {
		if err := store.ReviewRole(ctx, testActor, old, in[0], in[1]); !errors.As(err, &fe) {
			t.Errorf("%s: err = %v, want a field error", name, err)
		}
	}

	if err := store.ReviewRole(ctx, testActor, old, p(rbac.KBWrite), p(rbac.ChangeApprove)); err != nil {
		t.Fatal(err)
	}
	got := get()
	if want := p(rbac.KBWrite, rbac.TicketRead); !slices.Equal(got.Permissions, want) {
		t.Errorf("permissions = %v, want %v", got.Permissions, want)
	}
	// kb.read_internal comes with kb.write; what wasn't decided stays on offer.
	if want := p(rbac.ChangeCreate, rbac.ChangeManage, rbac.ChangeRead, rbac.KBPublish); !slices.Equal(got.NewPermissions, want) {
		t.Errorf("new = %v, want %v", got.NewPermissions, want)
	}
	var n int
	if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'role.permissions_reviewed'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("audit rows = %d, %v; want 1", n, err)
	}

	if err := store.ReviewRole(ctx, testActor, roleID(t, pool, rbac.RoleTechnician), nil, nil); !errors.Is(err, rbac.ErrBuiltinRole) {
		t.Errorf("built-in: err = %v", err)
	}
	if err := store.ReviewRole(ctx, testActor, newID(), nil, nil); !errors.Is(err, rbac.ErrRoleNotFound) {
		t.Errorf("unknown role: err = %v", err)
	}
	roles, err := store.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r.BuiltIn && len(r.NewPermissions) > 0 {
			t.Errorf("built-in %s offers %v", r.Key, r.NewPermissions)
		}
	}
	created, err := store.CreateRole(ctx, testActor, "Fresh", rbac.ScopeDepartment, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(created.NewPermissions) != 0 {
		t.Errorf("a new role offers %v", created.NewPermissions)
	}
}
