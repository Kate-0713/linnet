// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import "slices"

// TokenScope limits what an API token may do (ADR 20). A token's
// effective permissions are its scopes' permissions intersected with the
// owner's live permissions, on every request, so a token never exceeds
// its owner and loses access the moment the owner does.
type TokenScope string

// Token scopes. Strings are part of the API: don't rename them.
const (
	ScopeTicketsRead      TokenScope = "tickets:read"
	ScopeTicketsWrite     TokenScope = "tickets:write"
	ScopeRecurringWrite   TokenScope = "recurring:write"
	ScopeKBRead           TokenScope = "kb:read"
	ScopeKBWrite          TokenScope = "kb:write"
	ScopeChangesRead      TokenScope = "changes:read"
	ScopeChangesWrite     TokenScope = "changes:write"
	ScopeDepartmentsAdmin TokenScope = "departments:admin"
	ScopeAdmin            TokenScope = "admin"
)

var tokenScopes = map[TokenScope][]Permission{
	ScopeTicketsRead: {TicketReadOwn, TicketRead, TicketReadInternal},
	ScopeTicketsWrite: {
		TicketReadOwn, TicketRead, TicketReadInternal,
		TicketCreate, TicketReplyOwn, TicketReply, TicketNote, TicketUpdate, TicketAssign,
	},
	ScopeRecurringWrite: {RecurringManage},
	ScopeKBRead:         {KBReadInternal},
	ScopeKBWrite:        {KBReadInternal, KBWrite, KBPublish},
	ScopeChangesRead:    {ChangeRead},
	// No change.approve: a leaked or scripted token must not be able to
	// approve a change.
	ScopeChangesWrite:     {ChangeRead, ChangeCreate, ChangeManage},
	ScopeDepartmentsAdmin: {DeptAdmin},
	ScopeAdmin:            {SystemAdmin},
}

// TokenScopes lists the scopes in a stable order, for the UI and docs.
func TokenScopes() []TokenScope {
	return []TokenScope{
		ScopeTicketsRead, ScopeTicketsWrite, ScopeRecurringWrite,
		ScopeKBRead, ScopeKBWrite, ScopeChangesRead, ScopeChangesWrite,
		ScopeDepartmentsAdmin, ScopeAdmin,
	}
}

// Known reports whether s is a token scope.
func (s TokenScope) Known() bool {
	_, ok := tokenScopes[s]
	return ok
}

// AllowedBy returns the permissions a token with these scopes may use, at
// most. Unlike NewSet it applies no implications: admin allows
// system.admin itself, not every department permission, so an admin-only
// token can't read tickets.
func AllowedBy(scopes []TokenScope) Set {
	out := Set{m: map[Permission]struct{}{}}
	for _, s := range scopes {
		for _, p := range tokenScopes[s] {
			out.m[p] = struct{}{}
		}
	}
	return out
}

// Intersect returns a set granting what both s and o grant. Both are
// closed under implication (or, for AllowedBy, a plain cap), and the
// result only ever narrows s.
func (s Set) Intersect(o Set) Set {
	out := Set{m: make(map[Permission]struct{}, min(len(s.m), len(o.m)))}
	for p := range s.m {
		if _, ok := o.m[p]; ok {
			out.m[p] = struct{}{}
		}
	}
	return out
}

// SortScopes sorts and de-duplicates scopes in TokenScopes order.
func SortScopes(in []TokenScope) []TokenScope {
	var out []TokenScope
	for _, s := range TokenScopes() {
		if slices.Contains(in, s) {
			out = append(out, s)
		}
	}
	return out
}
