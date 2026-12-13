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
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// MaxApprovers bounds the approvers listed on one change.
const MaxApprovers = 10

// ErrDecided means this approver has already decided on this plan.
var ErrDecided = errors.New("changes: you have already decided")

// PermissionResolver resolves what another user may do, to check that a
// listed approver can approve. *rbac.Store implements it.
type PermissionResolver interface {
	PermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (rbac.Set, error)
	// MemberPermissionsFor leaves global roles out.
	MemberPermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (rbac.Set, error)
}

// Verdict is what an approver decided.
type Verdict string

const (
	Pending  Verdict = ""
	Approved Verdict = "approved"
	Rejected Verdict = "rejected"
)

// Approval is one listed approver and their decision.
type Approval struct {
	UserID    uuid.UUID
	Name      string
	Decision  Verdict
	Comment   string
	DecidedAt *time.Time
	// Eligible is false for a waiting approver who can no longer approve:
	// deactivated, without change.approve, or the raiser now that someone
	// else can approve.
	Eligible bool
	// Self is true when the approver raised the change.
	Self bool
}

// Person is someone who could be listed as an approver.
type Person struct {
	ID   uuid.UUID
	Name string
	// Required is true for someone who has rejected it: they stay listed.
	Required bool
}

// Decision is an approver's answer. PlanVersion is the plan they read, so
// an approval never covers text they haven't seen.
type Decision struct {
	Approve     bool
	Comment     string
	PlanVersion int64
}

// check trims the comment; a rejection needs one.
func (d *Decision) check() error {
	d.Comment = strings.TrimSpace(d.Comment)
	switch {
	case utf8.RuneCountInString(d.Comment) > MaxNoteLen:
		return validate.FieldErrors{"comment": "at most 2000 characters"}
	case !d.Approve && d.Comment == "":
		return validate.FieldErrors{"comment": "say why you're rejecting it"}
	}
	return nil
}

func (d Decision) verdict() Verdict {
	if d.Approve {
		return Approved
	}
	return Rejected
}

func verdict(decision *string) Verdict {
	if decision == nil {
		return Pending
	}
	return Verdict(*decision)
}

// approved reports whether every listed approver has approved. Decisions
// are cleared when the plan changes, so these are about the current one.
func approved(rows []changesdb.ListApprovalsRow) bool {
	return len(rows) > 0 && !slices.ContainsFunc(rows, func(a changesdb.ListApprovalsRow) bool {
		return verdict(a.Decision) != Approved
	})
}

// takingApprovers reports whether the approver list can be set.
func takingApprovers(t Type, s Status) bool {
	if t == Emergency {
		return s == InProgress || s.finished()
	}
	return s == AwaitingApproval
}

// deciding reports whether approvers can decide now. An emergency change is
// approved once it's over, so that they see what was actually done.
func deciding(t Type, s Status) bool {
	if t == Emergency {
		return s.finished()
	}
	return s == AwaitingApproval
}

// canApprove reports whether a user holds change.approve here now.
func (s *Service) canApprove(ctx context.Context, user, dept uuid.UUID) (bool, error) {
	p, err := s.perms.PermissionsFor(ctx, user, dept)
	if errors.Is(err, rbac.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("resolve approver: %w", err)
	}
	return p.Has(rbac.ChangeApprove), nil
}

// otherApprover reports whether anyone but raisedBy can approve here through
// their role in the department. A system administrator who isn't one of its
// approvers doesn't count, or a spare admin account would stop a lone
// approver approving their own change.
func (s *Service) otherApprover(ctx context.Context, q *changesdb.Queries, dept, raisedBy uuid.UUID) (bool, error) {
	rows, err := q.ListApproverCandidates(ctx, dept)
	if err != nil {
		return false, fmt.Errorf("list candidates: %w", err)
	}
	for _, u := range rows {
		if u.ID == raisedBy {
			continue
		}
		perms, err := s.perms.MemberPermissionsFor(ctx, u.ID, dept)
		if errors.Is(err, rbac.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("resolve approver: %w", err)
		}
		if perms.Has(rbac.ChangeApprove) {
			return true, nil
		}
	}
	return false, nil
}

// mayApprove reports whether a user can approve a change raised by
// raisedBy. Raisers approve their own only when no other department
// approver exists.
func (s *Service) mayApprove(ctx context.Context, q *changesdb.Queries, user, dept, raisedBy uuid.UUID) (bool, error) {
	ok, err := s.canApprove(ctx, user, dept)
	if err != nil || !ok || user != raisedBy {
		return ok, err
	}
	other, err := s.otherApprover(ctx, q, dept, raisedBy)
	return !other && err == nil, err
}

// listRules is what a list of approvers is checked against.
type listRules struct {
	dept, raisedBy uuid.UUID
	rejecters      []changesdb.ListRejectersRow
	thing          string // what's being approved, for messages
	ownRefusal     string // why the raiser can't be listed
}

// checkApprovers validates a list for a change.
func (s *Service) checkApprovers(ctx context.Context, q *changesdb.Queries, x changesdb.Change, ids []uuid.UUID) ([]uuid.UUID, error) {
	said, err := q.ListRejecters(ctx, changesdb.ListRejectersParams{ChangeID: x.ID, DepartmentID: x.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list rejecters: %w", err)
	}
	return s.checkList(ctx, q, listRules{
		dept: x.DepartmentID, raisedBy: x.RaisedBy, rejecters: said, thing: "change",
		ownRefusal: "whoever raised a change can only approve it when nobody else in the department can",
	}, ids)
}

func (s *Service) checkList(ctx context.Context, q *changesdb.Queries, r listRules, ids []uuid.UUID) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	bad := func(msg string) error { return validate.FieldErrors{"approvers": msg} }
	switch {
	case len(out) == 0:
		return nil, bad("choose at least one approver")
	case len(out) > MaxApprovers:
		return nil, bad("at most 10 approvers")
	}
	for _, id := range out {
		ok, err := s.mayApprove(ctx, q, id, r.dept, r.raisedBy)
		if err != nil {
			return nil, err
		}
		switch {
		case ok:
		case id == r.raisedBy:
			return nil, bad(r.ownRefusal)
		default:
			return nil, bad("everyone listed must be able to approve changes in this department")
		}
	}
	// Or asking someone else would get round a rejection. One who can no
	// longer approve can't be held to it.
	for _, x := range r.rejecters {
		if slices.Contains(out, x.ActorID) {
			continue
		}
		ok, err := s.mayApprove(ctx, q, x.ActorID, r.dept, r.raisedBy)
		if err != nil {
			return nil, err
		}
		if ok {
			return nil, bad("keep " + x.DisplayName + " on it: whoever has rejected a " + r.thing + " stays on it")
		}
	}
	return out, nil
}

// listApprovers makes ids the change's approvers. With fresh, everyone
// starts waiting; otherwise those staying keep their decision. It records
// who is listed, and returns those added.
func (s *Service) listApprovers(ctx context.Context, q *changesdb.Queries, c Caller, x *changesdb.Change, ids []uuid.UUID, fresh bool) (added []uuid.UUID, err error) {
	have, err := q.ListApprovals(ctx, changesdb.ListApprovalsParams{ChangeID: x.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	listed := map[uuid.UUID]bool{}
	before := []uuid.UUID{}
	for _, a := range have {
		before = append(before, a.ApproverID)
		if !fresh && slices.Contains(ids, a.ApproverID) {
			listed[a.ApproverID] = true
			continue
		}
		if err := q.DeleteApproval(ctx, changesdb.DeleteApprovalParams{ChangeID: x.ID, DepartmentID: c.DepartmentID, ApproverID: a.ApproverID}); err != nil {
			return nil, fmt.Errorf("remove approver: %w", err)
		}
	}
	for _, id := range ids {
		if listed[id] {
			continue
		}
		if err := q.InsertApproval(ctx, changesdb.InsertApprovalParams{ChangeID: x.ID, DepartmentID: c.DepartmentID, ApproverID: id}); err != nil {
			return nil, fmt.Errorf("add approver: %w", err)
		}
		added = append(added, id)
	}
	return added, event(ctx, q, c, x.ID, "approvers", map[string]any{"approver_ids": before}, map[string]any{"approver_ids": ids})
}

// SetApprovers changes who is listed, to replace someone who can't approve
// or to ask again. Those staying keep their decision.
func (s *Service) SetApprovers(ctx context.Context, c Caller, number int64, ids []uuid.UUID, match IfMatch) (Change, error) {
	return s.mutate(ctx, c, number, match, func(tx *sql.Tx, q *changesdb.Queries, _ changesdb.GetChangeRow, x *changesdb.Change) (bool, error) {
		if !takingApprovers(Type(x.Type), Status(x.Status)) {
			return false, ErrTransition
		}
		list, err := s.checkApprovers(ctx, q, *x, ids)
		if err != nil {
			return false, err
		}
		have, err := q.ListApprovals(ctx, changesdb.ListApprovalsParams{ChangeID: x.ID, DepartmentID: c.DepartmentID})
		if err != nil {
			return false, fmt.Errorf("list approvals: %w", err)
		}
		done := map[uuid.UUID]bool{}
		for _, a := range have {
			done[a.ApproverID] = verdict(a.Decision) == Approved
		}
		// Changing the list never approves a change by itself.
		if !slices.ContainsFunc(list, func(id uuid.UUID) bool { return !done[id] }) {
			return false, validate.FieldErrors{"approvers": "include someone who hasn't approved it yet"}
		}
		added, err := s.listApprovers(ctx, q, c, x, list, false)
		if err != nil || len(added) == 0 {
			return true, err
		}
		return true, s.ask(ctx, tx, q, c, *x, added)
	})
}

// Decide records a listed approver's answer. The last approval schedules a
// normal change; one rejection sends it back to Draft. A rejected emergency
// change stays where it is, and can't be reviewed.
func (s *Service) Decide(ctx context.Context, c Caller, actor audit.Actor, number int64, d Decision) (Change, error) {
	if err := d.check(); err != nil {
		return Change{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := get(ctx, q, c, number)
		if err != nil {
			return err
		}
		x := r.Change
		t, status := Type(x.Type), Status(x.Status)
		if !c.Perms.Has(rbac.ChangeApprove) {
			return ErrForbidden
		}
		self := x.RaisedBy == c.UserID
		if self {
			other, err := s.otherApprover(ctx, q, c.DepartmentID, x.RaisedBy)
			if err != nil {
				return err
			}
			if other {
				return ErrForbidden
			}
		}
		rows, err := q.ListApprovals(ctx, changesdb.ListApprovalsParams{ChangeID: x.ID, DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("list approvals: %w", err)
		}
		mine := slices.IndexFunc(rows, func(a changesdb.ListApprovalsRow) bool { return a.ApproverID == c.UserID })
		switch {
		case mine < 0:
			return ErrForbidden
		case !deciding(t, status):
			return ErrTransition
		case d.PlanVersion != x.PlanVersion:
			return ErrStale
		case rows[mine].Decision != nil:
			return ErrDecided
		}
		decided, planVersion := string(d.verdict()), x.PlanVersion
		now := s.now().UTC().Round(time.Microsecond)
		n, err := q.SetDecision(ctx, changesdb.SetDecisionParams{
			ChangeID: x.ID, DepartmentID: c.DepartmentID, ApproverID: c.UserID,
			Decision: &decided, Comment: d.Comment, PlanVersion: &planVersion, DecidedAt: &now,
		})
		if err != nil {
			return fmt.Errorf("record decision: %w", err)
		}
		if n != 1 {
			return ErrDecided
		}
		rows[mine].Decision = &decided
		before, after := map[string]any{}, map[string]any{"plan_version": x.PlanVersion}
		if d.Comment != "" {
			after["comment"] = d.Comment
		}
		if self {
			after["self_approval"] = true
		}
		if t != Emergency {
			switch {
			case !d.Approve:
				x.Status = string(Draft)
			case approved(rows):
				x.Status = string(Scheduled)
			}
			if x.Status != string(status) {
				before["status"], after["status"] = status, x.Status
			}
		}
		if err := event(ctx, q, c, x.ID, decided, before, after); err != nil {
			return err
		}
		switch {
		case !d.Approve:
			err = s.announce(ctx, tx, q, c, x, EventRejected, nil)
		case approved(rows):
			err = s.announce(ctx, tx, q, c, x, EventApproved, nil)
		}
		if err != nil {
			return err
		}
		// Written even when the status stands, so the version moves on.
		if err := update(ctx, q, c, x); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "change." + decided, TargetType: "change", TargetID: x.ID,
			Details: map[string]any{"department_id": c.DepartmentID, "number": x.Number, "plan_version": x.PlanVersion, "self_approval": self},
		})
	})
	if err != nil {
		return Change{}, err
	}
	return s.Get(ctx, c, number)
}

// Candidates lists who can be named as an approver of a change.
func (s *Service) Candidates(ctx context.Context, c Caller, number int64) ([]Person, error) {
	r, err := get(ctx, s.q, c, number)
	if err != nil {
		return nil, err
	}
	x := r.Change
	if !c.owns(x.RaisedBy) {
		return nil, ErrForbidden
	}
	said, err := s.q.ListRejecters(ctx, changesdb.ListRejectersParams{ChangeID: x.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list rejecters: %w", err)
	}
	rejected := make([]uuid.UUID, len(said))
	for i, r := range said {
		rejected[i] = r.ActorID
	}
	return s.people(ctx, c.DepartmentID, x.RaisedBy, rejected)
}

// people lists who can approve something raisedBy raised, marking those who
// have rejected it.
func (s *Service) people(ctx context.Context, dept, raisedBy uuid.UUID, rejected []uuid.UUID) ([]Person, error) {
	rows, err := s.q.ListApproverCandidates(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list candidates: %w", err)
	}
	out := []Person{}
	for _, u := range rows {
		ok, err := s.mayApprove(ctx, s.q, u.ID, dept, raisedBy)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, Person{ID: u.ID, Name: u.DisplayName, Required: slices.Contains(rejected, u.ID)})
		}
	}
	return out, nil
}

// approvals fills in a change's approvers and what follows from them.
func (s *Service) approvals(ctx context.Context, c Caller, out *Change) error {
	rows, err := s.q.ListApprovals(ctx, changesdb.ListApprovalsParams{ChangeID: out.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return fmt.Errorf("list approvals: %w", err)
	}
	waiting := takingApprovers(out.Type, out.Status)
	out.Approvals = make([]Approval, len(rows))
	for i, a := range rows {
		ap := Approval{
			UserID: a.ApproverID, Name: a.ApproverName, Decision: verdict(a.Decision),
			Comment: a.Comment, DecidedAt: a.DecidedAt, Eligible: true, Self: a.ApproverID == out.RaisedBy,
		}
		if ap.Decision == Pending && waiting {
			if ap.Eligible, err = s.mayApprove(ctx, s.q, a.ApproverID, c.DepartmentID, out.RaisedBy); err != nil {
				return err
			}
			if !ap.Eligible {
				out.NeedsApprover = true
			}
		}
		if ap.Decision == Pending && ap.Eligible && a.ApproverID == c.UserID {
			out.CanDecide = deciding(out.Type, out.Status) && c.Perms.Has(rbac.ChangeApprove)
		}
		out.Approvals[i] = ap
	}
	if waiting && len(rows) == 0 {
		out.NeedsApprover = true
	}
	out.CanSetApprovers = waiting && c.owns(out.RaisedBy)
	out.Approved = approved(rows)
	out.Next = c.allowed(out.Type, out.Status, out.RaisedBy, out.Approved)
	return nil
}
