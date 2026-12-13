// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package rbac defines Linnet's permissions and roles and resolves what a
// user may do in a department.
//
// Handlers check permissions, never role names. A role is only a named set
// of permissions; admins can clone and edit roles, but the permission
// strings themselves are fixed by this package.
package rbac

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Permission is a capability string such as "ticket.reply".
type Permission string

// Scope says where a permission or role applies.
type Scope string

const (
	// ScopeDepartment applies within one department, through a membership.
	ScopeDepartment Scope = "department"
	// ScopeGlobal applies to the whole instance, through a global role.
	// Department permissions in a global role apply in every department.
	ScopeGlobal Scope = "global"
)

// Department permissions.
const (
	TicketCreate       Permission = "ticket.create"        // raise tickets
	TicketReadOwn      Permission = "ticket.read_own"      // read tickets you requested (public messages only)
	TicketReplyOwn     Permission = "ticket.reply_own"     // reply publicly on tickets you requested
	TicketRead         Permission = "ticket.read"          // read every ticket in the department (public messages)
	TicketReadInternal Permission = "ticket.read_internal" // see internal notes
	TicketReply        Permission = "ticket.reply"         // reply publicly on any ticket
	TicketNote         Permission = "ticket.note"          // write internal notes
	TicketUpdate       Permission = "ticket.update"        // change status, priority, due date, category, title
	TicketAssign       Permission = "ticket.assign"        // change the assignee
	RecurringManage    Permission = "recurring.manage"     // manage ticket templates and recurring schedules
	DeptAdmin          Permission = "dept.admin"           // manage members, group mappings and settings

	KBReadInternal Permission = "kb.read_internal" // read internal knowledge base articles
	KBWrite        Permission = "kb.write"         // write and edit articles
	KBPublish      Permission = "kb.publish"       // publish articles
	ChangeRead     Permission = "change.read"      // read change requests
	ChangeCreate   Permission = "change.create"    // raise change requests
	ChangeApprove  Permission = "change.approve"   // approve or reject changes
	ChangeManage   Permission = "change.manage"    // manage changes and change templates
)

// Global permissions.
const (
	// SystemAdmin manages departments, users, auth providers and global
	// roles, and implies every department permission everywhere.
	SystemAdmin Permission = "system.admin"
)

var scopes = map[Permission]Scope{
	TicketCreate:       ScopeDepartment,
	TicketReadOwn:      ScopeDepartment,
	TicketReplyOwn:     ScopeDepartment,
	TicketRead:         ScopeDepartment,
	TicketReadInternal: ScopeDepartment,
	TicketReply:        ScopeDepartment,
	TicketNote:         ScopeDepartment,
	TicketUpdate:       ScopeDepartment,
	TicketAssign:       ScopeDepartment,
	RecurringManage:    ScopeDepartment,
	DeptAdmin:          ScopeDepartment,
	KBReadInternal:     ScopeDepartment,
	KBWrite:            ScopeDepartment,
	KBPublish:          ScopeDepartment,
	ChangeRead:         ScopeDepartment,
	ChangeCreate:       ScopeDepartment,
	ChangeApprove:      ScopeDepartment,
	ChangeManage:       ScopeDepartment,
	SystemAdmin:        ScopeGlobal,
}

// implies lists the permissions each permission directly grants. The closure
// is applied when a Set is built, so a role can never hold an incoherent
// combination such as writing notes without being able to read them.
var implies = map[Permission][]Permission{
	TicketRead:         {TicketReadOwn},
	TicketReadInternal: {TicketRead},
	TicketReply:        {TicketRead, TicketReplyOwn},
	TicketNote:         {TicketReadInternal},
	TicketUpdate:       {TicketRead},
	TicketAssign:       {TicketRead},
	KBWrite:            {KBReadInternal},
	KBPublish:          {KBWrite},
	ChangeCreate:       {ChangeRead},
	ChangeApprove:      {ChangeRead},
	ChangeManage:       {ChangeRead},
	SystemAdmin:        DepartmentPermissions(),
}

// Implies returns the permissions p grants directly (not the closure),
// sorted. The UI shows them so admins see why a box is already ticked.
func (p Permission) Implies() []Permission {
	out := slices.Clone(implies[p])
	slices.Sort(out)
	return out
}

// All returns every known permission, sorted.
func All() []Permission {
	out := make([]Permission, 0, len(scopes))
	for p := range scopes {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// DepartmentPermissions returns every department-scoped permission, sorted.
func DepartmentPermissions() []Permission {
	var out []Permission
	for p, s := range scopes {
		if s == ScopeDepartment {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// Known reports whether p is a defined permission.
func (p Permission) Known() bool {
	_, ok := scopes[p]
	return ok
}

// Scope returns the permission's scope; "" if unknown.
func (p Permission) Scope() Scope { return scopes[p] }

// Set is an immutable set of permissions with implications applied.
// The zero value is the empty set.
type Set struct {
	m map[Permission]struct{}
}

// NewSet builds a Set from raw permission strings, applying implications.
// Unknown strings (for example from a newer release after a rollback) are
// ignored, so they can never grant anything.
func NewSet[S ~string](perms ...S) Set {
	s := Set{m: make(map[Permission]struct{}, len(perms))}
	var add func(Permission)
	add = func(p Permission) {
		if _, seen := s.m[p]; seen || !p.Known() {
			return
		}
		s.m[p] = struct{}{}
		for _, q := range implies[p] {
			add(q)
		}
	}
	for _, p := range perms {
		add(Permission(p))
	}
	return s
}

// Has reports whether the set grants p.
func (s Set) Has(p Permission) bool {
	_, ok := s.m[p]
	return ok
}

// Empty reports whether the set grants nothing.
func (s Set) Empty() bool { return len(s.m) == 0 }

// Union returns a set granting everything in s or o.
func (s Set) Union(o Set) Set {
	out := Set{m: make(map[Permission]struct{}, len(s.m)+len(o.m))}
	for p := range s.m {
		out.m[p] = struct{}{}
	}
	for p := range o.m {
		out.m[p] = struct{}{}
	}
	return out
}

// List returns the permissions in the set, sorted.
func (s Set) List() []Permission {
	out := make([]Permission, 0, len(s.m))
	for p := range s.m {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// ErrInvalidPermissions is returned by Validate.
var ErrInvalidPermissions = errors.New("invalid permissions")

// Validate checks a role definition before it is stored: every permission
// must be known, without duplicates, and a department role may not contain
// global permissions.
func Validate[S ~string](scope Scope, perms []S) error {
	if scope != ScopeDepartment && scope != ScopeGlobal {
		return fmt.Errorf("%w: unknown role scope %q", ErrInvalidPermissions, scope)
	}
	var problems []string
	seen := make(map[Permission]bool, len(perms))
	for _, raw := range perms {
		p := Permission(raw)
		switch {
		case !p.Known():
			problems = append(problems, fmt.Sprintf("unknown permission %q", p))
		case seen[p]:
			problems = append(problems, fmt.Sprintf("duplicate permission %q", p))
		case scope == ScopeDepartment && p.Scope() == ScopeGlobal:
			problems = append(problems, fmt.Sprintf("global permission %q in a department role", p))
		}
		seen[p] = true
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidPermissions, strings.Join(problems, "; "))
	}
	return nil
}
