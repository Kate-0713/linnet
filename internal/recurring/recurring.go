// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package recurring manages ticket templates and the recurring schedules
// that raise tickets from them, and schedules of standard changes.
package recurring

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring/recurringdb"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrNotFound means no such template or schedule in the department.
	ErrNotFound = errors.New("recurring: not found")
	// ErrInUse means a template still has schedules.
	ErrInUse = errors.New("recurring: template is used by a schedule")
	// ErrForbidden means the caller may not see or set a template's tags.
	ErrForbidden = errors.New("recurring: not allowed")
)

// MaxTemplateTags bounds a template's default tags.
const MaxTemplateTags = tickets.MaxTagsPerTicket

// DB is what the service needs from the pool.
type DB interface {
	recurringdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// PermissionResolver checks what a user may do in a department.
type PermissionResolver interface {
	PermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (rbac.Set, error)
}

// Service implements templates, schedules and the scheduler.
type Service struct {
	db      DB
	q       *recurringdb.Queries
	tickets *tickets.Service
	perms   PermissionResolver
	now     func() time.Time
	tz      func(context.Context) (*time.Location, error)
	log     *slog.Logger
	// changes raises scheduled standard changes.
	changes ChangeRaiser
}

// NewService returns a Service. now may be nil for the real clock.
func NewService(db DB, ts *tickets.Service, perms PermissionResolver, now func() time.Time, log *slog.Logger) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: recurringdb.New(db), tickets: ts, perms: perms, now: now, log: log,
		tz: func(context.Context) (*time.Location, error) { return time.UTC, nil }}
}

// SetDefaultTimezone sets where a schedule's time zone comes from when it
// doesn't give one (the instance setting).
func (s *Service) SetDefaultTimezone(fn func(context.Context) (*time.Location, error)) { s.tz = fn }

// ---- Templates ----

// Template is the ticket a schedule raises.
type Template struct {
	ID            uuid.UUID
	Name          string
	Title         string
	DescriptionMD string
	Impact        tickets.Level
	Urgency       tickets.Level
	Priority      *tickets.Priority // nil: from the matrix
	CategoryID    *uuid.UUID
	AssigneeID    *uuid.UUID
	RequesterID   uuid.UUID
	DueAfterHours *int64
	// TagIDs are the default tags. Staff-only: nil unless the caller may
	// see tags (then non-nil, possibly empty).
	TagIDs    []uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TemplatePatch changes a template; nil fields are left alone. On
// create, Requester defaults to the actor and the levels to medium.
type TemplatePatch struct {
	Name          *string
	Title         *string
	Description   *string
	Impact        *tickets.Level
	Urgency       *tickets.Level
	Requester     *uuid.UUID
	Priority      tickets.Field[tickets.Priority]
	Category      tickets.Field[uuid.UUID]
	Assignee      tickets.Field[uuid.UUID]
	DueAfterHours tickets.Field[int64]
	// Tags replaces the default tags; needs ticket.read_internal.
	Tags *[]uuid.UUID
}

func (p TemplatePatch) apply(t *Template) {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&t.Name, p.Name)
	set(&t.Title, p.Title)
	set(&t.DescriptionMD, p.Description)
	if p.Impact != nil {
		t.Impact = *p.Impact
	}
	if p.Urgency != nil {
		t.Urgency = *p.Urgency
	}
	if p.Requester != nil {
		t.RequesterID = *p.Requester
	}
	if p.Priority.Set {
		t.Priority = p.Priority.Value
	}
	if p.Category.Set {
		t.CategoryID = p.Category.Value
	}
	if p.Assignee.Set {
		t.AssigneeID = p.Assignee.Value
	}
	if p.DueAfterHours.Set {
		t.DueAfterHours = p.DueAfterHours.Value
	}
}

func toTemplate(r recurringdb.TicketTemplate) Template {
	t := Template{
		ID: r.ID, Name: r.Name, Title: r.Title, DescriptionMD: r.DescriptionMd,
		Impact: tickets.LevelFromNum(r.Impact), Urgency: tickets.LevelFromNum(r.Urgency),
		CategoryID: ptrID(r.CategoryID), AssigneeID: ptrID(r.AssigneeID), RequesterID: r.RequesterID,
		DueAfterHours: r.DueAfterHours, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.Priority != nil {
		p := tickets.PriorityFromNum(*r.Priority)
		t.Priority = &p
	}
	return t
}

// checkTemplate validates a whole template against the department as it
// is now: people must still hold the right permissions there, and the
// category must be active.
func (s *Service) checkTemplate(ctx context.Context, q *recurringdb.Queries, dept uuid.UUID, t *Template) error {
	t.Name = strings.TrimSpace(t.Name)
	t.Title = strings.TrimSpace(t.Title)
	f := validate.FieldErrors{}
	if !validate.NonBlank(t.Name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	if !validate.NonBlank(t.Title, tickets.MaxTitleLen) {
		f.Add("title", fmt.Sprintf("is required (at most %d characters)", tickets.MaxTitleLen))
	}
	if len(t.DescriptionMD) > tickets.MaxBodyLen {
		f.Add("description_md", fmt.Sprintf("must be at most %d characters", tickets.MaxBodyLen))
	}
	if !t.Impact.Valid() {
		f.Add("impact", "must be high, medium or low")
	}
	if !t.Urgency.Valid() {
		f.Add("urgency", "must be high, medium or low")
	}
	if t.Priority != nil && !t.Priority.Valid() {
		f.Add("priority", "must be critical, high, medium, low or planning")
	}
	if t.DueAfterHours != nil && (*t.DueAfterHours < 1 || *t.DueAfterHours > 8760) {
		f.Add("due_after_hours", "must be between 1 and 8760 (a year)")
	}
	if t.CategoryID != nil {
		c, err := q.GetCategory(ctx, recurringdb.GetCategoryParams{ID: *t.CategoryID, DepartmentID: dept})
		switch {
		case errors.Is(err, sql.ErrNoRows) || (err == nil && c.ArchivedAt != nil):
			f.Add("category_id", "must be an active category of this department")
		case err != nil:
			return fmt.Errorf("check category: %w", err)
		}
	}
	if t.AssigneeID != nil {
		ok, err := s.holds(ctx, *t.AssigneeID, dept, rbac.TicketRead)
		if err != nil {
			return err
		}
		if !ok {
			f.Add("assignee_id", "must be a technician in this department")
		}
	}
	ok, err := s.holds(ctx, t.RequesterID, dept, rbac.TicketReadOwn)
	if err != nil {
		return err
	}
	if !ok {
		f.Add("requester_id", "must be a member of this department")
	}
	return f.Err()
}

func (s *Service) holds(ctx context.Context, user, dept uuid.UUID, p rbac.Permission) (bool, error) {
	set, err := s.perms.PermissionsFor(ctx, user, dept)
	if errors.Is(err, rbac.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check permissions: %w", err)
	}
	return set.Has(p), nil
}

// Templates lists a department's templates. seeTags says whether the
// caller may see tags (ticket.read_internal); otherwise TagIDs stay nil.
func (s *Service) Templates(ctx context.Context, dept uuid.UUID, seeTags bool) ([]Template, error) {
	rows, err := s.q.ListTemplates(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}
	out := make([]Template, len(rows))
	for i, r := range rows {
		out[i] = toTemplate(r)
	}
	if seeTags {
		if err := s.loadTemplateTags(ctx, s.q, dept, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// GetTemplate returns one template; seeTags as for Templates.
func (s *Service) GetTemplate(ctx context.Context, dept, id uuid.UUID, seeTags bool) (Template, error) {
	r, err := s.q.GetTemplate(ctx, recurringdb.GetTemplateParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	if err != nil {
		return Template{}, fmt.Errorf("get template: %w", err)
	}
	out := []Template{toTemplate(r)}
	if seeTags {
		if err := s.loadTemplateTags(ctx, s.q, dept, out); err != nil {
			return Template{}, err
		}
	}
	return out[0], nil
}

func (s *Service) loadTemplateTags(ctx context.Context, q *recurringdb.Queries, dept uuid.UUID, ts []Template) error {
	if len(ts) == 0 {
		return nil // an empty slice would render as NULL
	}
	ids := make([]uuid.UUID, len(ts))
	byID := map[uuid.UUID]*Template{}
	for i := range ts {
		ids[i] = ts[i].ID
		ts[i].TagIDs = []uuid.UUID{}
		byID[ts[i].ID] = &ts[i]
	}
	rows, err := q.TemplateTags(ctx, recurringdb.TemplateTagsParams{DepartmentID: dept, TemplateIds: ids})
	if err != nil {
		return fmt.Errorf("load template tags: %w", err)
	}
	for _, r := range rows {
		if t := byID[r.TemplateID]; t != nil {
			t.TagIDs = append(t.TagIDs, r.TagID)
		}
	}
	return nil
}

// checkTags validates a new set of default tags: every one an active tag
// of the department. It returns the set without duplicates.
func checkTags(ctx context.Context, q *recurringdb.Queries, dept uuid.UUID, want []uuid.UUID) ([]uuid.UUID, error) {
	seen := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, id := range want {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > MaxTemplateTags {
		return nil, validate.FieldErrors{"tag_ids": fmt.Sprintf("at most %d tags", MaxTemplateTags)}
	}
	if len(ids) == 0 {
		return ids, nil
	}
	active, err := q.ActiveTagIDs(ctx, recurringdb.ActiveTagIDsParams{DepartmentID: dept, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("check tags: %w", err)
	}
	if len(active) != len(ids) {
		// Unknown, archived or another department's: the same answer.
		return nil, validate.FieldErrors{"tag_ids": "must be active tags of this department"}
	}
	return ids, nil
}

// saveTags replaces a template's default tags.
func saveTags(ctx context.Context, q *recurringdb.Queries, dept, template uuid.UUID, ids []uuid.UUID) error {
	if err := q.ClearTemplateTags(ctx, recurringdb.ClearTemplateTagsParams{TemplateID: template, DepartmentID: dept}); err != nil {
		return fmt.Errorf("clear template tags: %w", err)
	}
	for _, id := range ids {
		if err := q.AddTemplateTag(ctx, recurringdb.AddTemplateTagParams{TemplateID: template, DepartmentID: dept, TagID: id}); err != nil {
			return fmt.Errorf("add template tag: %w", err)
		}
	}
	return nil
}

// CreateTemplate adds a template. seeTags says whether the caller may see
// and set tags (ticket.read_internal).
func (s *Service) CreateTemplate(ctx context.Context, actor audit.Actor, dept uuid.UUID, p TemplatePatch, seeTags bool) (Template, error) {
	if p.Tags != nil && !seeTags {
		return Template{}, ErrForbidden
	}
	t := Template{ID: uuid.Must(uuid.NewV7()), Impact: tickets.LevelMedium, Urgency: tickets.LevelMedium, RequesterID: actor.UserID}
	p.apply(&t)
	if err := s.checkTemplate(ctx, s.q, dept, &t); err != nil {
		return Template{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.InsertTemplate(ctx, templateParams(dept, t)); err != nil {
			return nameClash(err)
		}
		if p.Tags != nil {
			ids, err := checkTags(ctx, q, dept, *p.Tags)
			if err != nil {
				return err
			}
			if err := saveTags(ctx, q, dept, t.ID, ids); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.template_created", TargetType: "ticket_template", TargetID: t.ID,
			Details: map[string]any{"department_id": dept, "name": t.Name},
		})
	})
	if err != nil {
		return Template{}, err
	}
	return s.GetTemplate(ctx, dept, t.ID, seeTags)
}

// UpdateTemplate changes a template. Schedules pick the change up on
// their next run. seeTags as for CreateTemplate.
func (s *Service) UpdateTemplate(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, p TemplatePatch, seeTags bool) (Template, error) {
	if p.Tags != nil && !seeTags {
		return Template{}, ErrForbidden
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetTemplate(ctx, recurringdb.GetTemplateParams{ID: id, DepartmentID: dept})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load template: %w", err)
		}
		t := toTemplate(cur)
		p.apply(&t)
		if err := s.checkTemplate(ctx, q, dept, &t); err != nil {
			return err
		}
		ip := templateParams(dept, t)
		if err := q.UpdateTemplate(ctx, recurringdb.UpdateTemplateParams{
			ID: ip.ID, DepartmentID: ip.DepartmentID, Name: ip.Name, Title: ip.Title, DescriptionMd: ip.DescriptionMd,
			Impact: ip.Impact, Urgency: ip.Urgency, Priority: ip.Priority, CategoryID: ip.CategoryID,
			AssigneeID: ip.AssigneeID, RequesterID: ip.RequesterID, DueAfterHours: ip.DueAfterHours,
		}); err != nil {
			return nameClash(err)
		}
		if p.Tags != nil {
			ids, err := checkTags(ctx, q, dept, *p.Tags)
			if err != nil {
				return err
			}
			if err := saveTags(ctx, q, dept, id, ids); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.template_updated", TargetType: "ticket_template", TargetID: id,
			Details: map[string]any{"department_id": dept, "name": t.Name},
		})
	})
	if err != nil {
		return Template{}, err
	}
	return s.GetTemplate(ctx, dept, id, seeTags)
}

// DeleteTemplate removes a template that no schedule uses. Tickets raised
// from it keep everything but the link.
func (s *Service) DeleteTemplate(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetTemplate(ctx, recurringdb.GetTemplateParams{ID: id, DepartmentID: dept})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load template: %w", err)
		}
		if used, err := q.TemplateHasSchedules(ctx, id); err != nil {
			return fmt.Errorf("check schedules: %w", err)
		} else if used {
			return ErrInUse
		}
		if _, err := q.DeleteTemplate(ctx, recurringdb.DeleteTemplateParams{ID: id, DepartmentID: dept}); err != nil {
			if store.ConstraintOf(err) == store.ForeignKey {
				return ErrInUse // a schedule refers to it
			}
			return fmt.Errorf("delete template: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.template_deleted", TargetType: "ticket_template", TargetID: id,
			Details: map[string]any{"department_id": dept, "name": cur.Name},
		})
	})
}

func templateParams(dept uuid.UUID, t Template) recurringdb.InsertTemplateParams {
	p := recurringdb.InsertTemplateParams{
		ID: t.ID, DepartmentID: dept, Name: t.Name, Title: t.Title, DescriptionMd: t.DescriptionMD,
		Impact: t.Impact.Num(), Urgency: t.Urgency.Num(),
		CategoryID: nullID(t.CategoryID), AssigneeID: nullID(t.AssigneeID), RequesterID: t.RequesterID,
		DueAfterHours: t.DueAfterHours,
	}
	if t.Priority != nil {
		n := t.Priority.Num()
		p.Priority = &n
	}
	return p
}

func nameClash(err error) error {
	if store.UniqueTarget(err) == "ticket_templates_dept_name_key" {
		return validate.FieldErrors{"name": "is already used in this department"}
	}
	return fmt.Errorf("save template: %w", err)
}

func ptrID(n uuid.NullUUID) *uuid.UUID {
	if !n.Valid {
		return nil
	}
	return &n.UUID
}

func nullID(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}
