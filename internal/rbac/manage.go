// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package rbac

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac/rbacdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// AdminGuardKey is the advisory-lock key that serialises every change that
// could leave no active system admin: revoking the role here and
// deactivating a user in package accounts. Both must use this key.
const AdminGuardKey = 0x6c696e6e65740002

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
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := s.q.WithTx(tx).InsertCustomRole(ctx, rbacdb.InsertCustomRoleParams{
			ID: id, Name: name, Scope: string(scope), Permissions: sorted, RequireMfa: requireMFA,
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
	if errors.Is(err, pgx.ErrNoRows) {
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
	}, nil
}

// GrantGlobalRole gives a user a global role (System admin, Auditor or a
// custom global role). Granting a role they already hold is a no-op.
func (s *Store) GrantGlobalRole(ctx context.Context, actor audit.Actor, userID, roleID uuid.UUID) error {
	if userID == actor.UserID {
		return ErrSelf
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		role, err := s.globalRole(ctx, q, roleID)
		if err != nil {
			return err
		}
		if _, err := q.LockUserActive(ctx, userID); errors.Is(err, pgx.ErrNoRows) {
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
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.AdminGuardLock(ctx, AdminGuardKey); err != nil {
			return fmt.Errorf("admin guard: %w", err)
		}
		role, err := s.globalRole(ctx, q, roleID)
		if err != nil {
			return err
		}
		active, err := q.LockUserActive(ctx, userID)
		if errors.Is(err, pgx.ErrNoRows) {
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
	if errors.Is(err, pgx.ErrNoRows) {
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
