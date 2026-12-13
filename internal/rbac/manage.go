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
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrUserNotFound means no user has the ID.
	ErrUserNotFound = errors.New("rbac: user not found")
	// ErrLastAdmin means the change would leave no active system admin.
	ErrLastAdmin = errors.New("rbac: this is the last active system admin")
	// ErrSelf means an admin tried to change their own global roles.
	ErrSelf = errors.New("rbac: ask another system admin to change your own global roles")
)

// CreateRole adds a custom role. Cloning a built-in role is creating one
// with its permissions.
func (s *Store) CreateRole(ctx context.Context, actor audit.Actor, name string, scope Scope, perms []Permission, requireMFA bool) (Role, error) {
	name = strings.TrimSpace(name)
	f := validate.FieldErrors{}
	if !validate.NonBlank(name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	if err := Validate(scope, perms); err != nil {
		f.Add("permissions", strings.TrimPrefix(err.Error(), ErrInvalidPermissions.Error()+": "))
	}
	if err := f.Err(); err != nil {
		return Role{}, err
	}
	id := uuid.Must(uuid.NewV7())
	sorted := sortedStrings(perms)
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		err := s.q.WithTx(tx).InsertCustomRole(ctx, rbacdb.InsertCustomRoleParams{
			ID: id, Name: name, Scope: string(scope), Permissions: sorted, RequireMfa: requireMFA,
			ReviewedPermissions: sortedStrings(All()),
		})
		if isRoleNameClash(err) {
			return validate.FieldErrors{"name": "is already used by another role"}
		}
		if err != nil {
			return fmt.Errorf("create role: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "role.created", TargetType: "role", TargetID: id,
			Details: map[string]any{"name": name, "scope": scope, "permissions": sorted, "require_mfa": requireMFA},
		})
	})
	if err != nil {
		return Role{}, err
	}
	return s.GetRole(ctx, id)
}

// GetRole returns one role.
func (s *Store) GetRole(ctx context.Context, id uuid.UUID) (Role, error) {
	r, err := s.q.GetRole(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Role{}, ErrRoleNotFound
	}
	if err != nil {
		return Role{}, fmt.Errorf("get role: %w", err)
	}
	key := ""
	if r.Key != nil {
		key = *r.Key
	}
	perms := make([]Permission, len(r.Permissions))
	for i, p := range r.Permissions {
		perms[i] = Permission(p)
	}
	return Role{
		ID: r.ID, Key: key, Name: r.Name, Scope: Scope(r.Scope), Permissions: perms,
		BuiltIn: r.BuiltIn, Locked: r.BuiltIn && lockedRole(key), RequireMFA: r.RequireMfa,
		NewPermissions: unreviewed(Scope(r.Scope), perms, r.ReviewedPermissions),
	}, nil
}

// unreviewed returns the permissions added since a custom role was last
// reviewed that the role could hold and doesn't. reviewed is nil for
// built-in roles. system.admin is never offered this way.
func unreviewed(scope Scope, held []Permission, reviewed []string) []Permission {
	if reviewed == nil {
		return nil
	}
	has := NewSet(held...)
	var out []Permission
	for _, p := range All() {
		if p == SystemAdmin || (scope == ScopeDepartment && p.Scope() != ScopeDepartment) {
			continue
		}
		if !has.Has(p) && !slices.Contains(reviewed, string(p)) {
			out = append(out, p)
		}
	}
	return out
}

// ReviewRole records an admin's decision about the new permissions of a
// custom role: those in add are given to it, those in dismiss are not, and
// neither is offered again. Anything in neither stays on offer, so a
// permission the admin wasn't shown is never dismissed.
func (s *Store) ReviewRole(ctx context.Context, actor audit.Actor, id uuid.UUID, add, dismiss []Permission) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.GetRole(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRoleNotFound
		}
		if err != nil {
			return fmt.Errorf("load role: %w", err)
		}
		if r.BuiltIn {
			return ErrBuiltinRole
		}
		held := make([]Permission, len(r.Permissions))
		for i, p := range r.Permissions {
			held[i] = Permission(p)
		}
		offered := unreviewed(Scope(r.Scope), held, r.ReviewedPermissions)
		// Only what is on offer can be added: this is not a second way to
		// edit a role.
		for field, list := range map[string][]Permission{"add": add, "dismiss": dismiss} {
			for _, p := range list {
				if !slices.Contains(offered, p) {
					return validate.FieldErrors{field: fmt.Sprintf("%q isn't a new permission for this role", p)}
				}
			}
		}
		for _, p := range add {
			if slices.Contains(dismiss, p) {
				return validate.FieldErrors{"dismiss": fmt.Sprintf("%q can't be both added and dismissed", p)}
			}
		}
		perms := sortedStrings(append(held, add...))
		reviewed := append(slices.Clone([]string(r.ReviewedPermissions)), sortedStrings(append(slices.Clone(add), dismiss...))...)
		slices.Sort(reviewed)
		if err := q.SetRoleReview(ctx, rbacdb.SetRoleReviewParams{
			ID: id, Permissions: perms, ReviewedPermissions: slices.Compact(reviewed),
		}); err != nil {
			return fmt.Errorf("review role: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "role.permissions_reviewed", TargetType: "role", TargetID: id,
			Details: map[string]any{"name": r.Name, "added": sortedStrings(add), "dismissed": sortedStrings(dismiss)},
		})
	})
}

// GrantGlobalRole gives a user a global role (System admin, Auditor or a
// custom global role). Granting a role they already hold is a no-op.
func (s *Store) GrantGlobalRole(ctx context.Context, actor audit.Actor, userID, roleID uuid.UUID) error {
	if userID == actor.UserID {
		return ErrSelf
	}
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		role, err := s.globalRole(ctx, q, roleID)
		if err != nil {
			return err
		}
		if _, err := q.LockUserActive(ctx, userID); errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		} else if err != nil {
			return fmt.Errorf("load user: %w", err)
		}
		n, err := q.GrantGlobalRole(ctx, rbacdb.GrantGlobalRoleParams{UserID: userID, RoleID: roleID})
		if err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "user.global_role_granted", TargetType: "user", TargetID: userID,
			Details: map[string]any{"role_id": roleID, "role": role.Name},
		})
	})
}

// RevokeGlobalRole takes a global role away. The last active system admin
// keeps theirs.
func (s *Store) RevokeGlobalRole(ctx context.Context, actor audit.Actor, userID, roleID uuid.UUID) error {
	if userID == actor.UserID {
		return ErrSelf
	}
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		// A write transaction holds the database's single write lock from
		// its first statement (ADR 14), so this check and the revoke can't
		// interleave with another revoke or a deactivation.
		q := s.q.WithTx(tx)
		role, err := s.globalRole(ctx, q, roleID)
		if err != nil {
			return err
		}
		active, err := q.LockUserActive(ctx, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return fmt.Errorf("load user: %w", err)
		}
		if role.Key != nil && *role.Key == RoleSystemAdmin && active {
			others, err := q.CountOtherActiveSystemAdmins(ctx, userID)
			if err != nil {
				return fmt.Errorf("count admins: %w", err)
			}
			if others == 0 {
				return ErrLastAdmin
			}
		}
		n, err := q.RevokeGlobalRole(ctx, rbacdb.RevokeGlobalRoleParams{UserID: userID, RoleID: roleID})
		if err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "user.global_role_revoked", TargetType: "user", TargetID: userID,
			Details: map[string]any{"role_id": roleID, "role": role.Name},
		})
	})
}

func (s *Store) globalRole(ctx context.Context, q *rbacdb.Queries, roleID uuid.UUID) (rbacdb.GetRoleRow, error) {
	r, err := q.GetRole(ctx, roleID)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrRoleNotFound
	}
	if err != nil {
		return r, fmt.Errorf("load role: %w", err)
	}
	if r.Scope != string(ScopeGlobal) {
		return r, validate.FieldErrors{"role_id": "must be a global role (department roles are granted through membership)"}
	}
	return r, nil
}

// GlobalRoleGrant is a global role held by a user.
type GlobalRoleGrant struct {
	RoleID uuid.UUID
	Key    string
	Name   string
}

// GlobalRolesFor returns the global roles of each given user.
func (s *Store) GlobalRolesFor(ctx context.Context, users []uuid.UUID) (map[uuid.UUID][]GlobalRoleGrant, error) {
	rows, err := s.q.ListGlobalRoleGrants(ctx, users)
	if err != nil {
		return nil, fmt.Errorf("list global roles: %w", err)
	}
	out := make(map[uuid.UUID][]GlobalRoleGrant, len(users))
	for _, r := range rows {
		key := ""
		if r.Key != nil {
			key = *r.Key
		}
		out[r.UserID] = append(out[r.UserID], GlobalRoleGrant{RoleID: r.RoleID, Key: key, Name: r.Name})
	}
	return out, nil
}
