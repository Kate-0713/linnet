// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package departments

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/departments/departmentsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Tag is a ticket tag within a department. Tags are staff-only: list them
// only for callers with ticket.read_internal.
type Tag struct {
	ID       uuid.UUID
	Name     string
	Colour   string
	Archived bool
}

// TagColours are the palette keys a tag may use; the UI themes them.
var TagColours = []string{"grey", "red", "orange", "yellow", "green", "teal", "blue", "purple", "pink"}

// MaxTagNameLen bounds a tag name.
const MaxTagNameLen = 50

var tagUnique = map[string][2]string{
	"tags_dept_name_key": {"name", "is already used in this department"},
}

func checkTag(f validate.FieldErrors, name, colour *string) {
	if name != nil {
		*name = strings.TrimSpace(*name)
		switch {
		case !validate.NonBlank(*name, MaxTagNameLen):
			f.Add("name", fmt.Sprintf("is required (at most %d characters)", MaxTagNameLen))
		case strings.ContainsAny(*name, `,"`):
			f.Add("name", "can't contain commas or double quotes")
		}
	}
	if colour != nil && !slices.Contains(TagColours, *colour) {
		f.Add("colour", "must be one of "+strings.Join(TagColours, ", "))
	}
}

// Tags lists a department's tags. Archived ones are hidden unless asked
// for (they stay on the tickets that use them).
func (s *Service) Tags(ctx context.Context, dept uuid.UUID, includeArchived bool) ([]Tag, error) {
	rows, err := s.q.ListTags(ctx, departmentsdb.ListTagsParams{DepartmentID: dept, IncludeArchived: includeArchived})
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	out := make([]Tag, len(rows))
	for i, r := range rows {
		out[i] = Tag{ID: r.ID, Name: r.Name, Colour: r.Colour, Archived: r.ArchivedAt != nil}
	}
	return out, nil
}

// CreateTag adds a tag. An empty colour means grey.
func (s *Service) CreateTag(ctx context.Context, actor audit.Actor, dept uuid.UUID, name, colour string) (Tag, error) {
	if colour == "" {
		colour = "grey"
	}
	f := validate.FieldErrors{}
	checkTag(f, &name, &colour)
	if err := f.Err(); err != nil {
		return Tag{}, err
	}
	t := Tag{ID: uuid.Must(uuid.NewV7()), Name: name, Colour: colour}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).InsertTag(ctx, departmentsdb.InsertTagParams{ID: t.ID, DepartmentID: dept, Name: name, Colour: colour}); err != nil {
			return uniqueField(err, tagUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.tag_created", TargetType: "department", TargetID: dept,
			Details: map[string]any{"tag_id": t.ID, "name": name, "colour": colour},
		})
	})
	return t, err
}

// TagPatch changes a tag; nil fields are left alone.
type TagPatch struct {
	Name     *string
	Colour   *string
	Archived *bool
}

// UpdateTag renames, recolours, archives or restores a tag.
func (s *Service) UpdateTag(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, p TagPatch) (Tag, error) {
	f := validate.FieldErrors{}
	checkTag(f, p.Name, p.Colour)
	if err := f.Err(); err != nil {
		return Tag{}, err
	}
	var out Tag
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetTag(ctx, departmentsdb.GetTagParams{ID: id, DepartmentID: dept})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load tag: %w", err)
		}
		next := departmentsdb.UpdateTagParams{ID: id, DepartmentID: dept, Name: cur.Name, Colour: cur.Colour, ArchivedAt: cur.ArchivedAt}
		if p.Name != nil {
			next.Name = *p.Name
		}
		if p.Colour != nil {
			next.Colour = *p.Colour
		}
		if p.Archived != nil && *p.Archived != (cur.ArchivedAt != nil) {
			next.ArchivedAt = nil
			if *p.Archived {
				now := s.now()
				next.ArchivedAt = &now
			}
		}
		out = Tag{ID: id, Name: next.Name, Colour: next.Colour, Archived: next.ArchivedAt != nil}
		if next.Name == cur.Name && next.Colour == cur.Colour && (next.ArchivedAt != nil) == (cur.ArchivedAt != nil) {
			return nil
		}
		if _, err := q.UpdateTag(ctx, next); err != nil {
			return uniqueField(err, tagUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.tag_updated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"tag_id": id, "name": next.Name, "colour": next.Colour, "archived": out.Archived},
		})
	})
	return out, err
}
