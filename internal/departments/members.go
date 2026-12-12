// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package departments

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/departments/departmentsdb"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/validate"
)

// Member is a user's membership of a department.
type Member struct {
	UserID      uuid.UUID
	Username    string
	DisplayName string
	Active      bool
	RoleID      uuid.UUID
	RoleName    string
	RoleKey     string
	// Source is "manual" or "group_sync" (owned by login-time group sync).
	Source  string
	AddedAt time.Time
}

// Members lists a department's members by username.
func (s *Service) Members(ctx context.Context, dept uuid.UUID) ([]Member, error) {
	return s.members(ctx, dept, nil, -1)
}

// MembersPage is Members a page at a time, by user name (ADR 21).
func (s *Service) MembersPage(ctx context.Context, dept uuid.UUID, p page.Request) ([]Member, string, error) {
	var after *string
	if p.Cursor != "" {
		var k string
		if page.Decode(p.Cursor, "members", &k) != nil {
			return nil, "", page.ErrCursor
		}
		after = &k
	}
	ms, err := s.members(ctx, dept, after, int64(p.Limit+1))
	if err != nil {
		return nil, "", err
	}
	ms, next := page.Trim(ms, p.Limit, "members", func(m Member) any { return strings.ToLower(m.Username) })
	return ms, next, nil
}

func (s *Service) members(ctx context.Context, dept uuid.UUID, after *string, maxRows int64) ([]Member, error) {
	rows, err := s.q.ListMembers(ctx, departmentsdb.ListMembersParams{DepartmentID: dept, After: after, MaxRows: maxRows})
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	out := make([]Member, len(rows))
	for i, r := range rows {
		key := ""
		if r.RoleKey != nil {
			key = *r.RoleKey
		}
		out[i] = Member{
			UserID: r.UserID, Username: r.Username, DisplayName: r.DisplayName, Active: r.Active,
			RoleID: r.RoleID, RoleName: r.RoleName, RoleKey: key, Source: r.Source, AddedAt: r.CreatedAt,
		}
	}
	return out, nil
}

// checkDepartmentRole confirms roleID is a department-scoped role.
func checkDepartmentRole(ctx context.Context, q *departmentsdb.Queries, roleID uuid.UUID) (string, error) {
	r, err := q.GetRoleScope(ctx, roleID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", validate.FieldErrors{"role_id": "no such role"}
	}
	if err != nil {
		return "", fmt.Errorf("load role: %w", err)
	}
	if r.Scope != "department" {
		return "", validate.FieldErrors{"role_id": "must be a department role (global roles are granted per user)"}
	}
	return r.Name, nil
}

// AddMember adds a user, by username, with a department role.
//
// Users are added by exact username, with no search: a department admin
// can't browse who else uses the instance, which matters when departments
// are separate side-work clients.
func (s *Service) AddMember(ctx context.Context, actor audit.Actor, dept uuid.UUID, username string, roleID uuid.UUID) (Member, error) {
	username = strings.TrimSpace(username)
	var userID uuid.UUID
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		u, err := q.FindUserByUsername(ctx, username)
		if errors.Is(err, sql.ErrNoRows) {
			return validate.FieldErrors{"username": "no user has this username"}
		}
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}
		if u.ID == actor.UserID {
			return ErrSelf
		}
		roleName, err := checkDepartmentRole(ctx, q, roleID)
		if err != nil {
			return err
		}
		if _, err := q.GetMembership(ctx, departmentsdb.GetMembershipParams{UserID: u.ID, DepartmentID: dept}); err == nil {
			return ErrAlreadyMember
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check membership: %w", err)
		}
		if err := q.InsertMembership(ctx, departmentsdb.InsertMembershipParams{UserID: u.ID, DepartmentID: dept, RoleID: roleID}); err != nil {
			return fmt.Errorf("add member: %w", err)
		}
		userID = u.ID
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.member_added", TargetType: "department", TargetID: dept,
			Details: map[string]any{"user_id": u.ID, "username": u.Username, "role_id": roleID, "role": roleName},
		})
	})
	if err != nil {
		return Member{}, err
	}
	return s.member(ctx, dept, userID)
}

func (s *Service) member(ctx context.Context, dept, user uuid.UUID) (Member, error) {
	ms, err := s.Members(ctx, dept)
	if err != nil {
		return Member{}, err
	}
	for _, m := range ms {
		if m.UserID == user {
			return m, nil
		}
	}
	return Member{}, ErrNotMember
}

// SetMemberRole changes a member's role. A group-synced membership becomes
// manual, so the next login's sync leaves the admin's choice alone.
func (s *Service) SetMemberRole(ctx context.Context, actor audit.Actor, dept, user, roleID uuid.UUID) (Member, error) {
	if user == actor.UserID {
		return Member{}, ErrSelf
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		roleName, err := checkDepartmentRole(ctx, q, roleID)
		if err != nil {
			return err
		}
		n, err := q.UpdateMembership(ctx, departmentsdb.UpdateMembershipParams{UserID: user, DepartmentID: dept, RoleID: roleID})
		if err != nil {
			return fmt.Errorf("change role: %w", err)
		}
		if n == 0 {
			return ErrNotMember
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.member_role_changed", TargetType: "department", TargetID: dept,
			Details: map[string]any{"user_id": user, "role_id": roleID, "role": roleName},
		})
	})
	if err != nil {
		return Member{}, err
	}
	return s.member(ctx, dept, user)
}

// RemoveMember takes a user out of the department. Their tickets and
// messages stay.
func (s *Service) RemoveMember(ctx context.Context, actor audit.Actor, dept, user uuid.UUID) error {
	if user == actor.UserID {
		return ErrSelf
	}
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).DeleteMembership(ctx, departmentsdb.DeleteMembershipParams{UserID: user, DepartmentID: dept})
		if err != nil {
			return fmt.Errorf("remove member: %w", err)
		}
		if n == 0 {
			return ErrNotMember
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.member_removed", TargetType: "department", TargetID: dept,
			Details: map[string]any{"user_id": user},
		})
	})
}
