// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tickets is the ticket domain: creation, the status lifecycle,
// priority, assignment, public replies and internal notes, and the event
// trail.
//
// Every method takes a Caller with a resolved department scope, and every
// query is bound to Caller.DepartmentID. Callers without ticket.read see
// only tickets they requested; callers without ticket.read_internal never
// get internal notes or internal events. Both rules sit in the queries,
// not in handlers.
package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrNotFound means no such ticket, or one the caller may not see.
	ErrNotFound = errors.New("tickets: not found")
	// ErrForbidden means the caller can see the ticket but not do this.
	ErrForbidden = errors.New("tickets: not allowed")
	// ErrClosed means the ticket is closed and read-only.
	ErrClosed = errors.New("tickets: ticket is closed")
	// ErrStale means the ticket changed since the version the caller
	// named (If-Match).
	ErrStale = errors.New("tickets: changed since that version")
	// ErrInvalidTransition means the status change isn't allowed.
	ErrInvalidTransition = errors.New("tickets: status change not allowed")
)

// Field limits.
const (
	MaxTitleLen = 300
	MaxBodyLen  = 100_000
	MaxPageSize = 200
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	ticketsdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// PermissionResolver checks what another user may do in a department,
// for validating requesters and assignees. *rbac.Store implements it.
type PermissionResolver interface {
	PermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (rbac.Set, error)
}

// Service implements the ticket domain.
type Service struct {
	db    DB
	q     *ticketsdb.Queries
	perms PermissionResolver
	now   func() time.Time
	tz    func(context.Context) (*time.Location, error)
	store attachments.Store // nil: attachments disabled
	// Every change publishes to the outbox in its own transaction
	// (ADR 15). Always set: there's no way to turn it off by omission.
	outbox *outbox.Publisher
	sla    SLA // nil: no SLA policies or clocks
}

// NewService returns a Service. now may be nil for the real clock.
func NewService(db DB, perms PermissionResolver, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: ticketsdb.New(db), perms: perms, now: now, outbox: outbox.NewPublisher(now)}
}

// onlyRequester restricts queries to the caller's own tickets unless they
// may read every ticket in the department.
func (c Caller) onlyRequester() uuid.NullUUID {
	if c.Perms.Has(rbac.TicketRead) {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: c.UserID, Valid: true}
}

// Field is an optional patch field: Set says it was given, and a nil Value
// clears it.
type Field[T any] struct {
	Set   bool
	Value *T
}

// CreateInput is a new ticket.
type CreateInput struct {
	Title       string
	Description string
	// Requester defaults to the caller. Raising on someone else's behalf
	// needs ticket.update.
	Requester *uuid.UUID
	// Assignee needs ticket.assign.
	Assignee *uuid.UUID
	// Impact and urgency default to medium; anyone raising a ticket may
	// set them.
	Impact, Urgency Level
	// Priority overrides the matrix; needs ticket.update.
	Priority *Priority
	// DueAt needs ticket.update.
	DueAt *time.Time
	// Category is any active category of the department; anyone raising a
	// ticket may choose one.
	Category *uuid.UUID
	// Tags are active tags of the department. Tags are staff-only, so
	// setting them needs ticket.update and ticket.read_internal.
	Tags []uuid.UUID
}

// Create raises a ticket.
func (s *Service) Create(ctx context.Context, c Caller, in CreateInput) (Ticket, error) {
	if !c.Perms.Has(rbac.TicketCreate) {
		return Ticket{}, ErrForbidden
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Impact == "" {
		in.Impact = LevelMedium
	}
	if in.Urgency == "" {
		in.Urgency = LevelMedium
	}
	f := validate.FieldErrors{}
	checkText(f, "title", in.Title, MaxTitleLen, true)
	checkText(f, "description", in.Description, MaxBodyLen, false)
	if !in.Impact.Valid() {
		f.Add("impact", "must be high, medium or low")
	}
	if !in.Urgency.Valid() {
		f.Add("urgency", "must be high, medium or low")
	}
	if in.Priority != nil && !in.Priority.Valid() {
		f.Add("priority", "must be critical, high, medium, low or planning")
	}
	if err := f.Err(); err != nil {
		return Ticket{}, err
	}

	requester := c.UserID
	if in.Requester != nil && *in.Requester != c.UserID {
		if !c.Perms.Has(rbac.TicketUpdate) {
			return Ticket{}, ErrForbidden
		}
		if err := s.requireMember(ctx, c, *in.Requester, rbac.TicketReadOwn, "requester_id"); err != nil {
			return Ticket{}, err
		}
		requester = *in.Requester
	}
	if (in.Priority != nil || in.DueAt != nil) && !c.Perms.Has(rbac.TicketUpdate) {
		return Ticket{}, ErrForbidden
	}
	status := StatusNew
	var assignee uuid.NullUUID
	if in.Assignee != nil {
		if !c.Perms.Has(rbac.TicketAssign) {
			return Ticket{}, ErrForbidden
		}
		if err := s.requireMember(ctx, c, *in.Assignee, rbac.TicketRead, "assignee_id"); err != nil {
			return Ticket{}, err
		}
		assignee = uuid.NullUUID{UUID: *in.Assignee, Valid: true}
		status = StatusOpen // New → Open when a technician is assigned
	}
	priority, overridden := matrix(in.Impact, in.Urgency), false
	if in.Priority != nil {
		priority, overridden = *in.Priority, true
	}
	if in.Category != nil {
		if err := s.requireCategory(ctx, s.q, c.DepartmentID, *in.Category); err != nil {
			return Ticket{}, err
		}
	}
	var tags []uuid.UUID
	if len(in.Tags) > 0 {
		if !c.Perms.Has(rbac.TicketUpdate) || !c.canSeeTags() {
			return Ticket{}, ErrForbidden
		}
		var err error
		if tags, err = s.checkTags(ctx, s.q, c.DepartmentID, in.Tags); err != nil {
			return Ticket{}, err
		}
	}

	var out Ticket
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.insert(ctx, tx, newTicket{
			dept: c.DepartmentID, actor: c.UserID, title: in.Title, description: in.Description,
			requester: requester, assignee: assignee, status: status,
			impact: in.Impact, urgency: in.Urgency, priority: priority, overridden: overridden,
			dueAt: in.DueAt, category: in.Category, tags: tags,
		})
		if err != nil {
			return err
		}
		out, err = s.withTagsFor(ctx, s.q.WithTx(tx), c, out)
		return err
	})
	return out, err
}

// newTicket is a validated ticket ready to insert.
type newTicket struct {
	dept, actor        uuid.UUID // actor uuid.Nil for the system
	title, description string
	requester          uuid.UUID
	assignee           uuid.NullUUID
	status             Status
	impact, urgency    Level
	priority           Priority
	overridden         bool
	dueAt              *time.Time
	category           *uuid.UUID
	template, schedule uuid.NullUUID
	catchUp            bool
	createdDetails     map[string]any // extra fields for the created event
	// tags to start with; archived or unknown ones are dropped (the
	// caller has checked who may set them).
	tags []uuid.UUID
}

// insert allocates a number, writes the ticket and its opening events.
func (s *Service) insert(ctx context.Context, tx *sql.Tx, n newTicket) (Ticket, error) {
	q := s.q.WithTx(tx)
	number, err := q.NextTicketNumber(ctx, n.dept)
	if err != nil {
		return Ticket{}, fmt.Errorf("allocate number: %w", err)
	}
	id := uuid.Must(uuid.NewV7())
	if err := q.InsertTicket(ctx, ticketsdb.InsertTicketParams{
		ID: id, DepartmentID: n.dept, Number: number,
		Title: n.title, DescriptionMd: n.description,
		RequesterID: n.requester, AssigneeID: n.assignee, Status: string(n.status),
		Impact: levelNum[n.impact], Urgency: levelNum[n.urgency],
		Priority: priorityNum[n.priority], PriorityOverridden: n.overridden, DueAt: n.dueAt,
		CategoryID: nullable(n.category), TemplateID: n.template, ScheduleID: n.schedule, CatchUp: n.catchUp,
	}); err != nil {
		return Ticket{}, fmt.Errorf("insert ticket: %w", err)
	}
	ev := s.events(tx, id, n.dept, n.actor)
	after := map[string]any{"title": n.title, "status": n.status}
	for k, v := range n.createdDetails {
		after[k] = v
	}
	if err := ev.add(ctx, EventCreated, nil, after); err != nil {
		return Ticket{}, err
	}
	if n.assignee.Valid {
		if err := ev.add(ctx, EventAssigned, map[string]any{"assignee_id": nil}, map[string]any{"assignee_id": n.assignee.UUID}); err != nil {
			return Ticket{}, err
		}
	}
	if len(n.tags) > 0 {
		// Its own internal event: the created event is public, and must
		// not even say that tags were dropped.
		applied, dropped, err := s.initialTags(ctx, q, n.dept, id, n.tags)
		if err != nil {
			return Ticket{}, err
		}
		if len(applied) > 0 || dropped > 0 {
			after := tagsEventState(applied)
			if dropped > 0 {
				after["dropped"] = dropped
			}
			if err := ev.add(ctx, EventTagsChanged, tagsEventState(nil), after); err != nil {
				return Ticket{}, err
			}
		}
	}
	tagIDs, err := s.tagIDs(ctx, q, n.dept, id)
	if err != nil {
		return Ticket{}, err
	}
	if _, err := s.repick(ctx, ev, uuid.NullUUID{}, SLAFacts{Priority: n.priority, Category: n.category, Tags: tagIDs}); err != nil {
		return Ticket{}, err
	}
	if err := s.track(ctx, tx, SLAChange{TicketID: id, DepartmentID: n.dept, At: s.now(), Created: true, From: n.status, To: n.status}); err != nil {
		return Ticket{}, err
	}
	t, err := s.get(ctx, q, n.dept, number, uuid.NullUUID{})
	if err != nil {
		return Ticket{}, err
	}
	return t, ev.publish(ctx, t)
}

// requireCategory checks that a category belongs to the department and
// isn't archived. (The composite foreign key already stops another
// department's category; this gives a clear error and blocks archived ones.)
func (s *Service) requireCategory(ctx context.Context, q *ticketsdb.Queries, dept, id uuid.UUID) error {
	cat, err := q.GetCategory(ctx, ticketsdb.GetCategoryParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && cat.ArchivedAt != nil) {
		return validate.FieldErrors{"category_id": "must be an active category of this department"}
	}
	if err != nil {
		return fmt.Errorf("check category: %w", err)
	}
	return nil
}

// requireMember checks that user holds perm in the caller's department.
func (s *Service) requireMember(ctx context.Context, c Caller, user uuid.UUID, perm rbac.Permission, field string) error {
	p, err := s.perms.PermissionsFor(ctx, user, c.DepartmentID)
	if errors.Is(err, rbac.ErrNotFound) || (err == nil && !p.Has(perm)) {
		if perm == rbac.TicketRead {
			return validate.FieldErrors{field: "must be a technician in this department"}
		}
		return validate.FieldErrors{field: "must be a member of this department"}
	}
	if err != nil {
		return fmt.Errorf("check %s: %w", field, err)
	}
	return nil
}

func checkText(f validate.FieldErrors, field, v string, maxLen int, required bool) {
	switch {
	case required && strings.TrimSpace(v) == "":
		f.Add(field, "is required")
	case len(v) > maxLen:
		f.Add(field, fmt.Sprintf("must be at most %d characters", maxLen))
	}
}

// Get returns one ticket by its number.
func (s *Service) Get(ctx context.Context, c Caller, number int64) (Ticket, error) {
	t, err := s.get(ctx, s.q, c.DepartmentID, number, c.onlyRequester())
	if err != nil {
		return Ticket{}, err
	}
	return s.withTagsFor(ctx, s.q, c, t)
}

func (s *Service) get(ctx context.Context, q *ticketsdb.Queries, dept uuid.UUID, number int64, only uuid.NullUUID) (Ticket, error) {
	r, err := q.GetTicket(ctx, ticketsdb.GetTicketParams{DepartmentID: dept, Number: number, OnlyRequester: only})
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, ErrNotFound
	}
	if err != nil {
		return Ticket{}, fmt.Errorf("get ticket: %w", err)
	}
	return toTicket(r), nil
}

func toTicket(r ticketsdb.TicketDetail) Ticket {
	t := Ticket{
		ID: r.ID, DepartmentID: r.DepartmentID, Number: r.Number, Key: ticketKey(r.TicketPrefix, r.Number),
		Title: r.Title, DescriptionMD: r.DescriptionMd,
		Requester: Person{ID: r.RequesterID, Username: r.RequesterUsername, DisplayName: r.RequesterDisplayName},
		Status:    Status(r.Status), Impact: levelFrom(r.Impact), Urgency: levelFrom(r.Urgency),
		Priority: priorityFrom(r.Priority), PriorityOverridden: r.PriorityOverridden,
		DueAt: r.DueAt, ResolvedAt: r.ResolvedAt, ClosedAt: r.ClosedAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Version: r.Version,
	}
	if r.AssigneeID.Valid {
		t.Assignee = &Person{ID: r.AssigneeID.UUID, Username: deref(r.AssigneeUsername), DisplayName: deref(r.AssigneeDisplayName)}
	}
	if r.CategoryID.Valid {
		t.Category = &Category{ID: r.CategoryID.UUID, Name: deref(r.CategoryName)}
	}
	if r.TemplateID.Valid {
		t.TemplateID = &r.TemplateID.UUID
	}
	if r.ScheduleID.Valid {
		t.ScheduleID = &r.ScheduleID.UUID
	}
	t.CatchUp = r.CatchUp
	return t
}

// Filter narrows List. ParseQuery builds one from the query language; the
// API's individual parameters set fields directly.
type Filter struct {
	Statuses   []Status
	Priorities []Priority

	Assignee     *uuid.UUID
	AssigneeName string
	Unassigned   bool

	Requester     *uuid.UUID
	RequesterName string

	Category     *uuid.UUID
	CategoryName string
	NoCategory   bool

	// Tags: each inner list is "any of these tag names"; every list must
	// match. NoTags: untagged tickets. Staff only.
	Tags   [][]string
	NoTags bool

	// SLA: SLABreached or SLAAtRisk. Staff only.
	SLA string

	Due   string     // DueOverdue, DueWeek, DueNone, DueAny or ""
	DueOn *DateRange // due:<date>
	// Created and Updated filter by day, in the instance timezone.
	Created *DateRange
	Updated *DateRange

	Text string // full-text search
	// Sort is SortNewest (the default without text), SortOldest,
	// SortUpdated, SortPriority or SortRelevance (the default with text).
	Sort string

	Cursor string // from the previous page
	Limit  int
}

// Patch is a partial update. Assignee needs ticket.assign; everything else
// needs ticket.update.
type Patch struct {
	Title       *string
	Description *string
	Status      *Status
	Impact      *Level
	Urgency     *Level
	// Priority overrides the matrix. ResetPriority returns to the matrix.
	Priority      *Priority
	ResetPriority bool
	DueAt         Field[time.Time]
	Category      Field[uuid.UUID]
	Assignee      Field[uuid.UUID]
	// Tags replaces the ticket's tags with exactly these; needs
	// ticket.update and ticket.read_internal (tags are staff-only).
	Tags *[]uuid.UUID
	// IfMatch: only if the ticket is still at one of these versions.
	IfMatch IfMatch
}

func (p Patch) needsUpdate() bool {
	return p.Title != nil || p.Description != nil || p.Status != nil || p.Impact != nil ||
		p.Urgency != nil || p.Priority != nil || p.ResetPriority || p.DueAt.Set || p.Category.Set || p.Tags != nil
}

// Update applies a patch, recording an event for each kind of change.
func (s *Service) Update(ctx context.Context, c Caller, number int64, p Patch) (Ticket, error) {
	if p.needsUpdate() && !c.Perms.Has(rbac.TicketUpdate) {
		return Ticket{}, ErrForbidden
	}
	if p.Assignee.Set && !c.Perms.Has(rbac.TicketAssign) {
		return Ticket{}, ErrForbidden
	}
	if p.Tags != nil && !c.canSeeTags() {
		return Ticket{}, ErrForbidden
	}
	f := validate.FieldErrors{}
	if p.Title != nil {
		*p.Title = strings.TrimSpace(*p.Title)
		checkText(f, "title", *p.Title, MaxTitleLen, true)
	}
	if p.Description != nil {
		checkText(f, "description", *p.Description, MaxBodyLen, false)
	}
	if p.Status != nil && !p.Status.Valid() {
		f.Add("status", "unknown status")
	}
	if p.Impact != nil && !p.Impact.Valid() {
		f.Add("impact", "must be high, medium or low")
	}
	if p.Urgency != nil && !p.Urgency.Valid() {
		f.Add("urgency", "must be high, medium or low")
	}
	if p.Priority != nil && !p.Priority.Valid() {
		f.Add("priority", "must be critical, high, medium, low or planning")
	}
	if p.Priority != nil && p.ResetPriority {
		f.Add("priority", "can't both set and reset the priority")
	}
	if err := f.Err(); err != nil {
		return Ticket{}, err
	}
	if p.Assignee.Set && p.Assignee.Value != nil {
		if err := s.requireMember(ctx, c, *p.Assignee.Value, rbac.TicketRead, "assignee_id"); err != nil {
			return Ticket{}, err
		}
	}

	var out Ticket
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := s.lock(ctx, q, c, number)
		if err != nil {
			return err
		}
		if err := checkVersion(cur, p.IfMatch); err != nil {
			return err
		}
		next := cur
		ev := s.events(tx, cur.ID, c.DepartmentID, c.UserID)

		before, after := map[string]any{}, map[string]any{}
		if p.Title != nil && *p.Title != cur.Title {
			before["title"], after["title"] = cur.Title, *p.Title
			next.Title = *p.Title
		}
		if p.Description != nil && *p.Description != cur.DescriptionMd {
			before["description"], after["description"] = cur.DescriptionMd, *p.Description
			next.DescriptionMd = *p.Description
		}
		if len(after) > 0 {
			if err := ev.add(ctx, EventFieldsChanged, before, after); err != nil {
				return err
			}
		}

		if p.Impact != nil {
			next.Impact = levelNum[*p.Impact]
		}
		if p.Urgency != nil {
			next.Urgency = levelNum[*p.Urgency]
		}
		switch {
		case p.Priority != nil:
			next.Priority, next.PriorityOverridden = priorityNum[*p.Priority], true
		case p.ResetPriority:
			next.PriorityOverridden = false
		}
		if !next.PriorityOverridden {
			next.Priority = priorityNum[matrix(levelFrom(next.Impact), levelFrom(next.Urgency))]
		}
		if next.Impact != cur.Impact || next.Urgency != cur.Urgency || next.Priority != cur.Priority || next.PriorityOverridden != cur.PriorityOverridden {
			if err := ev.add(ctx, EventPriorityChanged, priorityState(cur), priorityState(next)); err != nil {
				return err
			}
		}

		if p.DueAt.Set && !sameTime(cur.DueAt, p.DueAt.Value) {
			next.DueAt = p.DueAt.Value
			if err := ev.add(ctx, EventDueChanged, map[string]any{"due_at": cur.DueAt}, map[string]any{"due_at": p.DueAt.Value}); err != nil {
				return err
			}
		}

		if p.Category.Set {
			want := nullable(p.Category.Value)
			if want != cur.CategoryID {
				if want.Valid {
					if err := s.requireCategory(ctx, q, c.DepartmentID, want.UUID); err != nil {
						return err
					}
				}
				next.CategoryID = want
				if err := ev.add(ctx, EventCategoryChanged, map[string]any{"category_id": nullID(cur.CategoryID)}, map[string]any{"category_id": nullID(want)}); err != nil {
					return err
				}
			}
		}

		tagsChanged := false
		if p.Tags != nil {
			before, after, changed, err := s.setTags(ctx, q, c.DepartmentID, cur.ID, *p.Tags)
			if err != nil {
				return err
			}
			tagsChanged = changed
			if changed {
				if err := ev.add(ctx, EventTagsChanged, tagsEventState(before), tagsEventState(after)); err != nil {
					return err
				}
			}
		}

		if p.Assignee.Set {
			want := nullable(p.Assignee.Value)
			if want != cur.AssigneeID {
				next.AssigneeID = want
				if err := ev.add(ctx, EventAssigned, map[string]any{"assignee_id": nullID(cur.AssigneeID)}, map[string]any{"assignee_id": nullID(want)}); err != nil {
					return err
				}
				if want.Valid && Status(cur.Status) == StatusNew && p.Status == nil {
					setStatus(&next, StatusOpen, s.now())
				}
			}
		}

		if p.Status != nil && Status(cur.Status) != *p.Status {
			if !canSetManually(Status(cur.Status), *p.Status) {
				return ErrInvalidTransition
			}
			setStatus(&next, *p.Status, s.now())
		}
		if next.Status != cur.Status {
			if err := ev.add(ctx, EventStatusChanged, map[string]any{"status": cur.Status}, map[string]any{"status": next.Status}); err != nil {
				return err
			}
		}

		if err := s.write(ctx, q, next); err != nil {
			return err
		}
		// Triage changes re-pick the SLA policy until the ticket is done.
		policyChanged := false
		if (tagsChanged || next.Priority != cur.Priority || next.CategoryID != cur.CategoryID) && !isDone(Status(next.Status)) {
			tagIDs, err := s.tagIDs(ctx, q, c.DepartmentID, cur.ID)
			if err != nil {
				return err
			}
			f := SLAFacts{Priority: priorityFrom(next.Priority), Category: ptrUUID(next.CategoryID), Tags: tagIDs}
			if policyChanged, err = s.repick(ctx, ev, cur.SlaPolicyID, f); err != nil {
				return err
			}
		}
		if policyChanged || next.Status != cur.Status {
			if err := s.track(ctx, tx, SLAChange{
				TicketID: cur.ID, DepartmentID: c.DepartmentID, At: s.now(),
				From: Status(cur.Status), To: Status(next.Status), PolicyChanged: policyChanged,
			}); err != nil {
				return err
			}
		}
		if out, err = s.get(ctx, q, c.DepartmentID, number, uuid.NullUUID{}); err != nil {
			return err
		}
		if err := ev.publish(ctx, out); err != nil {
			return err
		}
		out, err = s.withTagsFor(ctx, q, c, out)
		return err
	})
	return out, err
}

func priorityState(t ticketsdb.LockTicketRow) map[string]any {
	return map[string]any{
		"impact": levelFrom(t.Impact), "urgency": levelFrom(t.Urgency),
		"priority": priorityFrom(t.Priority), "priority_overridden": t.PriorityOverridden,
	}
}

// setStatus moves a ticket to a status and keeps the timestamps in step:
// resolved_at is set on resolving and cleared on reopening, closed_at on
// closing.
func setStatus(t *ticketsdb.LockTicketRow, to Status, now time.Time) {
	t.Status = string(to)
	switch to {
	case StatusResolved:
		t.ResolvedAt, t.ClosedAt = &now, nil
	case StatusClosed:
		if t.ResolvedAt == nil {
			t.ResolvedAt = &now
		}
		t.ClosedAt = &now
	default:
		t.ResolvedAt, t.ClosedAt = nil, nil
	}
}

// lock loads and locks a ticket the caller can see, refusing closed ones.
func (s *Service) lock(ctx context.Context, q *ticketsdb.Queries, c Caller, number int64) (ticketsdb.LockTicketRow, error) {
	t, err := q.LockTicket(ctx, ticketsdb.LockTicketParams{DepartmentID: c.DepartmentID, Number: number, OnlyRequester: c.onlyRequester()})
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("lock ticket: %w", err)
	}
	if Status(t.Status) == StatusClosed {
		return t, ErrClosed
	}
	return t, nil
}

// IfMatch makes a change conditional: it only happens if the ticket is
// at one of these versions. Nil means no condition; empty never matches.
type IfMatch *[]int64

func checkVersion(cur ticketsdb.LockTicketRow, want IfMatch) error {
	if want == nil {
		return nil
	}
	if slices.Contains(*want, cur.Version) {
		return nil
	}
	return ErrStale
}

func (s *Service) write(ctx context.Context, q *ticketsdb.Queries, t ticketsdb.LockTicketRow) error {
	err := q.UpdateTicket(ctx, ticketsdb.UpdateTicketParams{
		ID: t.ID, DepartmentID: t.DepartmentID,
		Title: t.Title, DescriptionMd: t.DescriptionMd, AssigneeID: t.AssigneeID, Status: t.Status,
		Impact: t.Impact, Urgency: t.Urgency, Priority: t.Priority, PriorityOverridden: t.PriorityOverridden,
		DueAt: t.DueAt, ResolvedAt: t.ResolvedAt, ClosedAt: t.ClosedAt, CategoryID: t.CategoryID,
	})
	if err != nil {
		return fmt.Errorf("update ticket: %w", err)
	}
	return nil
}

// MessageInput is a reply or note.
type MessageInput struct {
	Body       string
	Visibility Visibility // default public
	// SetStatus changes the status in the same step (for example reply and
	// set "waiting on requester"); needs ticket.update.
	SetStatus *Status
	// Uploads are files already stored by StoreUpload. A message needs
	// text, uploads or both. AddMessage owns them from the call on: if it
	// fails, they are discarded.
	Uploads []Upload
	// IfMatch: only if the ticket is still at one of these versions.
	IfMatch IfMatch
}

func (in MessageInput) withDefaults() MessageInput {
	if in.Visibility == "" {
		in.Visibility = Public
	}
	return in
}

func (in MessageInput) validate(filesComing bool) error {
	f := validate.FieldErrors{}
	checkText(f, "body", in.Body, MaxBodyLen, !filesComing && len(in.Uploads) == 0)
	if in.Visibility != Public && in.Visibility != Internal {
		f.Add("visibility", "must be public or internal")
	}
	if in.SetStatus != nil && !in.SetStatus.Valid() {
		f.Add("status", "unknown status")
	}
	if len(in.Uploads) > attachments.MaxFilesPerMessage {
		f.Add("files", fmt.Sprintf("at most %d files per message", attachments.MaxFilesPerMessage))
	}
	return f.Err()
}

func checkMessagePerms(c Caller, cur ticketsdb.LockTicketRow, in MessageInput) error {
	isRequester := cur.RequesterID == c.UserID
	switch in.Visibility {
	case Internal:
		if !c.Perms.Has(rbac.TicketNote) {
			return ErrForbidden
		}
	case Public:
		canReply := c.Perms.Has(rbac.TicketReply) || (isRequester && c.Perms.Has(rbac.TicketReplyOwn))
		if !canReply {
			return ErrForbidden
		}
	}
	if in.SetStatus != nil && !c.Perms.Has(rbac.TicketUpdate) {
		return ErrForbidden
	}
	return nil
}

// AddMessage posts a public reply or an internal note, with any uploads.
//
//   - Internal notes need ticket.note.
//   - Public replies need ticket.reply, or ticket.reply_own on your own
//     ticket.
//   - A requester's reply reopens a ticket that was waiting on them or
//     resolved; a technician's first public reply opens a new ticket.
func (s *Service) AddMessage(ctx context.Context, c Caller, number int64, in MessageInput) (msg Message, out Ticket, err error) {
	defer func() {
		if err != nil && len(in.Uploads) > 0 {
			s.DiscardUploads(in.Uploads)
		}
	}()
	in = in.withDefaults()
	if err := in.validate(false); err != nil {
		return Message{}, Ticket{}, err
	}

	err = s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := s.lock(ctx, q, c, number)
		if err != nil {
			return err
		}
		if err := checkVersion(cur, in.IfMatch); err != nil {
			return err
		}
		if err := checkMessagePerms(c, cur, in); err != nil {
			return err
		}
		isRequester := cur.RequesterID == c.UserID

		next := cur
		now := s.now()
		if in.Visibility == Public {
			switch st := Status(cur.Status); {
			case isRequester && (st == StatusWaitingRequester || st == StatusResolved):
				setStatus(&next, StatusOpen, now)
			case !isRequester && st == StatusNew:
				setStatus(&next, StatusOpen, now)
			}
		}
		if in.SetStatus != nil && Status(next.Status) != *in.SetStatus {
			if !canSetManually(Status(next.Status), *in.SetStatus) {
				return ErrInvalidTransition
			}
			setStatus(&next, *in.SetStatus, now)
		}

		id := uuid.Must(uuid.NewV7())
		if err := q.InsertMessage(ctx, ticketsdb.InsertMessageParams{
			ID: id, TicketID: cur.ID, DepartmentID: c.DepartmentID, AuthorID: c.UserID,
			BodyMd: in.Body, Visibility: string(in.Visibility),
		}); err != nil {
			return fmt.Errorf("insert message: %w", err)
		}
		atts, err := insertAttachments(ctx, q, c, cur.ID, id, in.Uploads)
		if err != nil {
			return err
		}
		ev := s.events(tx, cur.ID, c.DepartmentID, c.UserID)
		after := map[string]any{"message_id": id}
		if len(atts) > 0 {
			after["attachments"] = len(atts)
		}
		ev.message = &messageSnapshot{ID: id, Visibility: in.Visibility, BodyMD: in.Body, Attachments: len(atts)}
		if err := ev.addWith(ctx, EventMessageAdded, in.Visibility, nil, after); err != nil {
			return err
		}
		if next.Status != cur.Status {
			if err := ev.add(ctx, EventStatusChanged, map[string]any{"status": cur.Status}, map[string]any{"status": next.Status}); err != nil {
				return err
			}
		}
		// Always written, so updated_at reflects the latest activity.
		if err := s.write(ctx, q, next); err != nil {
			return err
		}
		author, err := q.GetPerson(ctx, c.UserID)
		if err != nil {
			return fmt.Errorf("load author: %w", err)
		}
		for i := range atts {
			atts[i].CreatedAt = now
		}
		msg = Message{
			ID: id, Author: Person{ID: author.ID, Username: author.Username, DisplayName: author.DisplayName},
			BodyMD: in.Body, Visibility: in.Visibility, Attachments: atts, CreatedAt: now,
		}
		if err := s.track(ctx, tx, SLAChange{
			TicketID: cur.ID, DepartmentID: c.DepartmentID, At: now,
			From: Status(cur.Status), To: Status(next.Status),
			PublicStaffReply: in.Visibility == Public && !isRequester,
		}); err != nil {
			return err
		}
		if out, err = s.get(ctx, q, c.DepartmentID, number, uuid.NullUUID{}); err != nil {
			return err
		}
		if err := ev.publish(ctx, out); err != nil {
			return err
		}
		out, err = s.withTagsFor(ctx, q, c, out)
		return err
	})
	return msg, out, err
}

// Messages returns a ticket's timeline of messages, oldest first. Internal
// notes are included only for callers with ticket.read_internal.
func (s *Service) Messages(ctx context.Context, c Caller, number int64) ([]Message, error) {
	out, _, err := s.messages(ctx, c, number, uuid.NullUUID{}, -1)
	return out, err
}

// MessagesPage is Messages a page at a time (ADR 21).
func (s *Service) MessagesPage(ctx context.Context, c Caller, number int64, p page.Request) ([]Message, string, error) {
	var after uuid.NullUUID
	if p.Cursor != "" {
		if page.Decode(p.Cursor, "messages", &after.UUID) != nil {
			return nil, "", page.ErrCursor
		}
		after.Valid = true
	}
	out, _, err := s.messages(ctx, c, number, after, int64(p.Limit+1))
	if err != nil {
		return nil, "", err
	}
	out, next := page.Trim(out, p.Limit, "messages", func(m Message) any { return m.ID })
	return out, next, nil
}

func (s *Service) messages(ctx context.Context, c Caller, number int64, after uuid.NullUUID, maxRows int64) ([]Message, string, error) {
	t, err := s.Get(ctx, c, number)
	if err != nil {
		return nil, "", err
	}
	rows, err := s.q.ListMessages(ctx, ticketsdb.ListMessagesParams{
		DepartmentID: c.DepartmentID, TicketID: t.ID, IncludeInternal: c.Perms.Has(rbac.TicketReadInternal),
		After: after, MaxRows: maxRows,
	})
	if err != nil {
		return nil, "", fmt.Errorf("list messages: %w", err)
	}
	atts, err := s.attachmentsByMessage(ctx, c, t.ID)
	if err != nil {
		return nil, "", err
	}
	out := make([]Message, len(rows))
	for i, r := range rows {
		out[i] = Message{
			ID: r.ID, Author: Person{ID: r.AuthorID, Username: r.AuthorUsername, DisplayName: r.AuthorDisplayName},
			BodyMD: r.BodyMd, Visibility: Visibility(r.Visibility), Attachments: atts[r.ID], CreatedAt: r.CreatedAt,
		}
	}
	return out, "", nil
}

// Events returns a ticket's activity trail, oldest first, filtered like
// Messages.
func (s *Service) Events(ctx context.Context, c Caller, number int64) ([]Event, error) {
	return s.listEvents(ctx, c, number, uuid.NullUUID{}, -1)
}

// EventsPage is Events a page at a time (ADR 21).
func (s *Service) EventsPage(ctx context.Context, c Caller, number int64, p page.Request) ([]Event, string, error) {
	var after uuid.NullUUID
	if p.Cursor != "" {
		if page.Decode(p.Cursor, "events", &after.UUID) != nil {
			return nil, "", page.ErrCursor
		}
		after.Valid = true
	}
	out, err := s.listEvents(ctx, c, number, after, int64(p.Limit+1))
	if err != nil {
		return nil, "", err
	}
	out, next := page.Trim(out, p.Limit, "events", func(e Event) any { return e.ID })
	return out, next, nil
}

func (s *Service) listEvents(ctx context.Context, c Caller, number int64, after uuid.NullUUID, maxRows int64) ([]Event, error) {
	t, err := s.Get(ctx, c, number)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListEvents(ctx, ticketsdb.ListEventsParams{
		DepartmentID: c.DepartmentID, TicketID: t.ID, IncludeInternal: c.Perms.Has(rbac.TicketReadInternal),
		After: after, MaxRows: maxRows,
	})
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	out := make([]Event, len(rows))
	for i, r := range rows {
		e := Event{ID: r.ID, Type: r.Type, Visibility: Visibility(r.Visibility), CreatedAt: r.CreatedAt}
		_ = json.Unmarshal(r.Before, &e.Before)
		_ = json.Unmarshal(r.After, &e.After)
		if r.ActorID.Valid {
			e.Actor = &Person{ID: r.ActorID.UUID, Username: deref(r.ActorUsername), DisplayName: deref(r.ActorDisplayName)}
		}
		out[i] = e
	}
	return out, nil
}

// CloseResolved closes tickets resolved longer ago than their department's
// auto-close period, recording a system event for each.
func (s *Service) CloseResolved(ctx context.Context) (int, error) {
	now := s.now()
	var n int
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		rows, err := q.CloseResolved(ctx, now)
		if err != nil {
			return fmt.Errorf("close resolved: %w", err)
		}
		for _, r := range rows {
			ev := s.events(tx, r.ID, r.DepartmentID, uuid.Nil)
			if err := ev.add(ctx, EventStatusChanged, map[string]any{"status": StatusResolved}, map[string]any{"status": StatusClosed, "reason": "auto_close"}); err != nil {
				return err
			}
			if err := s.track(ctx, tx, SLAChange{TicketID: r.ID, DepartmentID: r.DepartmentID, At: now, From: StatusResolved, To: StatusClosed}); err != nil {
				return err
			}
			t, err := s.get(ctx, q, r.DepartmentID, r.Number, uuid.NullUUID{})
			if err != nil {
				return err
			}
			if err := ev.publish(ctx, t); err != nil {
				return err
			}
		}
		n = len(rows)
		return nil
	})
	return n, err
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func nullable(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}

func nullID(n uuid.NullUUID) any {
	if !n.Valid {
		return nil
	}
	return n.UUID
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
