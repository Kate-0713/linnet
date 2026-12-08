// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// View is a saved ticket query. Shared views belong to the department and
// are managed by its admins; personal views belong to one user.
//
// A view stores only the query string, and runs with the viewer's own
// permissions: sharing a view never shares access.
type View struct {
	ID        uuid.UUID
	Name      string
	Query     string
	Shared    bool
	Mine      bool // the caller may edit it
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Views lists the department's shared views and the caller's own.
func (s *Service) Views(ctx context.Context, c Caller) ([]View, error) {
	rows, err := s.q.ListViews(ctx, ticketsdb.ListViewsParams{DepartmentID: c.DepartmentID, UserID: uuid.NullUUID{UUID: c.UserID, Valid: true}})
	if err != nil {
		return nil, fmt.Errorf("list views: %w", err)
	}
	out := make([]View, len(rows))
	for i, r := range rows {
		out[i] = View{
			ID: r.ID, Name: r.Name, Query: r.Query, Shared: !r.OwnerID.Valid,
			Mine: canEditView(c, r.OwnerID), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
	}
	return out, nil
}

// View returns one view the caller can see.
func (s *Service) View(ctx context.Context, c Caller, id uuid.UUID) (View, error) {
	r, err := s.q.GetView(ctx, ticketsdb.GetViewParams{ID: id, DepartmentID: c.DepartmentID, UserID: uuid.NullUUID{UUID: c.UserID, Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrNotFound
	}
	if err != nil {
		return View{}, fmt.Errorf("get view: %w", err)
	}
	return View{ID: r.ID, Name: r.Name, Query: r.Query, Shared: !r.OwnerID.Valid, Mine: canEditView(c, r.OwnerID)}, nil
}

func canEditView(c Caller, owner uuid.NullUUID) bool {
	if !owner.Valid {
		return c.Perms.Has(rbac.DeptAdmin)
	}
	return owner.UUID == c.UserID
}

func (s *Service) checkView(c Caller, name, query *string) error {
	f := validate.FieldErrors{}
	if name != nil {
		*name = strings.TrimSpace(*name)
		if !validate.NonBlank(*name, 100) {
			f.Add("name", "is required (at most 100 characters)")
		}
	}
	if query != nil {
		*query = strings.TrimSpace(*query)
		if _, err := ParseQuery(*query, c.UserID); err != nil {
			var fe validate.FieldErrors
			if errors.As(err, &fe) {
				f.Add("query", fe["q"])
			} else {
				return err
			}
		}
	}
	return f.Err()
}

func viewNameClash(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return validate.FieldErrors{"name": "is already used by another view"}
	}
	return err
}

// CreateView saves a query. Shared views need dept.admin.
func (s *Service) CreateView(ctx context.Context, c Caller, name, query string, shared bool) (View, error) {
	if shared && !c.Perms.Has(rbac.DeptAdmin) {
		return View{}, ErrForbidden
	}
	if err := s.checkView(c, &name, &query); err != nil {
		return View{}, err
	}
	owner := uuid.NullUUID{UUID: c.UserID, Valid: !shared}
	id := uuid.Must(uuid.NewV7())
	if err := s.q.InsertView(ctx, ticketsdb.InsertViewParams{ID: id, DepartmentID: c.DepartmentID, OwnerID: owner, Name: name, Query: query}); err != nil {
		return View{}, viewNameClash(err)
	}
	return s.View(ctx, c, id)
}

// UpdateView renames a view or changes its query.
func (s *Service) UpdateView(ctx context.Context, c Caller, id uuid.UUID, name, query *string) (View, error) {
	cur, err := s.View(ctx, c, id)
	if err != nil {
		return View{}, err
	}
	if !cur.Mine {
		return View{}, ErrForbidden
	}
	if err := s.checkView(c, name, query); err != nil {
		return View{}, err
	}
	next := ticketsdb.UpdateViewParams{ID: id, DepartmentID: c.DepartmentID, Name: cur.Name, Query: cur.Query}
	if name != nil {
		next.Name = *name
	}
	if query != nil {
		next.Query = *query
	}
	if err := s.q.UpdateView(ctx, next); err != nil {
		return View{}, viewNameClash(err)
	}
	return s.View(ctx, c, id)
}

// DeleteView removes a view the caller may edit.
func (s *Service) DeleteView(ctx context.Context, c Caller, id uuid.UUID) error {
	cur, err := s.View(ctx, c, id)
	if err != nil {
		return err
	}
	if !cur.Mine {
		return ErrForbidden
	}
	return s.q.DeleteView(ctx, ticketsdb.DeleteViewParams{ID: id, DepartmentID: c.DepartmentID})
}
