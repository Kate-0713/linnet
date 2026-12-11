// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package departments manages departments and what belongs to each: its
// members, ticket categories, IdP group mappings and settings.
//
// System admins create, rename and archive departments. Department admins
// (dept.admin) run their own department: members, categories, mappings and
// the auto-close period. Every change is audited.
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
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrNotFound means no such department (or item within it).
	ErrNotFound = errors.New("departments: not found")
	// ErrForbidden means the caller may not change this.
	ErrForbidden = errors.New("departments: not allowed")
	// ErrPrefixLocked means the department already has tickets, whose keys
	// (IT-1042) people quote in email and chat: changing the prefix would
	// break every one of them.
	ErrPrefixLocked = errors.New("departments: the ticket prefix can't change once the department has tickets")
	// ErrSelf means a department admin tried to change their own membership.
	ErrSelf = errors.New("departments: ask another admin to change your own membership")
	// ErrAlreadyMember means the user is already in the department.
	ErrAlreadyMember = errors.New("departments: user is already a member; change their role instead")
	// ErrNotMember means the user isn't in the department.
	ErrNotMember = errors.New("departments: user is not a member")
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	departmentsdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service manages departments.
type Service struct {
	db  DB
	q   *departmentsdb.Queries
	now func() time.Time
}

// NewService returns a Service. now may be nil for the real clock.
func NewService(db DB, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: departmentsdb.New(db), now: now}
}

// Department is a department with its settings.
type Department struct {
	ID            uuid.UUID
	Name          string
	Slug          string
	TicketPrefix  string
	AutoCloseDays int
	Archived      bool
	HasTickets    bool
	CreatedAt     time.Time
	// BusinessCalendarID is the hours its SLA clocks count; nil: round
	// the clock.
	BusinessCalendarID *uuid.UUID
}

// Input is a new department.
type Input struct {
	Name         string
	Slug         string
	TicketPrefix string
}

func validateCore(f validate.FieldErrors, name, slug, prefix *string) {
	if name != nil {
		*name = strings.TrimSpace(*name)
		if !validate.NonBlank(*name, 200) {
			f.Add("name", "is required (at most 200 characters)")
		}
	}
	if slug != nil {
		*slug = strings.TrimSpace(*slug)
		if !validate.Slug(*slug) {
			if validate.SlugReserved(*slug) {
				f.Add("slug", "is reserved by Linnet; choose another")
			} else {
				f.Add("slug", "must be lowercase letters, digits and single hyphens")
			}
		}
	}
	if prefix != nil {
		*prefix = strings.TrimSpace(*prefix)
		if !validate.TicketPrefix(*prefix) {
			f.Add("ticket_prefix", "must be 1 to 10 capital letters or digits, starting with a letter")
		}
	}
}

// uniqueField turns a unique violation into a field error.
func uniqueField(err error, fields map[string][2]string) error {
	if store.ConstraintOf(err) == store.Unique {
		if f, ok := fields[store.UniqueTarget(err)]; ok {
			return validate.FieldErrors{f[0]: f[1]}
		}
	}
	return err
}

var deptUnique = map[string][2]string{
	"departments.slug":          {"slug", "is already used by another department"},
	"departments.ticket_prefix": {"ticket_prefix", "is already used by another department"},
}

// Create adds a department (system admins).
func (s *Service) Create(ctx context.Context, actor audit.Actor, in Input) (Department, error) {
	f := validate.FieldErrors{}
	validateCore(f, &in.Name, &in.Slug, &in.TicketPrefix)
	if err := f.Err(); err != nil {
		return Department{}, err
	}
	id := uuid.Must(uuid.NewV7())
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).InsertDepartment(ctx, departmentsdb.InsertDepartmentParams{
			ID: id, Name: in.Name, Slug: in.Slug, TicketPrefix: in.TicketPrefix,
		}); err != nil {
			return uniqueField(err, deptUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.created", TargetType: "department", TargetID: id,
			Details: map[string]any{"name": in.Name, "slug": in.Slug, "ticket_prefix": in.TicketPrefix},
		})
	})
	if err != nil {
		return Department{}, err
	}
	return s.Get(ctx, id)
}

// Get returns one department, archived or not.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Department, error) {
	r, err := s.q.GetDepartment(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Department{}, ErrNotFound
	}
	if err != nil {
		return Department{}, fmt.Errorf("get department: %w", err)
	}
	return Department{
		ID: r.ID, Name: r.Name, Slug: r.Slug, TicketPrefix: r.TicketPrefix, AutoCloseDays: int(r.AutoCloseDays),
		Archived: r.ArchivedAt != nil, HasTickets: r.HasTickets, CreatedAt: r.CreatedAt,
		BusinessCalendarID: ptrID(r.BusinessCalendarID),
	}, nil
}

// ListAll returns every department, for system admins.
func (s *Service) ListAll(ctx context.Context, includeArchived bool) ([]Department, error) {
	rows, err := s.q.ListAllDepartments(ctx, includeArchived)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	out := make([]Department, len(rows))
	for i, r := range rows {
		out[i] = Department{
			ID: r.ID, Name: r.Name, Slug: r.Slug, TicketPrefix: r.TicketPrefix,
			AutoCloseDays: int(r.AutoCloseDays), Archived: r.ArchivedAt != nil, CreatedAt: r.CreatedAt,
			BusinessCalendarID: ptrID(r.BusinessCalendarID),
		}
	}
	return out, nil
}

// Patch changes a department. Name, slug and prefix need a system admin;
// AutoCloseDays is a department setting a department admin may change.
type Patch struct {
	Name          *string
	Slug          *string
	TicketPrefix  *string
	AutoCloseDays *int
	// BusinessCalendar, when non-nil, sets the calendar (Valid false:
	// none, round the clock).
	BusinessCalendar *uuid.NullUUID
}

// Update applies p. isSystemAdmin says whether the actor may change the
// name, slug and prefix.
func (s *Service) Update(ctx context.Context, actor audit.Actor, isSystemAdmin bool, id uuid.UUID, p Patch) (Department, error) {
	if (p.Name != nil || p.Slug != nil || p.TicketPrefix != nil) && !isSystemAdmin {
		return Department{}, ErrForbidden
	}
	f := validate.FieldErrors{}
	validateCore(f, p.Name, p.Slug, p.TicketPrefix)
	if p.AutoCloseDays != nil && (*p.AutoCloseDays < 1 || *p.AutoCloseDays > 365) {
		f.Add("auto_close_days", "must be 1 to 365")
	}
	if err := f.Err(); err != nil {
		return Department{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.LockDepartment(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock department: %w", err)
		}
		next := departmentsdb.UpdateDepartmentParams{
			ID: id, Name: cur.Name, Slug: cur.Slug, TicketPrefix: cur.TicketPrefix, AutoCloseDays: cur.AutoCloseDays,
			BusinessCalendarID: cur.BusinessCalendarID,
		}
		before, after := map[string]any{}, map[string]any{}
		set := func(key string, old, new any) { before[key], after[key] = old, new }
		if p.Name != nil && *p.Name != cur.Name {
			set("name", cur.Name, *p.Name)
			next.Name = *p.Name
		}
		if p.Slug != nil && *p.Slug != cur.Slug {
			set("slug", cur.Slug, *p.Slug)
			next.Slug = *p.Slug
		}
		if p.TicketPrefix != nil && *p.TicketPrefix != cur.TicketPrefix {
			if cur.HasTickets {
				return ErrPrefixLocked
			}
			set("ticket_prefix", cur.TicketPrefix, *p.TicketPrefix)
			next.TicketPrefix = *p.TicketPrefix
		}
		if p.AutoCloseDays != nil && int64(*p.AutoCloseDays) != cur.AutoCloseDays {
			set("auto_close_days", cur.AutoCloseDays, *p.AutoCloseDays)
			next.AutoCloseDays = int64(*p.AutoCloseDays)
		}
		if p.BusinessCalendar != nil && *p.BusinessCalendar != cur.BusinessCalendarID {
			set("business_calendar_id", nullID(cur.BusinessCalendarID), nullID(*p.BusinessCalendar))
			next.BusinessCalendarID = *p.BusinessCalendar
		}
		if len(after) == 0 {
			return nil
		}
		if err := q.UpdateDepartment(ctx, next); err != nil {
			if store.ConstraintOf(err) == store.ForeignKey {
				return validate.FieldErrors{"business_calendar_id": "unknown calendar"}
			}
			return uniqueField(err, deptUnique)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.updated", TargetType: "department", TargetID: id,
			Details: map[string]any{"before": before, "after": after},
		})
	})
	if err != nil {
		return Department{}, err
	}
	return s.Get(ctx, id)
}

// SetArchived archives or restores a department (system admins). Members
// lose access while it's archived; its history is kept.
func (s *Service) SetArchived(ctx context.Context, actor audit.Actor, id uuid.UUID, archived bool) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.LockDepartment(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock department: %w", err)
		}
		if (cur.ArchivedAt != nil) == archived {
			return nil
		}
		var at *time.Time
		action := "department.restored"
		if archived {
			now := s.now()
			at, action = &now, "department.archived"
		}
		if err := q.SetDepartmentArchived(ctx, departmentsdb.SetDepartmentArchivedParams{ID: id, ArchivedAt: at}); err != nil {
			return fmt.Errorf("archive department: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: action, TargetType: "department", TargetID: id})
	})
}

func ptrID(n uuid.NullUUID) *uuid.UUID {
	if !n.Valid {
		return nil
	}
	return &n.UUID
}

func nullID(n uuid.NullUUID) any {
	if !n.Valid {
		return nil
	}
	return n.UUID
}
