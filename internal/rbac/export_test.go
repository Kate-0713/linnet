package rbac

import "context"

// EnsureRoles lets tests simulate an upgrade with changed definitions.
func (s *Store) EnsureRoles(ctx context.Context, defs []BuiltinRole) error {
	return s.ensureRoles(ctx, defs)
}
