// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import (
	"slices"
	"testing"
)

func TestMergeBuiltin(t *testing.T) {
	s := func(p ...string) []string { return p }
	tests := []struct {
		name                   string
		current, baseline, def []string
		want                   []string
	}{
		{"unchanged everywhere", s("a", "b"), s("a", "b"), s("a", "b"), s("a", "b")},
		{"admin removal survives restart", s("a"), s("a", "b"), s("a", "b"), s("a")},
		{"admin addition survives restart", s("a", "b", "x"), s("a", "b"), s("a", "b"), s("a", "b", "x")},
		{"new permission in code arrives", s("a", "b"), s("a", "b"), s("a", "b", "c"), s("a", "b", "c")},
		{"new permission arrives despite admin edits", s("a", "x"), s("a", "b"), s("a", "b", "c"), s("a", "c", "x")},
		{"permission dropped by code is removed", s("a", "b"), s("a", "b"), s("a"), s("a")},
		{"admin-added permission is not removed when code never had it", s("a", "x"), s("a", "b"), s("a"), s("a", "x")},
		{"code drops what admin already dropped", s("a"), s("a", "b"), s("a"), s("a")},
		{"code adds what admin already added", s("a", "c"), s("a"), s("a", "c"), s("a", "c")},
		{"admin emptied the role", s(), s("a", "b"), s("a", "b"), s()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeBuiltin(tt.current, tt.baseline, tt.def)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOnlySystemAdminIsLocked(t *testing.T) {
	for _, r := range BuiltinRoles() {
		if r.Locked != (r.Key == RoleSystemAdmin) {
			t.Errorf("%s: Locked = %v", r.Key, r.Locked)
		}
	}
}
