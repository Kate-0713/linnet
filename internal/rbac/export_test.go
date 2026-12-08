// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import "context"

// EnsureRoles lets tests simulate an upgrade with changed definitions.
func (s *Store) EnsureRoles(ctx context.Context, defs []BuiltinRole) error {
	return s.ensureRoles(ctx, defs)
}
