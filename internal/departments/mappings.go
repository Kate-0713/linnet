// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package departments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/departments/departmentsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// GroupMapping maps an identity-provider group to a department role. When
// a user is in several mapped groups of one provider, the mapping with the
// highest Precedence decides their role in the department.
type GroupMapping struct {
	ID           uuid.UUID
	ProviderID   uuid.UUID
	ProviderName string
	GroupName    string
	RoleID       uuid.UUID
	RoleName     string
	Precedence   int
}

// MappingInput creates or replaces a mapping.
type MappingInput struct {
	ProviderID uuid.UUID
	GroupName  string
	RoleID     uuid.UUID
	Precedence int
}

var mappingUnique = map[string][2]string{
	"group_mappings_precedence_key":                                {"precedence", "is already used by another mapping for this provider"},
	"group_mappings_department_id_auth_provider_id_group_name_key": {"group_name", "is already mapped for this provider"},
}

func (s *Service) checkMapping(ctx context.Context, q *departmentsdb.Queries, in *MappingInput) error {
	in.GroupName = strings.TrimSpace(in.GroupName)
	f := validate.FieldErrors{}
	if !validate.NonBlank(in.GroupName, 500) {
		f.Add("group_name", "is required (at most 500 characters)")
	}
	if in.Precedence < -1_000_000 || in.Precedence > 1_000_000 {
		f.Add("precedence", "must be between -1000000 and 1000000")
	}
	exists, err := q.AuthProviderExists(ctx, in.ProviderID)
	if err != nil {
		return fmt.Errorf("check provider: %w", err)
	}
	if !exists {
		f.Add("provider_id", "no such identity provider")
	}
	if err := f.Err(); err != nil {
		return err
	}
	_, err = checkDepartmentRole(ctx, q, in.RoleID)
	return err
}

// GroupMappings lists a department's mappings, highest precedence first
// within each provider.
func (s *Service) GroupMappings(ctx context.Context, dept uuid.UUID) ([]GroupMapping, error) {
	rows, err := s.q.ListGroupMappings(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list group mappings: %w", err)
	}
	out := make([]GroupMapping, len(rows))
	for i, r := range rows {
		out[i] = GroupMapping{
			ID: r.ID, ProviderID: r.AuthProviderID, ProviderName: r.ProviderName, GroupName: r.GroupName,
			RoleID: r.RoleID, RoleName: r.RoleName, Precedence: int(r.Precedence),
		}
	}
	return out, nil
}

func (s *Service) mapping(ctx context.Context, dept, id uuid.UUID) (GroupMapping, error) {
	ms, err := s.GroupMappings(ctx, dept)
	if err != nil {
		return GroupMapping{}, err
	}
	for _, m := range ms {
		if m.ID == id {
			return m, nil
		}
	}
	return GroupMapping{}, ErrNotFound
}

// CreateGroupMapping adds a mapping.
func (s *Service) CreateGroupMapping(ctx context.Context, actor audit.Actor, dept uuid.UUID, in MappingInput) (GroupMapping, error) {
	id := uuid.Must(uuid.NewV7())
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := s.checkMapping(ctx, q, &in); err != nil {
			return err
		}
		if err := q.InsertGroupMapping(ctx, departmentsdb.InsertGroupMappingParams{
			ID: id, DepartmentID: dept, AuthProviderID: in.ProviderID, GroupName: in.GroupName,
			RoleID: in.RoleID, Precedence: int32(in.Precedence), //nolint:gosec // bounded in checkMapping
		}); err != nil {
			return uniqueField(err, mappingUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.group_mapping_created", TargetType: "department", TargetID: dept,
			Details: map[string]any{"mapping_id": id, "provider_id": in.ProviderID, "group": in.GroupName, "role_id": in.RoleID, "precedence": in.Precedence},
		})
	})
	if err != nil {
		return GroupMapping{}, err
	}
	return s.mapping(ctx, dept, id)
}

// UpdateGroupMapping replaces a mapping's group, role and precedence. The
// provider can't change; delete and recreate instead.
func (s *Service) UpdateGroupMapping(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, group string, roleID uuid.UUID, precedence int) (GroupMapping, error) {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetGroupMapping(ctx, departmentsdb.GetGroupMappingParams{ID: id, DepartmentID: dept})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load mapping: %w", err)
		}
		in := MappingInput{ProviderID: cur.AuthProviderID, GroupName: group, RoleID: roleID, Precedence: precedence}
		if err := s.checkMapping(ctx, q, &in); err != nil {
			return err
		}
		if err := q.UpdateGroupMapping(ctx, departmentsdb.UpdateGroupMappingParams{
			ID: id, DepartmentID: dept, GroupName: in.GroupName, RoleID: in.RoleID,
			Precedence: int32(in.Precedence), //nolint:gosec // bounded in checkMapping
		}); err != nil {
			return uniqueField(err, mappingUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.group_mapping_updated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"mapping_id": id, "group": in.GroupName, "role_id": in.RoleID, "precedence": in.Precedence},
		})
	})
	if err != nil {
		return GroupMapping{}, err
	}
	return s.mapping(ctx, dept, id)
}

// DeleteGroupMapping removes a mapping. Memberships it created stay until
// the user's next login re-syncs them.
func (s *Service) DeleteGroupMapping(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		n, err := s.q.WithTx(tx).DeleteGroupMapping(ctx, departmentsdb.DeleteGroupMappingParams{ID: id, DepartmentID: dept})
		if err != nil {
			return fmt.Errorf("delete mapping: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.group_mapping_deleted", TargetType: "department", TargetID: dept,
			Details: map[string]any{"mapping_id": id},
		})
	})
}

// MappingProvider is a provider as a department admin sees it: enough to
// pick one for a mapping, none of its settings.
type MappingProvider struct {
	ID      uuid.UUID
	Name    string
	Kind    string
	Enabled bool
}

// MappingProviders lists every provider in sign-in page order.
func (s *Service) MappingProviders(ctx context.Context) ([]MappingProvider, error) {
	rows, err := s.q.ListMappingProviders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	out := make([]MappingProvider, len(rows))
	for i, r := range rows {
		out[i] = MappingProvider{ID: r.ID, Name: r.Name, Kind: r.Kind, Enabled: r.Enabled}
	}
	return out, nil
}

// ReorderGroupMappings sets the order of one provider's mappings in a
// department, highest precedence first. ids must list each of them once.
// Precedence is unique per provider, so the mappings move out of the way
// first; nobody sees the in-between state.
func (s *Service) ReorderGroupMappings(ctx context.Context, actor audit.Actor, dept, provider uuid.UUID, ids []uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		have, err := q.LockProviderMappings(ctx, departmentsdb.LockProviderMappingsParams{DepartmentID: dept, AuthProviderID: provider})
		if err != nil {
			return fmt.Errorf("lock mappings: %w", err)
		}
		want := slices.Clone(ids)
		slices.SortFunc(want, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		// have is unique and sorted, so equality also rules out repeats.
		if len(have) == 0 || !slices.Equal(have, want) {
			return validate.FieldErrors{"ids": "must list each of the provider's mappings in this department once"}
		}
		// Out of the way: below anything the API accepts.
		for i, id := range ids {
			if err := q.SetMappingPrecedence(ctx, departmentsdb.SetMappingPrecedenceParams{
				ID: id, DepartmentID: dept, Precedence: int32(-2_000_000 - i), //nolint:gosec // i < len(ids), a few hundred at most
			}); err != nil {
				return fmt.Errorf("move mapping: %w", err)
			}
		}
		for i, id := range ids {
			if err := q.SetMappingPrecedence(ctx, departmentsdb.SetMappingPrecedenceParams{
				ID: id, DepartmentID: dept, Precedence: int32(len(ids) - i), //nolint:gosec // as above
			}); err != nil {
				return fmt.Errorf("set precedence: %w", err)
			}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.group_mappings_reordered", TargetType: "department", TargetID: dept,
			Details: map[string]any{"provider_id": provider, "order": ids},
		})
	})
}
