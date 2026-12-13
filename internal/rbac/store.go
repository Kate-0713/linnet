// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac/rbacdb"
	"github.com/kate-0713/linnet/internal/store"
)

var (
	// ErrNotFound means the user or the department does not exist.
	ErrNotFound = errors.New("rbac: user or department not found")
	// ErrRoleNotFound means no role has the given ID.
	ErrRoleNotFound = errors.New("rbac: role not found")
	// ErrRoleLocked means the role is a locked built-in (System admin).
	ErrRoleLocked = errors.New("rbac: role is locked")
	// ErrBuiltinRole means the operation is not allowed on built-in roles.
	ErrBuiltinRole = errors.New("rbac: built-in roles cannot be deleted")
	// ErrRoleInUse means the role is still held by a member or group mapping.
	ErrRoleInUse = errors.New("rbac: role is in use")
	// ErrRoleNameTaken means another role already has the name.
	ErrRoleNameTaken = errors.New("rbac: role name already in use")
)

// DB is what the Store needs: queries plus write transactions.
// *store.DB satisfies it.
type DB interface {
	rbacdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Store reads and writes RBAC data.
type Store struct {
	db DB
	q  *rbacdb.Queries
}

// NewStore returns a Store using db.
func NewStore(db DB) *Store {
	return &Store{db: db, q: rbacdb.New(db)}
}

// PermissionsFor resolves what a user may do in a department:
//
//   - an inactive user gets nothing;
//   - otherwise, their department role (if any) plus their global roles;
//   - in an archived department, only global roles apply.
//
// A department role is only ever allowed department permissions, even if a
// global permission was written into it by hand.
func (s *Store) PermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (Set, error) {
	row, err := s.q.GetPermissionInputs(ctx, rbacdb.GetPermissionInputsParams{
		UserID:       userID,
		DepartmentID: departmentID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Set{}, ErrNotFound
	}
	if err != nil {
		return Set{}, fmt.Errorf("resolve permissions: %w", err)
	}
	if !row.UserActive {
		return Set{}, nil
	}
	global := NewSet(row.GlobalPermissions...)
	if row.DepartmentArchived {
		return global, nil
	}
	dept := slices.DeleteFunc(row.DepartmentPermissions, func(p string) bool {
		return Permission(p).Scope() != ScopeDepartment
	})
	return NewSet(dept...).Union(global), nil
}

// MemberPermissionsFor resolves what a user's role in one department grants,
// leaving global roles out. A non-member, an inactive user or an archived
// department gets nothing.
func (s *Store) MemberPermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (Set, error) {
	row, err := s.q.GetPermissionInputs(ctx, rbacdb.GetPermissionInputsParams{
		UserID:       userID,
		DepartmentID: departmentID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Set{}, ErrNotFound
	}
	if err != nil {
		return Set{}, fmt.Errorf("resolve member permissions: %w", err)
	}
	if !row.UserActive || row.DepartmentArchived {
		return Set{}, nil
	}
	return NewSet(slices.DeleteFunc(row.DepartmentPermissions, func(p string) bool {
		return Permission(p).Scope() != ScopeDepartment
	})...), nil
}

// GlobalPermissionsFor resolves a user's instance-wide permissions from
// their global roles. An inactive user gets nothing.
func (s *Store) GlobalPermissionsFor(ctx context.Context, userID uuid.UUID) (Set, error) {
	row, err := s.q.GetGlobalPermissionInputs(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return Set{}, ErrNotFound
	}
	if err != nil {
		return Set{}, fmt.Errorf("resolve global permissions: %w", err)
	}
	if !row.Active {
		return Set{}, nil
	}
	return NewSet(row.GlobalPermissions...), nil
}

// EnsureBuiltinRoles creates missing built-in roles and merges definition
// changes into existing ones. It runs on every start.
func (s *Store) EnsureBuiltinRoles(ctx context.Context) error {
	return s.ensureRoles(ctx, BuiltinRoles())
}

func (s *Store) ensureRoles(ctx context.Context, defs []BuiltinRole) error {
	for _, r := range defs {
		if err := Validate(r.Scope, r.Permissions); err != nil {
			return fmt.Errorf("built-in role %s: %w", r.Key, err)
		}
		def := sortedStrings(r.Permissions)
		if err := s.insertBuiltin(ctx, r, def); err != nil {
			return err
		}
		if err := s.mergeBuiltinRole(ctx, r, def); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) insertBuiltin(ctx context.Context, r BuiltinRole, def []string) error {
	arg := rbacdb.InsertBuiltinRoleParams{
		ID:          uuid.Must(uuid.NewV7()),
		Key:         r.Key,
		Name:        r.Name,
		Scope:       string(r.Scope),
		Permissions: def,
		RequireMfa:  r.RequireMFA,
	}
	err := s.q.InsertBuiltinRole(ctx, arg)
	if isRoleNameClash(err) {
		// A custom role already uses the name of a newly added built-in.
		arg.Name += " (built-in)"
		err = s.q.InsertBuiltinRole(ctx, arg)
	}
	if err != nil {
		return fmt.Errorf("insert built-in role %s: %w", r.Key, err)
	}
	return nil
}

func (s *Store) mergeBuiltinRole(ctx context.Context, r BuiltinRole, def []string) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		row, err := q.LockBuiltinRole(ctx, r.Key)
		if err != nil {
			return fmt.Errorf("lock built-in role %s: %w", r.Key, err)
		}
		want := def
		if !r.Locked {
			want = mergeBuiltin(row.Permissions, row.BuiltinBaseline, def)
		}
		if slices.Equal(want, row.Permissions) && slices.Equal(def, row.BuiltinBaseline) {
			return nil
		}
		return q.SetBuiltinRolePermissions(ctx, rbacdb.SetBuiltinRolePermissionsParams{
			ID:          row.ID,
			Permissions: want,
			Baseline:    def,
		})
	})
}

// mergeBuiltin is a three-way merge of a built-in role's permissions:
// current is the stored (possibly admin-edited) set, baseline the code's
// definition when last applied, def the code's definition now.
//
// What the code added since baseline is added; what the code removed since
// baseline is removed; everything else stays as the admin left it.
func mergeBuiltin(current, baseline, def []string) []string {
	added := setMinus(def, baseline)
	removed := setMinus(baseline, def)
	out := slices.DeleteFunc(slices.Clone(current), func(p string) bool { return slices.Contains(removed, p) })
	out = append(out, added...)
	slices.Sort(out)
	return slices.Compact(out)
}

// UpdateRole renames a role and replaces its permissions. Built-in roles
// can be edited except locked ones; the scope never changes.
func (s *Store) UpdateRole(ctx context.Context, actor audit.Actor, id uuid.UUID, name string, perms []Permission) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("rbac: role name is required")
	}
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		role, err := q.LockRole(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRoleNotFound
		}
		if err != nil {
			return fmt.Errorf("lock role: %w", err)
		}
		if role.BuiltIn && role.Key != nil && lockedRole(*role.Key) {
			return ErrRoleLocked
		}
		if err := Validate(Scope(role.Scope), perms); err != nil {
			return err
		}
		sorted := sortedStrings(perms)
		err = q.UpdateRole(ctx, rbacdb.UpdateRoleParams{ID: id, Name: name, Permissions: sorted})
		if isRoleNameClash(err) {
			return ErrRoleNameTaken
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "role.updated", TargetType: "role", TargetID: id,
			Details: map[string]any{"name": name, "permissions": sorted},
		})
	})
}

// SetRequireMFA sets whether holders of a role must use MFA. It works on
// every role, locked built-ins included.
func (s *Store) SetRequireMFA(ctx context.Context, actor audit.Actor, id uuid.UUID, require bool) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).SetRoleRequireMFA(ctx, rbacdb.SetRoleRequireMFAParams{ID: id, RequireMfa: require})
		if err != nil {
			return fmt.Errorf("set require_mfa: %w", err)
		}
		if n == 0 {
			return ErrRoleNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "role.require_mfa_changed", TargetType: "role", TargetID: id,
			Details: map[string]any{"require_mfa": require},
		})
	})
}

// DeleteRole deletes a custom role that nobody holds.
func (s *Store) DeleteRole(ctx context.Context, actor audit.Actor, id uuid.UUID) error {
	var n int64
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = s.q.WithTx(tx).DeleteCustomRole(ctx, id)
		if err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "role.deleted", TargetType: "role", TargetID: id})
	})
	if store.ConstraintOf(err) == store.ForeignKey {
		return ErrRoleInUse
	}
	if err != nil {
		return fmt.Errorf("delete role: %w", err)
	}
	if n == 1 {
		return nil
	}
	builtIn, err := s.q.RoleIsBuiltin(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrRoleNotFound
	case err != nil:
		return fmt.Errorf("delete role: %w", err)
	case builtIn:
		return ErrBuiltinRole
	default:
		return ErrRoleNotFound // deleted concurrently
	}
}

func isRoleNameClash(err error) bool {
	t := store.UniqueTarget(err)
	return t == "roles.name" || t == "roles_name_lower_key"
}

func sortedStrings(perms []Permission) []string {
	out := make([]string, len(perms))
	for i, p := range perms {
		out[i] = string(p)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func setMinus(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// Department is a department a user can open.
type Department struct {
	ID           uuid.UUID
	Name         string
	Slug         string
	TicketPrefix string
}

// DepartmentsFor lists the active departments a user can open: all of them
// for holders of a global role, otherwise the ones they're a member of.
func (s *Store) DepartmentsFor(ctx context.Context, userID uuid.UUID) ([]Department, error) {
	rows, err := s.q.ListDepartmentsFor(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	out := make([]Department, len(rows))
	for i, r := range rows {
		out[i] = Department{ID: r.ID, Name: r.Name, Slug: r.Slug, TicketPrefix: r.TicketPrefix}
	}
	return out, nil
}

// Role is a role as admins see it.
type Role struct {
	ID          uuid.UUID
	Key         string // empty for custom roles
	Name        string
	Scope       Scope
	Permissions []Permission
	BuiltIn     bool
	Locked      bool
	RequireMFA  bool
	// NewPermissions are those added since a custom role was last reviewed
	// (see ReviewRole). Always empty for built-in roles.
	NewPermissions []Permission
}

// ListRoles returns every role, department roles first.
func (s *Store) ListRoles(ctx context.Context) ([]Role, error) {
	rows, err := s.q.ListRoles(ctx)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	out := make([]Role, len(rows))
	for i, r := range rows {
		key := ""
		if r.Key != nil {
			key = *r.Key
		}
		perms := make([]Permission, len(r.Permissions))
		for j, p := range r.Permissions {
			perms[j] = Permission(p)
		}
		out[i] = Role{
			ID: r.ID, Key: key, Name: r.Name, Scope: Scope(r.Scope), Permissions: perms,
			BuiltIn: r.BuiltIn, Locked: r.BuiltIn && lockedRole(key), RequireMFA: r.RequireMfa,
			NewPermissions: unreviewed(Scope(r.Scope), perms, r.ReviewedPermissions),
		}
	}
	return out, nil
}
