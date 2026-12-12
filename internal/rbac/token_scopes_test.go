// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import (
	"slices"
	"testing"
)

func TestTokenScopes(t *testing.T) {
	t.Parallel()
	requester := NewSet(TicketCreate, TicketReadOwn, TicketReplyOwn)
	tech := NewSet(TicketNote, TicketReply, TicketUpdate, TicketAssign, TicketCreate)
	admin := NewSet(SystemAdmin)
	for _, tc := range []struct {
		name   string
		owner  Set
		scopes []TokenScope
		want   []Permission
	}{
		{"read-only tech", tech, []TokenScope{ScopeTicketsRead}, []Permission{TicketRead, TicketReadInternal, TicketReadOwn}},
		{"requester can't gain read", requester, []TokenScope{ScopeTicketsWrite}, []Permission{TicketCreate, TicketReadOwn, TicketReplyOwn}},
		{"requester read-only", requester, []TokenScope{ScopeTicketsRead}, []Permission{TicketReadOwn}},
		{"admin scope is global only", admin, []TokenScope{ScopeAdmin}, []Permission{SystemAdmin}},
		{"no admin for a tech", tech, []TokenScope{ScopeAdmin, ScopeDepartmentsAdmin}, nil},
		{"recurring needs the permission", tech, []TokenScope{ScopeRecurringWrite}, nil},
	} {
		got := tc.owner.Intersect(AllowedBy(tc.scopes)).List()
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	for _, s := range TokenScopes() {
		if !s.Known() {
			t.Errorf("%s unknown", s)
		}
		for _, p := range tokenScopes[s] {
			if !p.Known() {
				t.Errorf("%s grants unknown %s", s, p)
			}
		}
	}
	if TokenScope("tickets:delete").Known() {
		t.Error("made-up scope known")
	}
	if got := SortScopes([]TokenScope{ScopeAdmin, ScopeTicketsRead, ScopeAdmin}); !slices.Equal(got, []TokenScope{ScopeTicketsRead, ScopeAdmin}) {
		t.Errorf("SortScopes %v", got)
	}
}
