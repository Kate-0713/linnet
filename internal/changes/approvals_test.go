// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// approver adds another person in IT who can approve changes.
func (w *world) approverNamed(name string) changes.Caller {
	w.t.Helper()
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?, ?, ?)`, id, name, name)
	set := rbac.NewSet(rbac.ChangeRead, rbac.ChangeApprove)
	w.perms[[2]uuid.UUID{id, w.tech.DepartmentID}] = set
	w.join(id, w.tech.DepartmentID)
	return changes.Caller{UserID: id, DepartmentID: w.tech.DepartmentID, Perms: set}
}

func ids(cs ...changes.Caller) []uuid.UUID {
	out := []uuid.UUID{}
	for _, c := range cs {
		out = append(out, c.UserID)
	}
	return out
}

func (w *world) submit(n int64, to ...changes.Caller) changes.Change {
	w.t.Helper()
	return w.must(w.svc.Transition(ctx, w.tech, w.actor, n, changes.Move{To: changes.AwaitingApproval, Approvers: ids(to...)}, nil))
}

func (w *world) decide(c changes.Caller, n int64, approve bool, comment string) (changes.Change, error) {
	x := w.must(w.svc.Get(ctx, w.auditor, n))
	return w.svc.Decide(ctx, c, w.actor, n, changes.Decision{Approve: approve, Comment: comment, PlanVersion: x.PlanVersion})
}

func decisions(x changes.Change) string {
	out := []string{}
	for _, a := range x.Approvals {
		d := string(a.Decision)
		if d == "" {
			d = "waiting"
		}
		out = append(out, a.Name+" "+d)
	}
	return strings.Join(out, ", ")
}

func fieldError(err error, field string) bool {
	var fields validate.FieldErrors
	return errors.As(err, &fields) && fields[field] != ""
}

func TestEveryApproverMustApprove(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.create("Patch", changes.Normal)
	got := w.submit(x.Number, w.approver, dan)
	if decisions(got) != "cleo waiting, dan waiting" || got.NeedsApprover || got.Approved {
		t.Fatalf("submitted: %s", decisions(got))
	}
	got = w.must(w.decide(w.approver, x.Number, true, ""))
	if got.Status != changes.AwaitingApproval || got.Approved || got.CanDecide {
		t.Fatalf("after one: %s, approved %v, can decide %v", got.Status, got.Approved, got.CanDecide)
	}
	before := got.Version
	got = w.must(w.decide(dan, x.Number, true, " fine "))
	if got.Status != changes.Scheduled || !got.Approved || got.Version <= before {
		t.Fatalf("after all: %s, approved %v", got.Status, got.Approved)
	}
	if got.Approvals[1].Comment != "fine" || got.Approvals[1].DecidedAt == nil {
		t.Errorf("approval = %+v", got.Approvals[1])
	}
	if n := w.audited("change.approved"); n != 2 {
		t.Errorf("%d approvals audited", n)
	}
}

func TestOneRejectionReturnsToDraft(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.create("Patch", changes.Normal)
	w.submit(x.Number, w.approver, dan)
	w.must(w.decide(w.approver, x.Number, true, ""))
	if _, err := w.decide(dan, x.Number, false, "  "); !fieldError(err, "comment") {
		t.Errorf("rejecting without saying why: %v", err)
	}
	if _, err := w.decide(dan, x.Number, false, strings.Repeat("x", changes.MaxNoteLen+1)); !fieldError(err, "comment") {
		t.Errorf("long comment: %v", err)
	}
	got := w.must(w.decide(dan, x.Number, false, "no rollback test"))
	if got.Status != changes.Draft || decisions(got) != "cleo approved, dan rejected" {
		t.Fatalf("rejected: %s, %s", got.Status, decisions(got))
	}
	if n := w.audited("change.rejected"); n != 1 {
		t.Errorf("%d rejections audited", n)
	}
	// Submitting again starts afresh.
	got = w.submit(x.Number, w.approver, dan)
	if decisions(got) != "cleo waiting, dan waiting" {
		t.Errorf("resubmitted: %s", decisions(got))
	}
}

func TestWhoMayBeAnApprover(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// An admin who raises a change can approve others, but not this one.
	own, err := w.svc.Create(ctx, w.admin, content("Mine", changes.Normal))
	if err != nil {
		t.Fatal(err)
	}
	x := w.create("Patch", changes.Normal)
	many := []uuid.UUID{}
	for i := range changes.MaxApprovers + 1 {
		many = append(many, w.approverNamed("a"+strings.Repeat("x", i)).UserID)
	}
	for _, tc := range []struct {
		name string
		by   changes.Caller
		n    int64
		ids  []uuid.UUID
	}{
		{"nobody", w.tech, x.Number, nil},
		{"the raiser", w.admin, own.Number, ids(w.admin)},
		{"the raiser among others", w.admin, own.Number, ids(w.approver, w.admin)},
		{"no permission", w.tech, x.Number, ids(w.other)},
		{"another department", w.tech, x.Number, ids(w.outsider)},
		{"unknown", w.tech, x.Number, []uuid.UUID{uuid.Must(uuid.NewV7())}},
		{"too many", w.tech, x.Number, many},
	} {
		_, err := w.svc.Transition(ctx, tc.by, w.actor, tc.n, changes.Move{To: changes.AwaitingApproval, Approvers: tc.ids}, nil)
		if !fieldError(err, "approvers") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	got := w.must(w.svc.Get(ctx, w.tech, x.Number))
	if got.Status != changes.Draft || len(got.Approvals) != 0 {
		t.Fatalf("after refusals: %s, %s", got.Status, decisions(got))
	}
	// Listed twice is listed once.
	got = w.submit(x.Number, w.approver, w.approver)
	if len(got.Approvals) != 1 {
		t.Errorf("approvals = %s", decisions(got))
	}
	// Names only belong on a move that asks for approval.
	_, err = w.svc.Transition(ctx, w.tech, w.actor, x.Number, changes.Move{To: changes.Draft, Approvers: ids(w.approver)}, nil)
	if !fieldError(err, "approvers") {
		t.Errorf("approvers on withdraw: %v", err)
	}
}

func TestCandidates(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// The query offers members and global role holders; permissions decide.
	names := func(by changes.Caller, n int64) string {
		t.Helper()
		ps, err := w.svc.Candidates(ctx, by, n)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, p := range ps {
			out = append(out, p.Name)
		}
		return strings.Join(out, " ")
	}
	x := w.create("Patch", changes.Normal)
	if got := names(w.tech, x.Number); got != "ada cleo" {
		t.Errorf("candidates = %q", got)
	}
	// Whoever is going to carry out an emergency change may approve it.
	y := w.create("Outage", changes.Emergency)
	if got := names(w.admin, y.Number); got != "ada cleo" {
		t.Errorf("emergency candidates = %q", got)
	}
	w.exec(`UPDATE users SET active = 0 WHERE id = ?`, w.approver.UserID)
	if got := names(w.tech, x.Number); got != "ada" {
		t.Errorf("after deactivating = %q", got)
	}
	if _, err := w.svc.Candidates(ctx, w.other, x.Number); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("someone else's: %v", err)
	}
}

func TestDecideRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.create("Patch", changes.Normal)
	submitted := w.submit(x.Number, w.approver, dan)
	stripped := w.approver
	stripped.Perms = rbac.NewSet(rbac.ChangeRead)
	noRead := w.requester
	for _, tc := range []struct {
		name string
		by   changes.Caller
		plan int64
		want error
	}{
		{"not listed", w.admin, submitted.PlanVersion, changes.ErrForbidden},
		{"lost the permission", stripped, submitted.PlanVersion, changes.ErrForbidden},
		{"cannot read changes", noRead, submitted.PlanVersion, changes.ErrNotFound},
		{"another department", w.outsider, submitted.PlanVersion, changes.ErrNotFound},
		{"an older plan", w.approver, submitted.PlanVersion - 1, changes.ErrStale},
		{"no plan named", w.approver, 0, changes.ErrStale},
	} {
		_, err := w.svc.Decide(ctx, tc.by, w.actor, x.Number, changes.Decision{Approve: true, PlanVersion: tc.plan})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	w.must(w.decide(w.approver, x.Number, true, ""))
	if _, err := w.decide(w.approver, x.Number, false, "changed my mind"); !errors.Is(err, changes.ErrDecided) {
		t.Errorf("twice: %v", err)
	}
	w.must(w.decide(dan, x.Number, true, ""))
	if _, err := w.decide(w.approver, x.Number, true, ""); !errors.Is(err, changes.ErrTransition) {
		t.Errorf("once scheduled: %v", err)
	}
}

// Even a row naming the raiser, however it got there, can't approve.
func TestRaiserCannotApproveOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x, err := w.svc.Create(ctx, w.admin, content("Mine", changes.Normal))
	if err != nil {
		t.Fatal(err)
	}
	w.must(w.svc.Transition(ctx, w.admin, w.actor, x.Number, changes.Move{To: changes.AwaitingApproval, Approvers: ids(w.approver)}, nil))
	w.exec(`UPDATE change_approvals SET approver_id = ? WHERE change_id = ?`, w.admin.UserID, x.ID)
	if got := w.must(w.svc.Get(ctx, w.admin, x.Number)); got.CanDecide {
		t.Error("offered to the raiser")
	}
	if _, err := w.decide(w.admin, x.Number, true, ""); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("raiser decided: %v", err)
	}
}

// Approval is of one version of the plan.
func TestEditingResetsApprovals(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.create("Patch", changes.Normal)
	w.submit(x.Number, w.approver, dan)
	w.must(w.decide(w.approver, x.Number, true, ""))
	d := content("Patch the file server", changes.Normal)
	got := w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	if decisions(got) != "cleo approved, dan waiting" {
		t.Fatalf("title only: %s", decisions(got))
	}
	d.Implementation = "patch it twice"
	got = w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	if decisions(got) != "cleo waiting, dan waiting" {
		t.Fatalf("plan changed: %s", decisions(got))
	}
	w.must(w.decide(w.approver, x.Number, true, ""))
	w.must(w.decide(dan, x.Number, true, ""))
	d.Rollback = "restore from backup"
	got = w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	if got.Status != changes.AwaitingApproval || got.Approved || decisions(got) != "cleo waiting, dan waiting" {
		t.Fatalf("scheduled then edited: %s, %s", got.Status, decisions(got))
	}
	w.must(w.decide(w.approver, x.Number, true, ""))
	got = w.must(w.move(w.tech, x.Number, changes.Draft))
	if decisions(got) != "cleo waiting, dan waiting" {
		t.Errorf("withdrawn: %s", decisions(got))
	}
}

func TestReplacingAnApprover(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan, eve := w.approverNamed("dan"), w.approverNamed("eve")
	x := w.create("Patch", changes.Normal)
	if _, err := w.svc.SetApprovers(ctx, w.tech, x.Number, ids(dan), nil); !errors.Is(err, changes.ErrTransition) {
		t.Errorf("on a draft: %v", err)
	}
	w.submit(x.Number, w.approver, dan)
	w.must(w.decide(w.approver, x.Number, true, ""))
	delete(w.perms, [2]uuid.UUID{dan.UserID, dan.DepartmentID})
	got := w.must(w.svc.Get(ctx, w.tech, x.Number))
	if !got.NeedsApprover || got.Approvals[1].Eligible || got.Status != changes.AwaitingApproval {
		t.Fatalf("dan can no longer approve: needs %v, %+v", got.NeedsApprover, got.Approvals)
	}
	for name, list := range map[string][]uuid.UUID{
		"only those who have approved": ids(w.approver),
		"still the ineligible one":     ids(w.approver, dan),
		"the raiser":                   ids(w.approver, w.tech),
	} {
		if _, err := w.svc.SetApprovers(ctx, w.tech, x.Number, list, nil); !fieldError(err, "approvers") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := w.svc.SetApprovers(ctx, w.other, x.Number, ids(eve), nil); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("someone else's: %v", err)
	}
	got = w.must(w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.approver, eve), nil))
	if got.NeedsApprover || decisions(got) != "cleo approved, eve waiting" {
		t.Fatalf("replaced: %s", decisions(got))
	}
	if got = w.must(w.decide(eve, x.Number, true, "")); got.Status != changes.Scheduled {
		t.Errorf("status = %s", got.Status)
	}
}

func TestEmergencyIsApprovedAfterwards(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Outage", changes.Emergency)
	if _, err := w.svc.Transition(ctx, w.tech, w.actor, x.Number, changes.Move{To: changes.InProgress}, nil); !fieldError(err, "approvers") {
		t.Fatalf("starting without approvers: %v", err)
	}
	w.must(w.move(w.tech, x.Number, changes.InProgress))
	if _, err := w.decide(w.approver, x.Number, true, ""); !errors.Is(err, changes.ErrTransition) {
		t.Fatalf("before it's over: %v", err)
	}
	got := w.must(w.move(w.tech, x.Number, changes.Completed))
	if slices.Contains(got.Next, changes.Reviewed) {
		t.Error("review offered before approval")
	}
	if _, err := w.move(w.admin, x.Number, changes.Reviewed); !errors.Is(err, changes.ErrNeedsApproval) {
		t.Fatalf("review before approval: %v", err)
	}

	got = w.must(w.decide(w.approver, x.Number, false, "why not restart it?"))
	if got.Status != changes.Completed || got.Approved {
		t.Fatalf("rejected: %s", got.Status)
	}
	if _, err := w.move(w.admin, x.Number, changes.Reviewed); !errors.Is(err, changes.ErrNeedsApproval) {
		t.Fatalf("review when rejected: %v", err)
	}
	// Whoever said no can't just be swapped for someone else.
	dan := w.approverNamed("dan")
	if _, err := w.svc.SetApprovers(ctx, w.tech, x.Number, ids(dan), nil); !fieldError(err, "approvers") {
		t.Fatalf("dropping the rejecter: %v", err)
	}
	got = w.must(w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.approver, dan), nil))
	if decisions(got) != "cleo rejected, dan waiting" {
		t.Fatalf("adding another: %s", decisions(got))
	}

	d := content("Outage", changes.Emergency)
	d.Implementation = "patched it; a restart had already failed"
	got = w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	if got.Status != changes.Completed || decisions(got) != "cleo waiting, dan waiting" {
		t.Fatalf("written up again: %s, %s", got.Status, decisions(got))
	}
	w.must(w.decide(dan, x.Number, true, ""))
	got = w.must(w.decide(w.approver, x.Number, true, ""))
	if got.Status != changes.Completed || !got.Approved {
		t.Fatalf("approved: %s", got.Status)
	}
	if got = w.must(w.move(w.admin, x.Number, changes.Reviewed)); got.Status != changes.Reviewed {
		t.Errorf("status = %s", got.Status)
	}
	if _, err := w.svc.SetApprovers(ctx, w.tech, x.Number, ids(dan), nil); !errors.Is(err, changes.ErrTransition) {
		t.Errorf("after review: %v", err)
	}
}

// One started before approvals existed has nobody listed, and can be given
// approvers.
func TestEmergencyWithNobodyListed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Outage", changes.Emergency)
	w.exec(`UPDATE changes SET status = 'completed', started_by = ?, started_at = '2027-01-09T09:00:00.000000Z' WHERE id = ?`,
		w.admin.UserID, x.ID)
	got := w.must(w.svc.Get(ctx, w.tech, x.Number))
	if !got.NeedsApprover || got.Approved {
		t.Fatalf("needs %v, approved %v", got.NeedsApprover, got.Approved)
	}
	// Ada carried it out; she didn't raise it, so she may approve it.
	got = w.must(w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.admin), nil))
	if got.NeedsApprover || decisions(got) != "ada waiting" {
		t.Fatalf("listed: %s", decisions(got))
	}
}

// Whoever rejects a change stays on it, so asking others can't get round them.
func TestRejecterStays(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.create("Patch", changes.Normal)
	w.submit(x.Number, w.approver, dan)
	w.must(w.decide(dan, x.Number, false, "not tested"))

	submit := func(to ...changes.Caller) error {
		_, err := w.svc.Transition(ctx, w.tech, w.actor, x.Number, changes.Move{To: changes.AwaitingApproval, Approvers: ids(to...)}, nil)
		return err
	}
	if err := submit(w.approver); !fieldError(err, "approvers") {
		t.Fatalf("resubmitted without them: %v", err)
	}
	// Editing clears the decisions, not who has to be asked.
	d := content("Patch", changes.Normal)
	d.Implementation = "patch it, tested"
	w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	if err := submit(w.approver); !fieldError(err, "approvers") {
		t.Fatalf("after an edit: %v", err)
	}
	ps, err := w.svc.Candidates(ctx, w.tech, x.Number)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Required != (p.ID == dan.UserID) {
			t.Errorf("%s required = %v", p.Name, p.Required)
		}
	}
	if err := submit(w.approver, dan); err != nil {
		t.Fatal(err)
	}
	// Nor can they be taken off while it waits, even after approving.
	w.must(w.decide(dan, x.Number, true, ""))
	if _, err := w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.approver), nil); !fieldError(err, "approvers") {
		t.Fatalf("dropped while waiting: %v", err)
	}
	// One who can no longer approve can't be held to it.
	delete(w.perms, [2]uuid.UUID{dan.UserID, dan.DepartmentID})
	got := w.must(w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.approver), nil))
	if decisions(got) != "cleo waiting" {
		t.Errorf("approvals = %s", decisions(got))
	}
}

// only strips change.approve from everyone in IT but keep.
func (w *world) only(keep changes.Caller) {
	for at, set := range w.perms {
		if at[1] == keep.DepartmentID && at[0] != keep.UserID && set.Has(rbac.ChangeApprove) {
			delete(w.perms, at)
		}
	}
}

func TestSoleApproverApprovesTheirOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x, err := w.svc.Create(ctx, w.admin, content("Mine", changes.Normal))
	if err != nil {
		t.Fatal(err)
	}
	// Ada raised it and cleo can approve it, so Ada can't.
	submit := changes.Move{To: changes.AwaitingApproval, Approvers: ids(w.admin)}
	if _, err := w.svc.Transition(ctx, w.admin, w.actor, x.Number, submit, nil); !fieldError(err, "approvers") {
		t.Fatalf("with another approver about: %v", err)
	}
	// A deactivated colleague doesn't count.
	w.exec(`UPDATE users SET active = 0 WHERE id = ?`, w.approver.UserID)
	ps, err := w.svc.Candidates(ctx, w.admin, x.Number)
	if err != nil || len(ps) != 1 || ps[0].ID != w.admin.UserID {
		t.Fatalf("candidates = %+v, %v", ps, err)
	}
	got := w.must(w.svc.Transition(ctx, w.admin, w.actor, x.Number, submit, nil))
	if !got.CanDecide || !got.Approvals[0].Self || got.NeedsApprover {
		t.Fatalf("submitted: can decide %v, %+v", got.CanDecide, got.Approvals)
	}
	got = w.must(w.decide(w.admin, x.Number, true, ""))
	if got.Status != changes.Scheduled {
		t.Fatalf("status = %s", got.Status)
	}
	var marked int
	if err := w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log
		WHERE action = 'change.approved' AND json_extract(details, '$.self_approval') = 1`).Scan(&marked); err != nil || marked != 1 {
		t.Errorf("self approval audited %d times, %v", marked, err)
	}
	// And the change's own trail says so.
	events, _, err := w.svc.Events(ctx, w.admin, x.Number, page.Request{})
	if err != nil || !slices.ContainsFunc(events, func(e changes.Event) bool {
		return e.Type == "approved" && strings.Contains(string(e.After), `"self_approval":true`)
	}) {
		t.Errorf("trail = %+v, %v", events, err)
	}
}

// A system administrator with no approving role in the department can be
// asked, but doesn't stop its only approver approving their own change.
func TestGlobalRoleDoesNotEndSoleApprover(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only(w.admin)
	root := w.approverNamed("root")
	delete(w.perms, [2]uuid.UUID{root.UserID, w.tech.DepartmentID})
	w.perms[[2]uuid.UUID{root.UserID, uuid.Nil}] = rbac.NewSet(rbac.ChangeRead, rbac.ChangeApprove)
	x, err := w.svc.Create(ctx, w.admin, content("Mine", changes.Normal))
	if err != nil {
		t.Fatal(err)
	}
	ps, err := w.svc.Candidates(ctx, w.admin, x.Number)
	if err != nil || !slices.ContainsFunc(ps, func(p changes.Person) bool { return p.ID == w.admin.UserID }) ||
		!slices.ContainsFunc(ps, func(p changes.Person) bool { return p.ID == root.UserID }) {
		t.Fatalf("candidates = %+v, %v", ps, err)
	}
	w.must(w.svc.Transition(ctx, w.admin, w.actor, x.Number, changes.Move{To: changes.AwaitingApproval, Approvers: ids(w.admin)}, nil))
	if got := w.must(w.decide(w.admin, x.Number, true, "")); got.Status != changes.Scheduled {
		t.Fatalf("status = %s", got.Status)
	}
}

// The list can show what still wants approval, and what waits on you.
func TestListByApproval(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	create := func(title string, typ changes.Type) changes.Change {
		t.Helper()
		x, err := w.svc.Create(ctx, w.tech, content(title, typ))
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	list := func(c changes.Caller, f changes.ApprovalFilter) []string {
		t.Helper()
		got, _, err := w.svc.List(ctx, c, changes.Filter{Approval: f})
		if err != nil {
			t.Fatal(err)
		}
		titles := []string{}
		for _, x := range got {
			titles = append(titles, x.Title)
		}
		slices.Reverse(titles)
		return titles
	}
	both := ids(w.approver, dan)
	submit := changes.Move{To: changes.AwaitingApproval, Approvers: both}
	create("draft", changes.Normal)
	waiting := create("waiting", changes.Normal)
	w.must(w.svc.Transition(ctx, w.tech, w.actor, waiting.Number, submit, nil))
	done := create("approved", changes.Normal)
	w.must(w.svc.Transition(ctx, w.tech, w.actor, done.Number, submit, nil))
	w.must(w.decide(w.approver, done.Number, true, ""))
	w.must(w.decide(dan, done.Number, true, ""))
	running := create("running", changes.Emergency)
	w.must(w.svc.Transition(ctx, w.tech, w.actor, running.Number, changes.Move{To: changes.InProgress, Approvers: both}, nil))
	finished := create("finished", changes.Emergency)
	w.must(w.svc.Transition(ctx, w.tech, w.actor, finished.Number, changes.Move{To: changes.InProgress, Approvers: both}, nil))
	w.must(w.svc.Transition(ctx, w.tech, w.actor, finished.Number, changes.Move{To: changes.Completed}, nil))
	w.must(w.decide(w.approver, finished.Number, true, ""))

	want := func(c changes.Caller, f changes.ApprovalFilter, titles ...string) {
		t.Helper()
		if got := list(c, f); !slices.Equal(got, titles) {
			t.Errorf("%s: got %v, want %v", f, got, titles)
		}
	}
	want(w.tech, changes.ApprovalNeeded, "waiting", "running", "finished")
	// Cleo has decided the emergency one; dan hasn't. Neither can decide the
	// one still running, and naming someone isn't enough without permission.
	want(w.approver, changes.ApprovalMine, "waiting")
	want(dan, changes.ApprovalMine, "waiting", "finished")
	want(w.tech, changes.ApprovalMine)
	lost := dan
	lost.Perms = rbac.NewSet(rbac.ChangeRead)
	want(lost, changes.ApprovalMine)

	got := w.must(w.svc.Get(ctx, w.tech, waiting.Number))
	if !got.CanSetApprovers {
		t.Error("the raiser can't change approvers")
	}
	if got := w.must(w.svc.Get(ctx, dan, waiting.Number)); got.CanSetApprovers {
		t.Error("an approver can change approvers")
	}
	if got := w.must(w.svc.Get(ctx, w.tech, done.Number)); got.CanSetApprovers {
		t.Error("approvers can change after approval")
	}
	if _, _, err := w.svc.List(ctx, w.tech, changes.Filter{Approval: "everyone"}); !fieldError(err, "approval") {
		t.Errorf("unknown filter: %v", err)
	}
}

// The exception ends as soon as someone else can approve.
func TestSoleApproverStopsBeingSole(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only(w.admin)
	x, err := w.svc.Create(ctx, w.admin, content("Mine", changes.Normal))
	if err != nil {
		t.Fatal(err)
	}
	w.must(w.svc.Transition(ctx, w.admin, w.actor, x.Number, changes.Move{To: changes.AwaitingApproval, Approvers: ids(w.admin)}, nil))
	w.approverNamed("dan")
	got := w.must(w.svc.Get(ctx, w.admin, x.Number))
	if got.CanDecide || !got.NeedsApprover || got.Approvals[0].Eligible {
		t.Fatalf("can decide %v, needs %v, %+v", got.CanDecide, got.NeedsApprover, got.Approvals)
	}
	if _, err := w.decide(w.admin, x.Number, true, ""); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("decided: %v", err)
	}
	if waiting, err := w.svc.WaitingOn(ctx, w.tech.DepartmentID, x.ID, w.admin.UserID); err != nil || waiting {
		t.Errorf("waiting on = %v, %v", waiting, err)
	}
}

// published returns the events since the last call, as "type status names".
func (w *world) published() []string {
	w.t.Helper()
	rows, err := w.db.QueryContext(ctx, `SELECT type, visibility, payload FROM outbox_events ORDER BY id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var typ, vis string
		var payload []byte
		if err := rows.Scan(&typ, &vis, &payload); err != nil {
			w.t.Fatal(err)
		}
		if vis != "internal" {
			w.t.Errorf("%s is %s: requesters must never get change events", typ, vis)
		}
		if strings.Contains(string(payload), "patch it") || strings.Contains(string(payload), "secret reason") {
			w.t.Errorf("%s carries a plan or comment: %s", typ, payload)
		}
		var p struct {
			Data struct {
				Change    struct{ Key, Status string }
				Approvers []uuid.UUID
			}
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			w.t.Fatal(err)
		}
		line := strings.TrimPrefix(typ, "change.") + " " + p.Data.Change.Status
		asked := []string{}
		for _, id := range p.Data.Approvers {
			var name string
			if err := w.db.QueryRowContext(ctx, `SELECT display_name FROM users WHERE id = ?`, id).Scan(&name); err != nil {
				w.t.Fatal(err)
			}
			asked = append(asked, name)
		}
		slices.Sort(asked)
		if len(asked) > 0 {
			line += " " + strings.Join(asked, "+")
		}
		all = append(all, line)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	out := all[w.seen:]
	w.seen = len(all)
	return out
}

func (w *world) expectEvents(when string, want ...string) {
	w.t.Helper()
	if got := w.published(); strings.Join(got, "; ") != strings.Join(want, "; ") {
		w.t.Errorf("%s: published %q, want %q", when, got, want)
	}
}

func TestNormalChangeEvents(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.files()
	dan, eve := w.approverNamed("dan"), w.approverNamed("eve")
	x := w.create("Patch", changes.Normal)
	w.expectEvents("draft")
	w.submit(x.Number, w.approver, dan)
	w.expectEvents("submit", "awaiting_approval awaiting_approval cleo+dan")

	d := content("Patch", changes.Normal)
	d.Implementation = "patch it twice"
	w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	w.expectEvents("edited before anyone answered")
	w.must(w.decide(w.approver, x.Number, true, ""))
	w.expectEvents("one of two")
	d.Implementation = "patch it three times"
	w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	w.expectEvents("edited after an answer", "awaiting_approval awaiting_approval cleo+dan")

	w.must(w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.approver, dan, eve), nil))
	w.expectEvents("added", "awaiting_approval awaiting_approval eve")
	w.must(w.svc.SetApprovers(ctx, w.tech, x.Number, ids(w.approver, dan), nil))
	w.expectEvents("removed")

	w.must(w.decide(w.approver, x.Number, true, ""))
	w.must(w.decide(dan, x.Number, true, ""))
	w.expectEvents("all approved", "approved scheduled")
	f, err := w.addFile(w.tech, x.Number)
	if err != nil {
		t.Fatal(err)
	}
	w.expectEvents("file added to a scheduled change", "awaiting_approval awaiting_approval cleo+dan")
	w.must(w.decide(w.approver, x.Number, true, ""))
	if err := w.svc.RemoveFile(ctx, w.tech, x.Number, f.ID); err != nil {
		t.Fatal(err)
	}
	w.expectEvents("file removed after an answer", "awaiting_approval awaiting_approval cleo+dan")
	w.must(w.decide(dan, x.Number, false, "secret reason"))
	w.expectEvents("rejected", "rejected draft")
}

func TestEmergencyEvents(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Outage", changes.Emergency)
	w.must(w.move(w.tech, x.Number, changes.InProgress))
	w.expectEvents("started", "awaiting_approval in_progress cleo")
	waiting := func(want bool) {
		t.Helper()
		got, err := w.svc.WaitingOn(ctx, w.tech.DepartmentID, x.ID, w.approver.UserID)
		if err != nil || got != want {
			t.Errorf("waiting on = %v, %v, want %v", got, err, want)
		}
	}
	waiting(true)
	w.must(w.move(w.tech, x.Number, changes.Failed))
	w.expectEvents("finished", "awaiting_approval failed cleo")
	w.must(w.decide(w.approver, x.Number, false, "secret reason"))
	w.expectEvents("rejected", "rejected failed")
	waiting(false)
	d := content("Outage", changes.Emergency)
	d.Implementation = "patch it, after a restart failed"
	w.must(w.svc.Update(ctx, w.tech, x.Number, set(d), nil))
	w.expectEvents("written up again", "awaiting_approval failed cleo")
	waiting(true)
	w.must(w.decide(w.approver, x.Number, true, ""))
	w.expectEvents("approved", "approved failed")
}

// A queued email is dropped once the change is no longer waiting.
func TestWithdrawnIsNotWaiting(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.create("Patch", changes.Normal)
	w.submit(x.Number, w.approver)
	for _, want := range []bool{true, false} {
		got, err := w.svc.WaitingOn(ctx, w.tech.DepartmentID, x.ID, w.approver.UserID)
		if err != nil || got != want {
			t.Errorf("waiting on = %v, %v, want %v", got, err, want)
		}
		if want {
			w.must(w.move(w.tech, x.Number, changes.Draft))
		}
	}
}
