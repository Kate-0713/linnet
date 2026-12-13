// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNewSetAppliesImplications(t *testing.T) {
	tests := []struct {
		name  string
		perms []string
		want  []Permission
	}{
		{"empty", nil, []Permission{}},
		{"unknown ignored", []string{"ticket.delete_everything", ""}, []Permission{}},
		{"read implies read_own", []string{"ticket.read"}, []Permission{TicketRead, TicketReadOwn}},
		{"reply implies read and reply_own", []string{"ticket.reply"}, []Permission{TicketRead, TicketReadOwn, TicketReply, TicketReplyOwn}},
		{"note implies internal read", []string{"ticket.note"}, []Permission{TicketNote, TicketRead, TicketReadInternal, TicketReadOwn}},
		{"assign implies read", []string{"ticket.assign"}, []Permission{TicketAssign, TicketRead, TicketReadOwn}},
		{"update implies read", []string{"ticket.update"}, []Permission{TicketRead, TicketReadOwn, TicketUpdate}},
		{"reply_own grants no department-wide read", []string{"ticket.reply_own"}, []Permission{TicketReplyOwn}},
		{"dept.admin implies no ticket access", []string{"dept.admin"}, []Permission{DeptAdmin}},
		{"system.admin implies everything", []string{"system.admin"}, All()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewSet(tt.perms...).List()
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSetZeroValueAndUnion(t *testing.T) {
	var zero Set
	if !zero.Empty() || zero.Has(TicketRead) {
		t.Fatal("zero Set must be empty")
	}
	u := NewSet(TicketCreate).Union(NewSet(TicketRead))
	if got, want := u.List(), []Permission{TicketCreate, TicketRead, TicketReadOwn}; !slices.Equal(got, want) {
		t.Errorf("union = %v, want %v", got, want)
	}
	if got := zero.Union(zero); !got.Empty() {
		t.Error("union of empty sets not empty")
	}
}

func TestEveryPermissionHasAScope(t *testing.T) {
	for _, p := range All() {
		if s := p.Scope(); s != ScopeDepartment && s != ScopeGlobal {
			t.Errorf("%s has scope %q", p, s)
		}
		if !strings.Contains(string(p), ".") {
			t.Errorf("%s does not follow the area.action format", p)
		}
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		scope   Scope
		perms   []string
		wantErr string
	}{
		{"department role ok", ScopeDepartment, []string{"ticket.read", "ticket.reply"}, ""},
		{"empty role ok", ScopeDepartment, nil, ""},
		{"global role with department perms ok", ScopeGlobal, []string{"ticket.read", "system.admin"}, ""},
		{"unknown permission", ScopeDepartment, []string{"ticket.read", "ticket.nuke"}, `unknown permission "ticket.nuke"`},
		{"duplicate", ScopeDepartment, []string{"ticket.read", "ticket.read"}, `duplicate permission "ticket.read"`},
		{"global perm in department role", ScopeDepartment, []string{"system.admin"}, `global permission "system.admin" in a department role`},
		{"bad scope", Scope("tenant"), []string{"ticket.read"}, `unknown role scope "tenant"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.scope, tt.perms)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidPermissions) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// The effective permission set of every built-in role, after implications.
// Changing a built-in role changes access on every upgraded install, so any
// change here must be deliberate.
func TestBuiltinRoleEffectivePermissions(t *testing.T) {
	technician := []Permission{
		TicketAssign, TicketCreate, TicketNote, TicketRead, TicketReadInternal,
		TicketReadOwn, TicketReply, TicketReplyOwn, TicketUpdate,
	}
	technician = append([]Permission{ChangeCreate, ChangeRead, KBPublish, KBReadInternal, KBWrite}, technician...)
	want := map[string][]Permission{
		RoleRequester:  {TicketCreate, TicketReadOwn, TicketReplyOwn},
		RoleTechnician: technician,
		RoleDepartmentAdmin: {
			ChangeApprove, ChangeCreate, ChangeManage, ChangeRead, DeptAdmin, KBPublish, KBReadInternal, KBWrite,
			RecurringManage, TicketAssign, TicketCreate, TicketNote, TicketRead, TicketReadInternal, TicketReadOwn,
			TicketReply, TicketReplyOwn, TicketUpdate,
		},
		RoleChangeApprover: {ChangeApprove, ChangeRead, TicketCreate, TicketReadOwn, TicketReplyOwn},
		RoleSystemAdmin:    All(),
		RoleAuditor:        {ChangeRead, KBReadInternal, TicketRead, TicketReadInternal, TicketReadOwn},
	}
	roles := BuiltinRoles()
	if len(roles) != len(want) {
		t.Fatalf("%d built-in roles, want %d", len(roles), len(want))
	}
	for _, r := range roles {
		t.Run(r.Key, func(t *testing.T) {
			if err := Validate(r.Scope, r.Permissions); err != nil {
				t.Fatalf("invalid built-in role: %v", err)
			}
			if got := NewSet(r.Permissions...).List(); !slices.Equal(got, want[r.Key]) {
				t.Errorf("effective = %v\nwant        %v", got, want[r.Key])
			}
		})
	}
}

// Requesters must never see internal notes or other people's tickets.
func TestRequesterCannotSeeInternalOrOthers(t *testing.T) {
	for _, r := range BuiltinRoles() {
		if r.Key != RoleRequester {
			continue
		}
		s := NewSet(r.Permissions...)
		for _, p := range []Permission{TicketRead, TicketReadInternal, TicketNote, TicketReply, TicketAssign, TicketUpdate, DeptAdmin} {
			if s.Has(p) {
				t.Errorf("requester has %s", p)
			}
		}
		return
	}
	t.Fatal("requester role not defined")
}

// The auditor is read-only.
func TestAuditorIsReadOnly(t *testing.T) {
	for _, r := range BuiltinRoles() {
		if r.Key != RoleAuditor {
			continue
		}
		s := NewSet(r.Permissions...)
		for _, p := range []Permission{TicketCreate, TicketReplyOwn, TicketReply, TicketNote, TicketUpdate, TicketAssign, RecurringManage, DeptAdmin, SystemAdmin} {
			if s.Has(p) {
				t.Errorf("auditor has write permission %s", p)
			}
		}
		return
	}
	t.Fatal("auditor role not defined")
}
