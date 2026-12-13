// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/changes/changesdb"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// DB is what the service needs from the store.
type DB interface {
	changesdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service is change control.
type Service struct {
	db    DB
	q     *changesdb.Queries
	perms PermissionResolver
	store attachments.Store
	now   func() time.Time
	// outbox takes approval events (ADR 38).
	outbox *outbox.Publisher
}

// NewService returns a Service; now may be nil.
func NewService(db DB, perms PermissionResolver, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, perms: perms, q: changesdb.New(db), now: now, outbox: outbox.NewPublisher(now)}
}

// Content is what a change says.
type Content struct {
	Title          string
	Type           Type
	Risk           Risk
	Implementation string
	Rollback       string
	Planned        *Window
}

func (d *Content) check() error {
	d.Title = strings.TrimSpace(d.Title)
	errs := validate.FieldErrors{}
	if !validate.NonBlank(d.Title, MaxTitleLen) {
		errs.Add("title", "enter a title of at most 300 characters")
	}
	switch d.Type {
	case Normal, Emergency:
	case Standard:
		// Otherwise anyone could skip approval by saying so.
		errs.Add("type", "standard changes are raised from a template")
	default:
		errs.Add("type", "choose normal or emergency")
	}
	if !d.Risk.valid() {
		errs.Add("risk", "choose low, medium or high")
	}
	if utf8.RuneCountInString(d.Implementation) > MaxPlanLen {
		errs.Add("implementation_md", "the plan is too long")
	}
	if utf8.RuneCountInString(d.Rollback) > MaxPlanLen {
		errs.Add("rollback_md", "the plan is too long")
	}
	if w := d.Planned; w != nil {
		w.Start, w.End = w.Start.UTC().Round(time.Microsecond), w.End.UTC().Round(time.Microsecond)
		if !w.End.After(w.Start) {
			errs.Add("planned_end", "must be after the start")
		}
	}
	return errs.Err()
}

// ready checks what an approver needs to see.
func ready(implementation, rollback string, planned bool) error {
	errs := validate.FieldErrors{}
	if strings.TrimSpace(implementation) == "" {
		errs.Add("implementation_md", "say how the change will be made")
	}
	if strings.TrimSpace(rollback) == "" {
		errs.Add("rollback_md", "say how to undo it")
	}
	if !planned {
		errs.Add("planned_start", "choose when it's planned")
	}
	return errs.Err()
}

func window(start, end *time.Time) *Window {
	if start == nil || end == nil {
		return nil
	}
	return &Window{Start: *start, End: *end}
}

func bounds(w *Window) (start, end *time.Time) {
	if w == nil {
		return nil, nil
	}
	return &w.Start, &w.End
}

// get loads a change the caller may see.
func get(ctx context.Context, q *changesdb.Queries, c Caller, number int64) (changesdb.GetChangeRow, error) {
	if !c.Perms.Has(rbac.ChangeRead) {
		return changesdb.GetChangeRow{}, ErrNotFound
	}
	r, err := q.GetChange(ctx, changesdb.GetChangeParams{DepartmentID: c.DepartmentID, Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, fmt.Errorf("get change: %w", err)
	}
	return r, nil
}

func view(c Caller, r changesdb.GetChangeRow) Change {
	x := r.Change
	t, s := Type(x.Type), Status(x.Status)
	return Change{
		ID: x.ID, Number: x.Number, Key: Key(r.TicketPrefix, x.Number), Title: x.Title,
		Type: t, Risk: Risk(x.Risk), Status: s,
		Implementation: x.ImplementationMd, Rollback: x.RollbackMd,
		Planned:  window(x.PlannedStartAt, x.PlannedEndAt),
		RaisedBy: x.RaisedBy, RaisedByName: r.RaisedByName,
		StartedBy: x.StartedBy, StartedAt: x.StartedAt, FinishedAt: x.FinishedAt, ReviewedAt: x.ReviewedAt,
		StartedByName: r.StartedByName,
		Version:       x.Version, PlanVersion: x.PlanVersion, CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt,
		Editable:       c.owns(x.RaisedBy) && editable(t, s),
		FilesRemovable: c.owns(x.RaisedBy) && removable(s) && t != Standard,
		TemplateID:     x.TemplateID,
		Next:           c.allowed(t, s, x.RaisedBy, false),
	}
}

// Get returns a change by its number.
func (s *Service) Get(ctx context.Context, c Caller, number int64) (Change, error) {
	r, err := get(ctx, s.q, c, number)
	if err != nil {
		return Change{}, err
	}
	out := view(c, r)
	files, err := s.q.ListFiles(ctx, changesdb.ListFilesParams{ChangeID: nullID(out.ID), DepartmentID: c.DepartmentID})
	if err != nil {
		return Change{}, fmt.Errorf("list files: %w", err)
	}
	if err := s.approvals(ctx, c, &out); err != nil {
		return Change{}, err
	}
	out.Files = make([]File, len(files))
	for i, f := range files {
		out.Files[i] = File{ID: f.ID, Filename: f.Filename, ContentType: f.ContentType, Size: f.SizeBytes, CreatedAt: f.CreatedAt}
	}
	return out, nil
}

// Create raises a change, as a draft. It needs change.create.
func (s *Service) Create(ctx context.Context, c Caller, d Content) (Change, error) {
	if !c.Perms.Has(rbac.ChangeCreate) {
		return Change{}, ErrForbidden
	}
	if err := d.check(); err != nil {
		return Change{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Change{}, fmt.Errorf("new id: %w", err)
	}
	var number int64
	err = s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.NextChangeNumber(ctx, c.DepartmentID)
		if err != nil {
			return fmt.Errorf("next number: %w", err)
		}
		number = n
		start, end := bounds(d.Planned)
		if err := q.InsertChange(ctx, changesdb.InsertChangeParams{
			ID: id, DepartmentID: c.DepartmentID, Number: n, Title: d.Title, Type: string(d.Type), Risk: string(d.Risk),
			ImplementationMd: d.Implementation, RollbackMd: d.Rollback,
			PlannedStartAt: start, PlannedEndAt: end, RaisedBy: c.UserID,
		}); err != nil {
			return fmt.Errorf("insert change: %w", err)
		}
		return event(ctx, q, c, id, "created", nil, map[string]any{"title": d.Title, "type": d.Type, "risk": d.Risk})
	})
	if err != nil {
		return Change{}, err
	}
	return s.Get(ctx, c, number)
}

// mutate runs fn on a change the caller may change, in one transaction,
// and writes back what fn leaves in it.
func (s *Service) mutate(ctx context.Context, c Caller, number int64, match IfMatch,
	fn func(tx *sql.Tx, q *changesdb.Queries, r changesdb.GetChangeRow, x *changesdb.Change) (bool, error),
) (Change, error) {
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := get(ctx, q, c, number)
		if err != nil {
			return err
		}
		if !c.owns(r.Change.RaisedBy) {
			return ErrForbidden
		}
		if match != nil && !slices.Contains(*match, r.Change.Version) {
			return ErrStale
		}
		x := r.Change
		dirty, err := fn(tx, q, r, &x)
		if err != nil || !dirty {
			return err
		}
		return update(ctx, q, c, x)
	})
	if err != nil {
		return Change{}, err
	}
	return s.Get(ctx, c, number)
}

// update writes a change's row, which also moves its version on.
func update(ctx context.Context, q *changesdb.Queries, c Caller, x changesdb.Change) error {
	if err := q.UpdateChange(ctx, changesdb.UpdateChangeParams{
		ID: x.ID, DepartmentID: c.DepartmentID, Title: x.Title, Type: x.Type, Risk: x.Risk, Status: x.Status,
		ImplementationMd: x.ImplementationMd, RollbackMd: x.RollbackMd,
		PlannedStartAt: x.PlannedStartAt, PlannedEndAt: x.PlannedEndAt,
		StartedBy: x.StartedBy, StartedAt: x.StartedAt, FinishedAt: x.FinishedAt, ReviewedAt: x.ReviewedAt,
		PlanVersion: x.PlanVersion,
	}); err != nil {
		return fmt.Errorf("update change: %w", err)
	}
	return nil
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// planChanged records that what an approver would be approving has
// changed: a new plan version, no decisions on it yet, and a scheduled
// change goes back to wait. again reports that approvers who were asked, or
// had answered, must be asked again.
func planChanged(ctx context.Context, q *changesdb.Queries, x *changesdb.Change, before, after map[string]any) (again bool, err error) {
	x.PlanVersion++
	n, err := q.ResetDecisions(ctx, changesdb.ResetDecisionsParams{ChangeID: x.ID, DepartmentID: x.DepartmentID})
	if err != nil {
		return false, fmt.Errorf("reset approvals: %w", err)
	}
	if n > 0 {
		after["approvals_reset"] = true
	}
	if Status(x.Status) == Scheduled {
		x.Status = string(AwaitingApproval)
		before["status"], after["status"] = Scheduled, AwaitingApproval
		return true, nil
	}
	return n > 0, nil
}

func content(x *changesdb.Change) Content {
	d := Content{
		Title: x.Title, Type: Type(x.Type), Risk: Risk(x.Risk),
		Implementation: x.ImplementationMd, Rollback: x.RollbackMd,
	}
	if w := window(x.PlannedStartAt, x.PlannedEndAt); w != nil {
		d.Planned = w
	}
	return d
}

// Update edits a change's content: edit is given what it says now, inside
// the transaction, so changing one field can't undo another's edit. The
// type can only be changed in a draft. Changing the type, risk, window or
// plans raises PlanVersion, and sends a scheduled change back for
// approval.
func (s *Service) Update(ctx context.Context, c Caller, number int64, edit func(*Content) error, match IfMatch) (Change, error) {
	return s.mutate(ctx, c, number, match, func(tx *sql.Tx, q *changesdb.Queries, _ changesdb.GetChangeRow, x *changesdb.Change) (bool, error) {
		t, status := Type(x.Type), Status(x.Status)
		if !editable(t, status) {
			return false, ErrLocked
		}
		d := content(x)
		if err := edit(&d); err != nil {
			return false, err
		}
		if t == Standard {
			return updateStandard(ctx, q, c, x, d)
		}
		if err := d.check(); err != nil {
			return false, err
		}
		if d.Type != t && status != Draft {
			return false, validate.FieldErrors{"type": "the type can only be changed in a draft"}
		}
		before, after := map[string]any{}, map[string]any{}
		diff := func(field string, old, now any, changed bool) {
			if changed {
				before[field], after[field] = old, now
			}
		}
		diff("title", x.Title, d.Title, x.Title != d.Title)
		// A title alone isn't part of the plan; everything after this is.
		beforePlan := len(after)
		diff("type", t, d.Type, t != d.Type)
		start, end := bounds(d.Planned)
		diff("risk", x.Risk, d.Risk, x.Risk != string(d.Risk))
		diff("implementation_md", x.ImplementationMd, d.Implementation, x.ImplementationMd != d.Implementation)
		diff("rollback_md", x.RollbackMd, d.Rollback, x.RollbackMd != d.Rollback)
		diff("planned_start", x.PlannedStartAt, start, !sameTime(x.PlannedStartAt, start))
		diff("planned_end", x.PlannedEndAt, end, !sameTime(x.PlannedEndAt, end))
		if len(after) == 0 {
			return false, nil
		}
		x.Title, x.Type, x.Risk = d.Title, string(d.Type), string(d.Risk)
		x.ImplementationMd, x.RollbackMd = d.Implementation, d.Rollback
		x.PlannedStartAt, x.PlannedEndAt = start, end
		again := false
		if len(after) > beforePlan {
			var err error
			if again, err = planChanged(ctx, q, x, before, after); err != nil {
				return false, err
			}
		}
		if Status(x.Status) == AwaitingApproval {
			if err := ready(x.ImplementationMd, x.RollbackMd, start != nil); err != nil {
				return false, err
			}
		}
		if again {
			if err := s.ask(ctx, tx, q, c, *x, nil); err != nil {
				return false, err
			}
		}
		return true, event(ctx, q, c, x.ID, "updated", before, after)
	})
}

// updateStandard edits a standard change. Its template was approved without
// a date, so it can be renamed and moved; the rest is what was approved.
func updateStandard(ctx context.Context, q *changesdb.Queries, c Caller, x *changesdb.Change, d Content) (bool, error) {
	errs := validate.FieldErrors{}
	const fixed = "comes from the template; raise a normal change to do something different"
	if d.Type != Standard {
		errs.Add("type", fixed)
	}
	if string(d.Risk) != x.Risk {
		errs.Add("risk", fixed)
	}
	if d.Implementation != x.ImplementationMd {
		errs.Add("implementation_md", fixed)
	}
	if d.Rollback != x.RollbackMd {
		errs.Add("rollback_md", fixed)
	}
	if err := errs.Err(); err != nil {
		return false, err
	}
	// Checks the title and window as any change's.
	d.Type = Normal
	if err := d.check(); err != nil {
		return false, err
	}
	start, end := bounds(d.Planned)
	if start == nil || x.PlannedStartAt == nil || end.Sub(*start) != x.PlannedEndAt.Sub(*x.PlannedStartAt) {
		return false, validate.FieldErrors{"planned_end": "a standard change keeps the length its template was approved with"}
	}
	before, after := map[string]any{}, map[string]any{}
	if x.Title != d.Title {
		before["title"], after["title"] = x.Title, d.Title
	}
	if !sameTime(x.PlannedStartAt, start) {
		before["planned_start"], after["planned_start"] = x.PlannedStartAt, start
		before["planned_end"], after["planned_end"] = x.PlannedEndAt, end
	}
	if len(after) == 0 {
		return false, nil
	}
	x.Title, x.PlannedStartAt, x.PlannedEndAt = d.Title, start, end
	return true, event(ctx, q, c, x.ID, "updated", before, after)
}

// Move is a change of status. Approvers are needed to submit a normal
// change or start an emergency one, and refused otherwise.
type Move struct {
	To        Status
	Note      string // kept in the trail
	Approvers []uuid.UUID
}

// Transition moves a change to another status.
func (s *Service) Transition(ctx context.Context, c Caller, actor audit.Actor, number int64, m Move, match IfMatch) (Change, error) {
	to, note := m.To, strings.TrimSpace(m.Note)
	if utf8.RuneCountInString(note) > MaxNoteLen {
		return Change{}, validate.FieldErrors{"note": "at most 2000 characters"}
	}
	return s.mutate(ctx, c, number, match, func(tx *sql.Tx, q *changesdb.Queries, _ changesdb.GetChangeRow, x *changesdb.Change) (bool, error) {
		t, from := Type(x.Type), Status(x.Status)
		if !slices.Contains(next(t, from), to) {
			return false, ErrTransition
		}
		if to == Reviewed {
			if !c.Perms.Has(rbac.ChangeManage) {
				return false, ErrForbidden
			}
			if t == Emergency {
				rows, err := q.ListApprovals(ctx, changesdb.ListApprovalsParams{ChangeID: x.ID, DepartmentID: c.DepartmentID})
				if err != nil {
					return false, fmt.Errorf("list approvals: %w", err)
				}
				if !approved(rows) {
					return false, ErrNeedsApproval
				}
			}
		}
		now := s.now().UTC().Round(time.Microsecond)
		switch {
		case to == AwaitingApproval:
			if err := ready(x.ImplementationMd, x.RollbackMd, x.PlannedStartAt != nil); err != nil {
				return false, err
			}
		case to == InProgress:
			x.StartedBy, x.StartedAt = uuid.NullUUID{UUID: c.UserID, Valid: true}, &now
		case to.finished():
			x.FinishedAt = &now
		case to == Reviewed:
			x.ReviewedAt = &now
		}
		// Submitting a normal change, or starting an emergency one, names who
		// approves it. Withdrawing one clears their decisions.
		submitting := to == AwaitingApproval || (t == Emergency && to == InProgress)
		switch {
		case submitting:
			list, err := s.checkApprovers(ctx, q, *x, m.Approvers)
			if err != nil {
				return false, err
			}
			if _, err := s.listApprovers(ctx, q, c, x, list, true); err != nil {
				return false, err
			}
		case len(m.Approvers) > 0:
			return false, validate.FieldErrors{"approvers": "approvers are named when submitting"}
		}
		if to == Draft {
			if _, err := q.ResetDecisions(ctx, changesdb.ResetDecisionsParams{ChangeID: x.ID, DepartmentID: c.DepartmentID}); err != nil {
				return false, fmt.Errorf("reset approvals: %w", err)
			}
		}
		x.Status = string(to)
		after := map[string]any{"status": to}
		if note != "" {
			after["note"] = note
		}
		if err := event(ctx, q, c, x.ID, "status", map[string]any{"status": from}, after); err != nil {
			return false, err
		}
		// Submitted, or an emergency change started (approvers hear at once)
		// or finished (now they can decide).
		if submitting || (t == Emergency && to.finished()) {
			if err := s.ask(ctx, tx, q, c, *x, nil); err != nil {
				return false, err
			}
		}
		// Carrying out a change nobody has approved goes in the audit log.
		if t == Emergency && to == InProgress {
			if err := audit.Record(ctx, tx, audit.Entry{
				Actor: actor, Action: "change.emergency_started", TargetType: "change", TargetID: x.ID,
				Details: map[string]any{"department_id": c.DepartmentID, "number": x.Number},
			}); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

// Event is one line of a change's audit trail.
type Event struct {
	ID   uuid.UUID
	Type string // created, updated, status, file_added, file_removed, approvers,
	// approved or rejected
	ActorID   uuid.UUID
	ActorName string
	Before    json.RawMessage
	After     json.RawMessage
	CreatedAt time.Time
}

const eventsKind = "change_events"

type eventCursor struct {
	ID uuid.UUID `json:"i"`
}

// Events returns a page of a change's trail, oldest first.
func (s *Service) Events(ctx context.Context, c Caller, number int64, p page.Request) ([]Event, string, error) {
	r, err := get(ctx, s.q, c, number)
	if err != nil {
		return nil, "", err
	}
	limit := p.Limit
	if limit <= 0 {
		limit = page.DefaultLimit
	}
	limit = min(limit, page.MaxLimit)
	after := ""
	if p.Cursor != "" {
		var at eventCursor
		if err := page.Decode(p.Cursor, eventsKind, &at); err != nil {
			return nil, "", err
		}
		after = at.ID.String()
	}
	rows, err := s.q.ListEvents(ctx, changesdb.ListEventsParams{
		ChangeID: r.Change.ID, DepartmentID: c.DepartmentID, AfterID: after, MaxRows: int64(limit + 1),
	})
	if err != nil {
		return nil, "", fmt.Errorf("list events: %w", err)
	}
	out := make([]Event, len(rows))
	for i, e := range rows {
		out[i] = Event{
			ID: e.ID, Type: e.Type, ActorID: e.ActorID, ActorName: e.ActorName,
			Before: json.RawMessage(e.Before), After: json.RawMessage(e.After), CreatedAt: e.CreatedAt,
		}
	}
	out, next := page.Trim(out, limit, eventsKind, func(e Event) any { return eventCursor{ID: e.ID} })
	return out, next, nil
}

func event(ctx context.Context, q *changesdb.Queries, c Caller, change uuid.UUID, kind string, before, after map[string]any) error {
	id, b, a, err := eventRow(before, after)
	if err != nil {
		return err
	}
	if err := q.InsertEvent(ctx, changesdb.InsertEventParams{
		ID: id, ChangeID: change, DepartmentID: c.DepartmentID, ActorID: c.UserID, Type: kind, Before: b, After: a,
	}); err != nil {
		return fmt.Errorf("record event: %w", err)
	}
	return nil
}

// eventRow makes the parts of a trail row.
func eventRow(before, after map[string]any) (id uuid.UUID, b, a []byte, err error) {
	if id, err = uuid.NewV7(); err != nil {
		return id, nil, nil, fmt.Errorf("new id: %w", err)
	}
	encode := func(m map[string]any) ([]byte, error) {
		if m == nil {
			return []byte("{}"), nil
		}
		return json.Marshal(m)
	}
	if b, err = encode(before); err != nil {
		return id, nil, nil, fmt.Errorf("encode event: %w", err)
	}
	if a, err = encode(after); err != nil {
		return id, nil, nil, fmt.Errorf("encode event: %w", err)
	}
	return id, b, a, nil
}
