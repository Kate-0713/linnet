// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package departments

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/departments/departmentsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Category is a ticket category within a department.
type Category struct {
	ID       uuid.UUID
	Name     string
	Archived bool
}

var categoryUnique = map[string][2]string{
	"categories_dept_name_key": {"name", "is already used in this department"},
}

func checkCategoryName(name *string) error {
	*name = strings.TrimSpace(*name)
	if !validate.NonBlank(*name, 100) {
		return validate.FieldErrors{"name": "is required (at most 100 characters)"}
	}
	return nil
}

// Categories lists a department's categories. Archived ones are hidden
// unless asked for (they stay on the tickets that use them).
func (s *Service) Categories(ctx context.Context, dept uuid.UUID, includeArchived bool) ([]Category, error) {
	rows, err := s.q.ListCategories(ctx, departmentsdb.ListCategoriesParams{DepartmentID: dept, IncludeArchived: includeArchived})
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	out := make([]Category, len(rows))
	for i, r := range rows {
		out[i] = Category{ID: r.ID, Name: r.Name, Archived: r.ArchivedAt != nil}
	}
	return out, nil
}

// CreateCategory adds a category.
func (s *Service) CreateCategory(ctx context.Context, actor audit.Actor, dept uuid.UUID, name string) (Category, error) {
	if err := checkCategoryName(&name); err != nil {
		return Category{}, err
	}
	c := Category{ID: uuid.Must(uuid.NewV7()), Name: name}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := s.q.WithTx(tx).InsertCategory(ctx, departmentsdb.InsertCategoryParams{ID: c.ID, DepartmentID: dept, Name: name}); err != nil {
			return uniqueField(err, categoryUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.category_created", TargetType: "department", TargetID: dept,
			Details: map[string]any{"category_id": c.ID, "name": name},
		})
	})
	return c, err
}

// UpdateCategory renames, archives or restores a category.
func (s *Service) UpdateCategory(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, name *string, archived *bool) (Category, error) {
	if name != nil {
		if err := checkCategoryName(name); err != nil {
			return Category{}, err
		}
	}
	var out Category
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetCategory(ctx, departmentsdb.GetCategoryParams{ID: id, DepartmentID: dept})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load category: %w", err)
		}
		next := departmentsdb.UpdateCategoryParams{ID: id, DepartmentID: dept, Name: cur.Name, ArchivedAt: cur.ArchivedAt}
		if name != nil {
			next.Name = *name
		}
		if archived != nil && *archived != (cur.ArchivedAt != nil) {
			next.ArchivedAt = nil
			if *archived {
				now := s.now()
				next.ArchivedAt = &now
			}
		}
		out = Category{ID: id, Name: next.Name, Archived: next.ArchivedAt != nil}
		if next.Name == cur.Name && (next.ArchivedAt != nil) == (cur.ArchivedAt != nil) {
			return nil
		}
		if _, err := q.UpdateCategory(ctx, next); err != nil {
			return uniqueField(err, categoryUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.category_updated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"category_id": id, "name": next.Name, "archived": out.Archived},
		})
	})
	return out, err
}
