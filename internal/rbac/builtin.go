// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

// BuiltinRole is a role shipped with Linnet. Built-in roles cannot be
// deleted. Admins can rename them and edit their permissions, except locked
// roles (System admin), which always match the code.
//
// On upgrade, changes to a definition are merged into the stored role (see
// mergeBuiltin), so admin edits survive and new permissions still arrive.
type BuiltinRole struct {
	Key         string
	Name        string
	Scope       Scope
	Permissions []Permission
	Locked      bool
	// RequireMFA is the initial require_mfa setting. Admins own it after
	// the role is created, so upgrades never change it.
	RequireMFA bool
}

// Built-in role keys.
const (
	RoleRequester       = "requester"
	RoleTechnician      = "technician"
	RoleDepartmentAdmin = "department_admin"
	RoleChangeApprover  = "change_approver"
	RoleSystemAdmin     = "system.admin"
	RoleAuditor         = "auditor"
)

// BuiltinRoles returns the built-in roles. Permissions are listed explicitly
// (not relying on implications) so the tests read as a spec.
func BuiltinRoles() []BuiltinRole {
	technician := []Permission{
		TicketCreate, TicketReadOwn, TicketReplyOwn,
		TicketRead, TicketReadInternal, TicketReply, TicketNote,
		TicketUpdate, TicketAssign,
		KBReadInternal, KBWrite, KBPublish,
		ChangeRead, ChangeCreate,
	}
	return []BuiltinRole{
		{
			Key:         RoleRequester,
			Name:        "Requester",
			Scope:       ScopeDepartment,
			Permissions: []Permission{TicketCreate, TicketReadOwn, TicketReplyOwn},
		},
		{
			Key:         RoleTechnician,
			Name:        "Technician",
			Scope:       ScopeDepartment,
			Permissions: technician,
		},
		{
			Key:   RoleDepartmentAdmin,
			Name:  "Department admin",
			Scope: ScopeDepartment,
			Permissions: append(append([]Permission{}, technician...),
				RecurringManage, DeptAdmin, ChangeApprove, ChangeManage),
		},
		{
			// A requester who can also sign off changes. It deliberately
			// has no internal notes, articles or other people's tickets, so
			// it is safe to give to a client.
			Key:   RoleChangeApprover,
			Name:  "Change approver",
			Scope: ScopeDepartment,
			Permissions: []Permission{
				TicketCreate, TicketReadOwn, TicketReplyOwn, ChangeRead, ChangeApprove,
			},
		},
		{
			Key:         RoleSystemAdmin,
			Name:        "System admin",
			Scope:       ScopeGlobal,
			Permissions: []Permission{SystemAdmin},
			// Locked so there is always one role that can recover any
			// misconfiguration.
			Locked:     true,
			RequireMFA: true,
		},
		{
			// Read-only across all departments, including internal notes.
			Key:         RoleAuditor,
			Name:        "Auditor",
			Scope:       ScopeGlobal,
			Permissions: []Permission{TicketReadOwn, TicketRead, TicketReadInternal, KBReadInternal, ChangeRead},
		},
	}
}

// lockedRole reports whether the built-in role with this key is locked.
func lockedRole(key string) bool {
	for _, r := range BuiltinRoles() {
		if r.Key == key {
			return r.Locked
		}
	}
	return false
}
