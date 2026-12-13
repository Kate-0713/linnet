// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/changes/changesdb"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/validate"
)

// Standard change templates (ADR 39). Approving a template approves every
// change raised from it, so it follows the approval rules of a change, with
// whoever submits it in the raiser's place.

const (
	MaxTemplateNameLen = 100
	// MaxDuration is the longest a standard change can be planned to take.
	MaxDuration = 30 * 24 * time.Hour
)

// ErrInUse means a template still has schedules.
var ErrInUse = errors.New("changes: the template is used by a schedule")

// ErrNotApproved means a template can't be used until it's approved.
var ErrNotApproved = errors.New("changes: the template isn't approved")

// TemplateStatus is where a template's approval has got to.
type TemplateStatus string

const (
	TemplateDraft    TemplateStatus = "draft"
	TemplateAwaiting TemplateStatus = "awaiting_approval"
	TemplateApproved TemplateStatus = "approved"
)

// TemplateContent is what a template says. Everything but the name and
// title is the plan: changing it needs approval again.
type TemplateContent struct {
	Name           string
	Title          string // what changes raised from it are called
	Risk           Risk
	Implementation string
	Rollback       string
	Duration       time.Duration // whole minutes
}

func (d *TemplateContent) check() error {
	d.Name, d.Title = strings.TrimSpace(d.Name), strings.TrimSpace(d.Title)
	errs := validate.FieldErrors{}
	if !validate.NonBlank(d.Name, MaxTemplateNameLen) {
		errs.Add("name", "enter a name of at most 100 characters")
	}
	if !validate.NonBlank(d.Title, MaxTitleLen) {
		errs.Add("title", "enter a title of at most 300 characters")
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
	if d.Duration < time.Minute || d.Duration > MaxDuration || d.Duration%time.Minute != 0 {
		errs.Add("duration_minutes", "choose between a minute and 30 days")
	}
	return errs.Err()
}

// Template is a standard change waiting to be raised.
type Template struct {
	ID uuid.UUID
	TemplateContent
	Status        TemplateStatus
	CreatedBy     uuid.UUID
	CreatedByName string
	// SubmittedBy asked for this version's approval, so can't give it.
	SubmittedBy     uuid.NullUUID
	SubmittedByName string
	Version         int64
	PlanVersion     int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// The rest is what this caller may do, and where approval stands.
	Editable        bool
	CanSubmit       bool
	CanWithdraw     bool
	CanRaise        bool
	Approvals       []Approval
	NeedsApprover   bool
	CanDecide       bool
	CanSetApprovers bool
}

func toTemplate(t changesdb.ChangeTemplate, createdBy, submittedBy string) Template {
	return Template{
		ID: t.ID,
		TemplateContent: TemplateContent{
			Name: t.Name, Title: t.Title, Risk: Risk(t.Risk), Implementation: t.ImplementationMd, Rollback: t.RollbackMd,
			Duration: time.Duration(t.DurationMinutes) * time.Minute,
		},
		Status: TemplateStatus(t.Status), CreatedBy: t.CreatedBy, CreatedByName: createdBy,
		SubmittedBy: t.SubmittedBy, SubmittedByName: submittedBy,
		Version: t.Version, PlanVersion: t.PlanVersion, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

// getTemplate loads a template the caller may see.
func getTemplate(ctx context.Context, q *changesdb.Queries, c Caller, id uuid.UUID) (changesdb.GetTemplateRow, error) {
	if !c.Perms.Has(rbac.ChangeRead) {
		return changesdb.GetTemplateRow{}, ErrNotFound
	}
	r, err := q.GetTemplate(ctx, changesdb.GetTemplateParams{ID: id, DepartmentID: c.DepartmentID})
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, fmt.Errorf("get template: %w", err)
	}
	return r, nil
}

// view fills in what the caller may do with a template. Its approvals are
// added by templateApprovals.
func (c Caller) view(t Template) Template {
	owns := c.owns(t.CreatedBy)
	t.Editable = owns
	t.CanSubmit = owns && t.Status == TemplateDraft
	// Taking pre-approval away is safe, so approvers can do it too.
	t.CanWithdraw = (owns || c.Perms.Has(rbac.ChangeApprove)) && t.Status != TemplateDraft
	t.CanRaise = t.Status == TemplateApproved && c.Perms.Has(rbac.ChangeCreate)
	t.CanSetApprovers = owns && t.Status == TemplateAwaiting
	return t
}

// Templates lists the department's templates by name, without their
// approvals. CanDecide marks the ones waiting for the caller.
func (s *Service) Templates(ctx context.Context, c Caller) ([]Template, error) {
	if !c.Perms.Has(rbac.ChangeRead) {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListTemplates(ctx, c.DepartmentID)
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}
	waiting := map[uuid.UUID]bool{}
	if c.Perms.Has(rbac.ChangeApprove) {
		ids, err := s.q.ListTemplatesAwaitingDecision(ctx, changesdb.ListTemplatesAwaitingDecisionParams{
			DepartmentID: c.DepartmentID, ApproverID: c.UserID,
		})
		if err != nil {
			return nil, fmt.Errorf("list waiting templates: %w", err)
		}
		for _, id := range ids {
			waiting[id] = true
		}
	}
	out := make([]Template, len(rows))
	for i, r := range rows {
		t := c.view(toTemplate(r.ChangeTemplate, r.CreatedByName, r.SubmittedByName))
		if waiting[t.ID] {
			// As on the template itself: a submitter listed for want of anyone
			// else stops counting once someone else can approve.
			if t.CanDecide, err = s.mayApprove(ctx, s.q, c.UserID, c.DepartmentID, t.SubmittedBy.UUID); err != nil {
				return nil, err
			}
		}
		out[i] = t
	}
	return out, nil
}

// GetTemplate returns a template and where its approval stands.
func (s *Service) GetTemplate(ctx context.Context, c Caller, id uuid.UUID) (Template, error) {
	r, err := getTemplate(ctx, s.q, c, id)
	if err != nil {
		return Template{}, err
	}
	out := c.view(toTemplate(r.ChangeTemplate, r.CreatedByName, r.SubmittedByName))
	rows, err := s.q.ListTemplateApprovals(ctx, changesdb.ListTemplateApprovalsParams{TemplateID: id, DepartmentID: c.DepartmentID})
	if err != nil {
		return Template{}, fmt.Errorf("list approvals: %w", err)
	}
	waiting := out.Status == TemplateAwaiting
	out.Approvals = make([]Approval, len(rows))
	for i, a := range rows {
		ap := Approval{
			UserID: a.ApproverID, Name: a.ApproverName, Decision: verdict(a.Decision),
			Comment: a.Comment, DecidedAt: a.DecidedAt, Eligible: true,
			Self: out.SubmittedBy.Valid && a.ApproverID == out.SubmittedBy.UUID,
		}
		if ap.Decision == Pending && waiting {
			if ap.Eligible, err = s.mayApprove(ctx, s.q, a.ApproverID, c.DepartmentID, out.SubmittedBy.UUID); err != nil {
				return Template{}, err
			}
			if !ap.Eligible {
				out.NeedsApprover = true
			}
		}
		if ap.Decision == Pending && ap.Eligible && a.ApproverID == c.UserID {
			out.CanDecide = waiting && c.Perms.Has(rbac.ChangeApprove)
		}
		out.Approvals[i] = ap
	}
	if waiting && len(rows) == 0 {
		out.NeedsApprover = true
	}
	return out, nil
}

// TemplateEvents returns a page of a template's trail, oldest first.
func (s *Service) TemplateEvents(ctx context.Context, c Caller, id uuid.UUID, p page.Request) ([]Event, string, error) {
	if _, err := getTemplate(ctx, s.q, c, id); err != nil {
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
	rows, err := s.q.ListTemplateEvents(ctx, changesdb.ListTemplateEventsParams{
		TemplateID: id, DepartmentID: c.DepartmentID, AfterID: after, MaxRows: int64(limit + 1),
	})
	if err != nil {
		return nil, "", fmt.Errorf("list events: %w", err)
	}
	out := make([]Event, len(rows))
	for i, e := range rows {
		out[i] = Event{
			ID: e.ID, Type: e.Type, ActorID: e.ActorID, ActorName: e.ActorName,
			Before: []byte(e.Before), After: []byte(e.After), CreatedAt: e.CreatedAt,
		}
	}
	out, next := page.Trim(out, limit, eventsKind, func(e Event) any { return eventCursor{ID: e.ID} })
	return out, next, nil
}

func templateEvent(ctx context.Context, q *changesdb.Queries, c Caller, template uuid.UUID, kind string, before, after map[string]any) error {
	id, b, a, err := eventRow(before, after)
	if err != nil {
		return err
	}
	if err := q.InsertTemplateEvent(ctx, changesdb.InsertTemplateEventParams{
		ID: id, TemplateID: template, DepartmentID: c.DepartmentID, ActorID: c.UserID, Type: kind, Before: b, After: a,
	}); err != nil {
		return fmt.Errorf("record template event: %w", err)
	}
	return nil
}

func templateClash(err error) error {
	if store.UniqueTarget(err) == "change_templates_dept_name_key" {
		return validate.FieldErrors{"name": "is already used in this department"}
	}
	return fmt.Errorf("save template: %w", err)
}

func templateAudit(ctx context.Context, tx *sql.Tx, c Caller, actor audit.Actor, id uuid.UUID, action string, details map[string]any) error {
	details["department_id"] = c.DepartmentID
	return audit.Record(ctx, tx, audit.Entry{
		Actor: actor, Action: "change.template_" + action, TargetType: "change_template", TargetID: id, Details: details,
	})
}

// CreateTemplate adds a template, as a draft. It needs change.create.
func (s *Service) CreateTemplate(ctx context.Context, c Caller, actor audit.Actor, d TemplateContent) (Template, error) {
	if !c.Perms.Has(rbac.ChangeCreate) {
		return Template{}, ErrForbidden
	}
	if err := d.check(); err != nil {
		return Template{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Template{}, fmt.Errorf("new id: %w", err)
	}
	err = s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.InsertTemplate(ctx, changesdb.InsertTemplateParams{
			ID: id, DepartmentID: c.DepartmentID, Name: d.Name, Title: d.Title, Risk: string(d.Risk),
			ImplementationMd: d.Implementation, RollbackMd: d.Rollback,
			DurationMinutes: int64(d.Duration / time.Minute), CreatedBy: c.UserID,
		}); err != nil {
			return templateClash(err)
		}
		if err := templateEvent(ctx, q, c, id, "created", nil, map[string]any{"name": d.Name}); err != nil {
			return err
		}
		return templateAudit(ctx, tx, c, actor, id, "created", map[string]any{"name": d.Name})
	})
	if err != nil {
		return Template{}, err
	}
	return s.GetTemplate(ctx, c, id)
}

// mutateTemplate runs fn on a template the caller may see and writes back
// what fn leaves in it. fn checks who may do it.
func (s *Service) mutateTemplate(ctx context.Context, c Caller, id uuid.UUID, match IfMatch,
	fn func(tx *sql.Tx, q *changesdb.Queries, t *changesdb.ChangeTemplate) (bool, error),
) (Template, error) {
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := getTemplate(ctx, q, c, id)
		if err != nil {
			return err
		}
		t := r.ChangeTemplate
		if match != nil && !slices.Contains(*match, t.Version) {
			return ErrStale
		}
		dirty, err := fn(tx, q, &t)
		if err != nil || !dirty {
			return err
		}
		if err := q.UpdateTemplate(ctx, changesdb.UpdateTemplateParams{
			ID: t.ID, DepartmentID: c.DepartmentID, Name: t.Name, Title: t.Title, Risk: t.Risk,
			ImplementationMd: t.ImplementationMd, RollbackMd: t.RollbackMd, DurationMinutes: t.DurationMinutes,
			Status: t.Status, SubmittedBy: t.SubmittedBy, PlanVersion: t.PlanVersion,
		}); err != nil {
			return templateClash(err)
		}
		return nil
	})
	if err != nil {
		return Template{}, err
	}
	return s.GetTemplate(ctx, c, id)
}

// UpdateTemplate edits a template. Changing the plan ends its approval: it
// goes back to draft, to be submitted again.
func (s *Service) UpdateTemplate(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, edit func(*TemplateContent) error, match IfMatch) (Template, error) {
	return s.mutateTemplate(ctx, c, id, match, func(tx *sql.Tx, q *changesdb.Queries, t *changesdb.ChangeTemplate) (bool, error) {
		if !c.owns(t.CreatedBy) {
			return false, ErrForbidden
		}
		d := toTemplate(*t, "", "").TemplateContent
		if err := edit(&d); err != nil {
			return false, err
		}
		if err := d.check(); err != nil {
			return false, err
		}
		before, after := map[string]any{}, map[string]any{}
		diff := func(field string, old, now any, changed bool) {
			if changed {
				before[field], after[field] = old, now
			}
		}
		minutes := int64(d.Duration / time.Minute)
		diff("name", t.Name, d.Name, t.Name != d.Name)
		diff("title", t.Title, d.Title, t.Title != d.Title)
		beforePlan := len(after)
		diff("risk", t.Risk, d.Risk, t.Risk != string(d.Risk))
		diff("implementation_md", t.ImplementationMd, d.Implementation, t.ImplementationMd != d.Implementation)
		diff("rollback_md", t.RollbackMd, d.Rollback, t.RollbackMd != d.Rollback)
		diff("duration_minutes", t.DurationMinutes, minutes, t.DurationMinutes != minutes)
		if len(after) == 0 {
			return false, nil
		}
		t.Name, t.Title, t.Risk = d.Name, d.Title, string(d.Risk)
		t.ImplementationMd, t.RollbackMd, t.DurationMinutes = d.Implementation, d.Rollback, minutes
		if len(after) > beforePlan {
			t.PlanVersion++
			n, err := q.ResetTemplateDecisions(ctx, changesdb.ResetTemplateDecisionsParams{TemplateID: t.ID, DepartmentID: c.DepartmentID})
			if err != nil {
				return false, fmt.Errorf("reset approvals: %w", err)
			}
			if n > 0 {
				after["approvals_reset"] = true
			}
			if was := TemplateStatus(t.Status); was != TemplateDraft {
				t.Status = string(TemplateDraft)
				before["status"], after["status"] = was, TemplateDraft
			}
		}
		if err := templateEvent(ctx, q, c, t.ID, "updated", before, after); err != nil {
			return false, err
		}
		return true, templateAudit(ctx, tx, c, actor, t.ID, "updated", map[string]any{"plan_version": t.PlanVersion})
	})
}

// DeleteTemplate removes a template. Changes raised from it stay as they
// are, without the link.
func (s *Service) DeleteTemplate(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := getTemplate(ctx, q, c, id)
		if err != nil {
			return err
		}
		if !c.owns(r.ChangeTemplate.CreatedBy) {
			return ErrForbidden
		}
		if _, err := q.DeleteTemplate(ctx, changesdb.DeleteTemplateParams{ID: id, DepartmentID: c.DepartmentID}); err != nil {
			if store.ConstraintOf(err) == store.ForeignKey {
				return ErrInUse // a schedule refers to it
			}
			return fmt.Errorf("delete template: %w", err)
		}
		return templateAudit(ctx, tx, c, actor, id, "deleted", map[string]any{"name": r.ChangeTemplate.Name})
	})
}

// checkTemplateApprovers validates a list, with submitter in the raiser's
// place.
func (s *Service) checkTemplateApprovers(ctx context.Context, q *changesdb.Queries, dept, template, submitter uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	said, err := q.ListTemplateRejecters(ctx, changesdb.ListTemplateRejectersParams{TemplateID: template, DepartmentID: dept})
	if err != nil {
		return nil, fmt.Errorf("list rejecters: %w", err)
	}
	rejecters := make([]changesdb.ListRejectersRow, len(said))
	for i, r := range said {
		rejecters[i] = changesdb.ListRejectersRow(r)
	}
	return s.checkList(ctx, q, listRules{
		dept: dept, raisedBy: submitter, rejecters: rejecters, thing: "template",
		ownRefusal: "whoever submits a template can only approve it when nobody else in the department can",
	}, ids)
}

// listTemplateApprovers makes ids the template's approvers. With fresh,
// everyone starts waiting; otherwise those staying keep their decision.
func listTemplateApprovers(ctx context.Context, q *changesdb.Queries, c Caller, template uuid.UUID, ids []uuid.UUID, fresh bool) error {
	have, err := q.ListTemplateApprovals(ctx, changesdb.ListTemplateApprovalsParams{TemplateID: template, DepartmentID: c.DepartmentID})
	if err != nil {
		return fmt.Errorf("list approvals: %w", err)
	}
	listed := map[uuid.UUID]bool{}
	before := []uuid.UUID{}
	for _, a := range have {
		before = append(before, a.ApproverID)
		if !fresh && slices.Contains(ids, a.ApproverID) {
			listed[a.ApproverID] = true
			continue
		}
		if err := q.DeleteTemplateApproval(ctx, changesdb.DeleteTemplateApprovalParams{TemplateID: template, DepartmentID: c.DepartmentID, ApproverID: a.ApproverID}); err != nil {
			return fmt.Errorf("remove approver: %w", err)
		}
	}
	for _, id := range ids {
		if listed[id] {
			continue
		}
		if err := q.InsertTemplateApproval(ctx, changesdb.InsertTemplateApprovalParams{TemplateID: template, DepartmentID: c.DepartmentID, ApproverID: id}); err != nil {
			return fmt.Errorf("add approver: %w", err)
		}
	}
	return templateEvent(ctx, q, c, template, "approvers", map[string]any{"approver_ids": before}, map[string]any{"approver_ids": ids})
}

// SubmitTemplate asks for a draft template to be approved.
func (s *Service) SubmitTemplate(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, approvers []uuid.UUID, match IfMatch) (Template, error) {
	return s.mutateTemplate(ctx, c, id, match, func(tx *sql.Tx, q *changesdb.Queries, t *changesdb.ChangeTemplate) (bool, error) {
		if !c.owns(t.CreatedBy) {
			return false, ErrForbidden
		}
		if TemplateStatus(t.Status) != TemplateDraft {
			return false, ErrTransition
		}
		if err := ready(t.ImplementationMd, t.RollbackMd, true); err != nil {
			return false, err
		}
		list, err := s.checkTemplateApprovers(ctx, q, c.DepartmentID, t.ID, c.UserID, approvers)
		if err != nil {
			return false, err
		}
		if err := listTemplateApprovers(ctx, q, c, t.ID, list, true); err != nil {
			return false, err
		}
		t.Status, t.SubmittedBy = string(TemplateAwaiting), uuid.NullUUID{UUID: c.UserID, Valid: true}
		if err := templateEvent(ctx, q, c, t.ID, "submitted", nil, map[string]any{"plan_version": t.PlanVersion}); err != nil {
			return false, err
		}
		if err := s.announceTemplate(ctx, tx, q, c, *t, EventTemplateAwaitingApproval, list); err != nil {
			return false, err
		}
		return true, templateAudit(ctx, tx, c, actor, t.ID, "submitted", map[string]any{"plan_version": t.PlanVersion, "approver_ids": list})
	})
}

// SetTemplateApprovers changes who is listed while a template waits.
func (s *Service) SetTemplateApprovers(ctx context.Context, c Caller, id uuid.UUID, approvers []uuid.UUID, match IfMatch) (Template, error) {
	return s.mutateTemplate(ctx, c, id, match, func(tx *sql.Tx, q *changesdb.Queries, t *changesdb.ChangeTemplate) (bool, error) {
		if !c.owns(t.CreatedBy) {
			return false, ErrForbidden
		}
		if TemplateStatus(t.Status) != TemplateAwaiting {
			return false, ErrTransition
		}
		list, err := s.checkTemplateApprovers(ctx, q, c.DepartmentID, t.ID, t.SubmittedBy.UUID, approvers)
		if err != nil {
			return false, err
		}
		have, err := q.ListTemplateApprovals(ctx, changesdb.ListTemplateApprovalsParams{TemplateID: t.ID, DepartmentID: c.DepartmentID})
		if err != nil {
			return false, fmt.Errorf("list approvals: %w", err)
		}
		done := map[uuid.UUID]bool{}
		for _, a := range have {
			done[a.ApproverID] = verdict(a.Decision) == Approved
		}
		// Changing the list never approves a template by itself.
		if !slices.ContainsFunc(list, func(id uuid.UUID) bool { return !done[id] }) {
			return false, validate.FieldErrors{"approvers": "include someone who hasn't approved it yet"}
		}
		if err := listTemplateApprovers(ctx, q, c, t.ID, list, false); err != nil {
			return false, err
		}
		var added []uuid.UUID
		for _, id := range list {
			if !slices.ContainsFunc(have, func(a changesdb.ListTemplateApprovalsRow) bool { return a.ApproverID == id }) {
				added = append(added, id)
			}
		}
		if len(added) == 0 {
			return true, nil
		}
		return true, s.announceTemplate(ctx, tx, q, c, *t, EventTemplateAwaitingApproval, added)
	})
}

// DecideTemplate records a listed approver's answer. The last approval
// makes it usable; one rejection sends it back to draft.
func (s *Service) DecideTemplate(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, d Decision) (Template, error) {
	if err := d.check(); err != nil {
		return Template{}, err
	}
	return s.mutateTemplate(ctx, c, id, nil, func(tx *sql.Tx, q *changesdb.Queries, t *changesdb.ChangeTemplate) (bool, error) {
		if !c.Perms.Has(rbac.ChangeApprove) {
			return false, ErrForbidden
		}
		self := t.SubmittedBy.Valid && t.SubmittedBy.UUID == c.UserID
		if self {
			other, err := s.otherApprover(ctx, q, c.DepartmentID, c.UserID)
			if err != nil {
				return false, err
			}
			if other {
				return false, ErrForbidden
			}
		}
		rows, err := q.ListTemplateApprovals(ctx, changesdb.ListTemplateApprovalsParams{TemplateID: t.ID, DepartmentID: c.DepartmentID})
		if err != nil {
			return false, fmt.Errorf("list approvals: %w", err)
		}
		mine := slices.IndexFunc(rows, func(a changesdb.ListTemplateApprovalsRow) bool { return a.ApproverID == c.UserID })
		switch {
		case mine < 0:
			return false, ErrForbidden
		case TemplateStatus(t.Status) != TemplateAwaiting:
			return false, ErrTransition
		case d.PlanVersion != t.PlanVersion:
			return false, ErrStale
		case rows[mine].Decision != nil:
			return false, ErrDecided
		}
		decided, planVersion := string(d.verdict()), t.PlanVersion
		now := s.now().UTC().Round(time.Microsecond)
		n, err := q.SetTemplateDecision(ctx, changesdb.SetTemplateDecisionParams{
			TemplateID: t.ID, DepartmentID: c.DepartmentID, ApproverID: c.UserID,
			Decision: &decided, Comment: d.Comment, PlanVersion: &planVersion, DecidedAt: &now,
		})
		if err != nil {
			return false, fmt.Errorf("record decision: %w", err)
		}
		if n != 1 {
			return false, ErrDecided
		}
		rows[mine].Decision = &decided
		switch {
		case !d.Approve:
			t.Status = string(TemplateDraft)
		case !slices.ContainsFunc(rows, func(a changesdb.ListTemplateApprovalsRow) bool { return verdict(a.Decision) != Approved }):
			t.Status = string(TemplateApproved)
		}
		before, after := map[string]any{}, map[string]any{"plan_version": t.PlanVersion}
		if t.Status != string(TemplateAwaiting) {
			before["status"], after["status"] = TemplateAwaiting, t.Status
		}
		if d.Comment != "" {
			after["comment"] = d.Comment
		}
		if self {
			after["self_approval"] = true
		}
		if err := templateEvent(ctx, q, c, t.ID, decided, before, after); err != nil {
			return false, err
		}
		var announce string
		switch TemplateStatus(t.Status) {
		case TemplateApproved:
			announce = EventTemplateApproved
		case TemplateDraft:
			announce = EventTemplateRejected
		}
		if announce != "" {
			if err := s.announceTemplate(ctx, tx, q, c, *t, announce, nil); err != nil {
				return false, err
			}
		}
		// Written even when the status stands, so the version moves on.
		return true, templateAudit(ctx, tx, c, actor, t.ID, decided, map[string]any{"plan_version": t.PlanVersion, "self_approval": self})
	})
}

// WithdrawTemplate takes a template's approval, or its request for one,
// away. Changes already raised from it stand.
func (s *Service) WithdrawTemplate(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, match IfMatch) (Template, error) {
	return s.mutateTemplate(ctx, c, id, match, func(tx *sql.Tx, q *changesdb.Queries, t *changesdb.ChangeTemplate) (bool, error) {
		if !c.owns(t.CreatedBy) && !c.Perms.Has(rbac.ChangeApprove) {
			return false, ErrForbidden
		}
		was := TemplateStatus(t.Status)
		if was == TemplateDraft {
			return false, ErrTransition
		}
		if _, err := q.ResetTemplateDecisions(ctx, changesdb.ResetTemplateDecisionsParams{TemplateID: t.ID, DepartmentID: c.DepartmentID}); err != nil {
			return false, fmt.Errorf("reset approvals: %w", err)
		}
		t.Status = string(TemplateDraft)
		if err := templateEvent(ctx, q, c, t.ID, "withdrawn", map[string]any{"status": was}, map[string]any{"status": TemplateDraft}); err != nil {
			return false, err
		}
		return true, templateAudit(ctx, tx, c, actor, t.ID, "withdrawn", map[string]any{"plan_version": t.PlanVersion})
	})
}

// TemplateCandidates lists who can be named as an approver of a template:
// for a draft, as if the caller were about to submit it.
func (s *Service) TemplateCandidates(ctx context.Context, c Caller, id uuid.UUID) ([]Person, error) {
	r, err := getTemplate(ctx, s.q, c, id)
	if err != nil {
		return nil, err
	}
	t := r.ChangeTemplate
	if !c.owns(t.CreatedBy) {
		return nil, ErrForbidden
	}
	submitter := c.UserID
	if TemplateStatus(t.Status) != TemplateDraft && t.SubmittedBy.Valid {
		submitter = t.SubmittedBy.UUID
	}
	said, err := s.q.ListTemplateRejecters(ctx, changesdb.ListTemplateRejectersParams{TemplateID: id, DepartmentID: c.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list rejecters: %w", err)
	}
	rejected := make([]uuid.UUID, len(said))
	for i, x := range said {
		rejected[i] = x.ActorID
	}
	return s.people(ctx, c.DepartmentID, submitter, rejected)
}

// Raise makes a standard change from an approved template, planned to start
// at start. It is Scheduled straight away. It needs change.create.
func (s *Service) Raise(ctx context.Context, c Caller, template uuid.UUID, start time.Time) (Change, error) {
	if !c.Perms.Has(rbac.ChangeCreate) {
		return Change{}, ErrForbidden
	}
	if start.IsZero() {
		return Change{}, validate.FieldErrors{"planned_start": "choose when it's planned"}
	}
	var number int64
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		_, number, err = s.raise(ctx, s.q.WithTx(tx), c, template, start, uuid.Nil)
		return err
	})
	if err != nil {
		return Change{}, err
	}
	return s.Get(ctx, c, number)
}

// ScheduledInput is a recurring standard change that has come due.
type ScheduledInput struct {
	DepartmentID, TemplateID, ScheduleID uuid.UUID
	// RaisedBy last saved the schedule, and was allowed to raise changes
	// then.
	RaisedBy uuid.UUID
	Start    time.Time
}

// RaiseScheduled raises a standard change for the scheduler, in its
// transaction. It gives ErrNotApproved while the template isn't approved.
// Permissions were checked when the schedule was saved.
func (s *Service) RaiseScheduled(ctx context.Context, tx *sql.Tx, in ScheduledInput) (uuid.UUID, error) {
	c := Caller{UserID: in.RaisedBy, DepartmentID: in.DepartmentID, Perms: rbac.NewSet(rbac.ChangeRead)}
	id, _, err := s.raise(ctx, s.q.WithTx(tx), c, in.TemplateID, in.Start, in.ScheduleID)
	return id, err
}

// raise writes the change. The template's approval is checked in the same
// transaction, so what is copied is what was approved.
func (s *Service) raise(ctx context.Context, q *changesdb.Queries, c Caller, template uuid.UUID, start time.Time, schedule uuid.UUID) (uuid.UUID, int64, error) {
	r, err := getTemplate(ctx, q, c, template)
	if err != nil {
		return uuid.Nil, 0, err
	}
	t := r.ChangeTemplate
	if TemplateStatus(t.Status) != TemplateApproved {
		return uuid.Nil, 0, ErrNotApproved
	}
	approvals, err := q.ListTemplateApprovals(ctx, changesdb.ListTemplateApprovalsParams{TemplateID: t.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("list approvals: %w", err)
	}
	by := []uuid.UUID{}
	for _, a := range approvals {
		by = append(by, a.ApproverID)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("new id: %w", err)
	}
	n, err := q.NextChangeNumber(ctx, c.DepartmentID)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("next number: %w", err)
	}
	start = start.UTC().Round(time.Microsecond)
	end := start.Add(time.Duration(t.DurationMinutes) * time.Minute)
	if err := q.InsertStandardChange(ctx, changesdb.InsertStandardChangeParams{
		ID: id, DepartmentID: c.DepartmentID, Number: n, Title: t.Title, Risk: t.Risk,
		ImplementationMd: t.ImplementationMd, RollbackMd: t.RollbackMd,
		PlannedStartAt: &start, PlannedEndAt: &end, RaisedBy: c.UserID,
		TemplateID: uuid.NullUUID{UUID: t.ID, Valid: true},
	}); err != nil {
		return uuid.Nil, 0, fmt.Errorf("insert change: %w", err)
	}
	// The trail keeps what pre-approved it, even if the template goes.
	details := map[string]any{
		"title": t.Title, "type": Standard, "risk": t.Risk,
		"template_id": t.ID, "template": t.Name, "template_version": t.PlanVersion, "approver_ids": by,
	}
	if schedule != uuid.Nil {
		details["schedule_id"] = schedule
	}
	return id, n, event(ctx, q, c, id, "created", nil, details)
}
