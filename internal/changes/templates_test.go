// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/page"
)

var saturday = time.Date(2027, 1, 16, 9, 0, 0, 0, time.UTC)

func templateContent(name string) changes.TemplateContent {
	return changes.TemplateContent{
		Name: name, Title: name + " the servers", Risk: changes.RiskLow,
		Implementation: "patch it", Rollback: "restore it", Duration: 90 * time.Minute,
	}
}

func (w *world) template(c changes.Caller, name string) changes.Template {
	w.t.Helper()
	x, err := w.svc.CreateTemplate(ctx, c, w.actor, templateContent(name))
	if err != nil {
		w.t.Fatal(err)
	}
	return x
}

func (w *world) mustTemplate(x changes.Template, err error) changes.Template {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
	return x
}

func (w *world) submitTemplate(c changes.Caller, id uuid.UUID, approvers ...changes.Caller) (changes.Template, error) {
	return w.svc.SubmitTemplate(ctx, c, w.actor, id, ids(approvers...), nil)
}

func (w *world) decideTemplate(c changes.Caller, id uuid.UUID, approve bool, comment string) (changes.Template, error) {
	x, err := w.svc.GetTemplate(ctx, w.auditor, id)
	if err != nil {
		return x, err
	}
	return w.svc.DecideTemplate(ctx, c, w.actor, id, changes.Decision{Approve: approve, Comment: comment, PlanVersion: x.PlanVersion})
}

// approvedTemplate is one tess wrote and cleo approved.
func (w *world) approvedTemplate(name string) changes.Template {
	w.t.Helper()
	x := w.template(w.tech, name)
	w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver))
	return w.mustTemplate(w.decideTemplate(w.approver, x.ID, true, ""))
}

func TestTemplateContent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, tt := range []struct {
		name  string
		edit  func(*changes.TemplateContent)
		field string
	}{
		{"no name", func(d *changes.TemplateContent) { d.Name = " " }, "name"},
		{"no title", func(d *changes.TemplateContent) { d.Title = "" }, "title"},
		{"no risk", func(d *changes.TemplateContent) { d.Risk = "" }, "risk"},
		{"no length", func(d *changes.TemplateContent) { d.Duration = 0 }, "duration_minutes"},
		{"part minutes", func(d *changes.TemplateContent) { d.Duration = 90 * time.Second }, "duration_minutes"},
		{"too long", func(d *changes.TemplateContent) { d.Duration = changes.MaxDuration + time.Minute }, "duration_minutes"},
		{"taken name", func(d *changes.TemplateContent) { d.Name = "PATCH" }, "name"},
	} {
		if tt.name == "taken name" {
			w.template(w.tech, "Patch")
		}
		d := templateContent("Other")
		tt.edit(&d)
		if _, err := w.svc.CreateTemplate(ctx, w.tech, w.actor, d); !fieldError(err, tt.field) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
	// A draft may be unfinished; it can't be submitted like that.
	d := templateContent("Half")
	d.Rollback = ""
	x, err := w.svc.CreateTemplate(ctx, w.tech, w.actor, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.submitTemplate(w.tech, x.ID, w.approver); !fieldError(err, "rollback_md") {
		t.Errorf("submitted: %v", err)
	}
}

func TestTemplatePermissions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.template(w.tech, "Patch")
	edit := func(d *changes.TemplateContent) error { d.Name = "Mine now"; return nil }
	for _, tt := range []struct {
		name string
		do   func() error
		want error
	}{
		{"requester creates", func() error {
			_, err := w.svc.CreateTemplate(ctx, w.requester, w.actor, templateContent("x"))
			return err
		}, changes.ErrForbidden},
		{"requester reads", func() error { _, err := w.svc.GetTemplate(ctx, w.requester, x.ID); return err }, changes.ErrNotFound},
		{"requester lists", func() error { _, err := w.svc.Templates(ctx, w.requester); return err }, changes.ErrNotFound},
		{"another department reads", func() error { _, err := w.svc.GetTemplate(ctx, w.outsider, x.ID); return err }, changes.ErrNotFound},
		{"another department raises", func() error { _, err := w.svc.Raise(ctx, w.outsider, x.ID, saturday); return err }, changes.ErrNotFound},
		{"another department deletes", func() error { return w.svc.DeleteTemplate(ctx, w.outsider, w.actor, x.ID) }, changes.ErrNotFound},
		{"a colleague edits", func() error { _, err := w.svc.UpdateTemplate(ctx, w.other, w.actor, x.ID, edit, nil); return err }, changes.ErrForbidden},
		{"a colleague submits", func() error { _, err := w.submitTemplate(w.other, x.ID, w.approver); return err }, changes.ErrForbidden},
		{"a colleague deletes", func() error { return w.svc.DeleteTemplate(ctx, w.other, w.actor, x.ID) }, changes.ErrForbidden},
		{"a stale edit", func() error {
			_, err := w.svc.UpdateTemplate(ctx, w.tech, w.actor, x.ID, edit, &[]int64{99})
			return err
		}, changes.ErrStale},
	} {
		if err := tt.do(); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	// Approvers must hold the permission in this department.
	for name, who := range map[string]changes.Caller{"another department's": w.outsider, "no permission": w.other} {
		if _, err := w.submitTemplate(w.tech, x.ID, who); !fieldError(err, "approvers") {
			t.Errorf("%s approver: %v", name, err)
		}
	}
}

func TestTemplateApprovalAndRaising(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.template(w.tech, "Patch")
	if _, err := w.svc.Raise(ctx, w.tech, x.ID, saturday); !errors.Is(err, changes.ErrNotApproved) {
		t.Fatalf("raised from a draft: %v", err)
	}
	got := w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver, dan))
	if got.Status != changes.TemplateAwaiting || got.SubmittedByName != "tess" || len(got.Approvals) != 2 || got.CanRaise {
		t.Fatalf("submitted: %+v", got)
	}
	got = w.mustTemplate(w.decideTemplate(w.approver, x.ID, true, ""))
	if got.Status != changes.TemplateAwaiting {
		t.Fatalf("one of two approved: %s", got.Status)
	}
	if _, err := w.decideTemplate(w.approver, x.ID, true, ""); !errors.Is(err, changes.ErrDecided) {
		t.Errorf("twice: %v", err)
	}
	if _, err := w.svc.DecideTemplate(ctx, dan, w.actor, x.ID, changes.Decision{Approve: true, PlanVersion: 99}); !errors.Is(err, changes.ErrStale) {
		t.Errorf("another version: %v", err)
	}
	if _, err := w.svc.Raise(ctx, w.tech, x.ID, saturday); !errors.Is(err, changes.ErrNotApproved) {
		t.Errorf("raised part-approved: %v", err)
	}
	got = w.mustTemplate(w.decideTemplate(dan, x.ID, true, ""))
	if got.Status != changes.TemplateApproved || !got.CanWithdraw {
		t.Fatalf("approved: %+v", got)
	}

	if _, err := w.svc.Raise(ctx, w.auditor, x.ID, saturday); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("read-only raise: %v", err)
	}
	if _, err := w.svc.Raise(ctx, w.tech, x.ID, time.Time{}); !fieldError(err, "planned_start") {
		t.Errorf("no start: %v", err)
	}
	c, err := w.svc.Raise(ctx, w.other, x.ID, saturday)
	if err != nil {
		t.Fatal(err)
	}
	if c.Type != changes.Standard || c.Status != changes.Scheduled || c.Title != "Patch the servers" ||
		c.Implementation != "patch it" || c.Rollback != "restore it" || c.RaisedBy != w.other.UserID ||
		!c.Planned.Start.Equal(saturday) || !c.Planned.End.Equal(saturday.Add(90*time.Minute)) ||
		c.TemplateID.UUID != x.ID || c.NeedsApprover || c.CanSetApprovers || c.FilesRemovable {
		t.Fatalf("raised: %+v", c)
	}
	events, _, err := w.svc.Events(ctx, w.other, c.Number, page.Request{})
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %v, %v", events, err)
	}
	var after struct {
		Template  string      `json:"template"`
		Version   int64       `json:"template_version"`
		Approvers []uuid.UUID `json:"approver_ids"`
	}
	if err := json.Unmarshal(events[0].After, &after); err != nil || after.Template != "Patch" || after.Version != 1 || len(after.Approvers) != 2 {
		t.Errorf("trail = %s", events[0].After)
	}
	// No approval queue for it, and it goes straight to work.
	queue, _, err := w.svc.List(ctx, w.tech, changes.Filter{Approval: changes.ApprovalNeeded})
	if err != nil || len(queue) != 0 {
		t.Errorf("waiting = %v, %v", queue, err)
	}
	w.must(w.move(w.other, c.Number, changes.InProgress))
	w.must(w.move(w.other, c.Number, changes.Completed))
	w.must(w.move(w.admin, c.Number, changes.Reviewed))
}

func TestStandardChangeKeepsItsPlan(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.approvedTemplate("Patch")
	c, err := w.svc.Raise(ctx, w.tech, x.ID, saturday)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		edit  func(*changes.Content)
		field string
	}{
		{"implementation", func(d *changes.Content) { d.Implementation = "something else" }, "implementation_md"},
		{"rollback", func(d *changes.Content) { d.Rollback = "" }, "rollback_md"},
		{"risk", func(d *changes.Content) { d.Risk = changes.RiskHigh }, "risk"},
		{"type", func(d *changes.Content) { d.Type = changes.Normal }, "type"},
		{"longer", func(d *changes.Content) { d.Planned.End = d.Planned.End.Add(time.Hour) }, "planned_end"},
		{"no window", func(d *changes.Content) { d.Planned = nil }, "planned_end"},
		{"no title", func(d *changes.Content) { d.Title = "" }, "title"},
	} {
		// The admin too: managing changes doesn't widen an approval.
		_, err := w.svc.Update(ctx, w.admin, c.Number, func(d *changes.Content) error { tt.edit(d); return nil }, nil)
		if !fieldError(err, tt.field) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
	w.files()
	if _, err := w.addFile(w.tech, c.Number); !fieldError(err, "files") {
		t.Errorf("add file: %v", err)
	}
	if err := w.svc.RemoveFile(ctx, w.tech, c.Number, uuid.Must(uuid.NewV7())); !fieldError(err, "files") {
		t.Errorf("remove file: %v", err)
	}
	// Moving it and renaming it leave it scheduled.
	got := w.must(w.svc.Update(ctx, w.tech, c.Number, func(d *changes.Content) error {
		d.Title = "Patch on Sunday instead"
		d.Planned = &changes.Window{Start: d.Planned.Start.Add(24 * time.Hour), End: d.Planned.End.Add(24 * time.Hour)}
		return nil
	}, nil))
	if got.Status != changes.Scheduled || got.PlanVersion != c.PlanVersion || !got.Planned.Start.Equal(saturday.Add(24*time.Hour)) {
		t.Errorf("moved: %+v", got)
	}
	// It can be dropped, and then stays dropped.
	got = w.must(w.move(w.tech, c.Number, changes.Draft))
	if len(got.Next) != 0 {
		t.Errorf("next from draft = %v", got.Next)
	}
}

func TestEditingATemplateEndsItsApproval(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.approvedTemplate("Patch")
	c, err := w.svc.Raise(ctx, w.tech, x.ID, saturday)
	if err != nil {
		t.Fatal(err)
	}
	got := w.mustTemplate(w.svc.UpdateTemplate(ctx, w.tech, w.actor, x.ID, func(d *changes.TemplateContent) error {
		d.Name, d.Title = "Monthly patching", "Patch"
		return nil
	}, nil))
	if got.Status != changes.TemplateApproved || got.PlanVersion != 1 {
		t.Fatalf("renamed: %s v%d", got.Status, got.PlanVersion)
	}
	for _, edit := range []func(*changes.TemplateContent){
		func(d *changes.TemplateContent) { d.Implementation = "patch and reboot" },
		func(d *changes.TemplateContent) { d.Rollback = "uninstall" },
		func(d *changes.TemplateContent) { d.Risk = changes.RiskHigh },
		func(d *changes.TemplateContent) { d.Duration = time.Hour },
	} {
		before := got.PlanVersion
		got = w.mustTemplate(w.svc.UpdateTemplate(ctx, w.tech, w.actor, x.ID, func(d *changes.TemplateContent) error { edit(d); return nil }, nil))
		if got.Status != changes.TemplateDraft || got.PlanVersion != before+1 || got.Approvals[0].Decision != changes.Pending || got.CanRaise {
			t.Fatalf("edited: %s v%d %+v", got.Status, got.PlanVersion, got.Approvals)
		}
		if _, err := w.svc.Raise(ctx, w.tech, x.ID, saturday); !errors.Is(err, changes.ErrNotApproved) {
			t.Fatalf("raised: %v", err)
		}
		w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver))
		got = w.mustTemplate(w.decideTemplate(w.approver, x.ID, true, ""))
	}
	// What was raised before keeps the plan it was approved with.
	old := w.must(w.svc.Get(ctx, w.tech, c.Number))
	if old.Implementation != "patch it" || old.Status != changes.Scheduled {
		t.Errorf("earlier change: %+v", old)
	}

	// Approval can be taken away, by an approver as well as the owner.
	if _, err := w.svc.WithdrawTemplate(ctx, w.other, w.actor, x.ID, nil); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("colleague withdrew: %v", err)
	}
	got = w.mustTemplate(w.svc.WithdrawTemplate(ctx, w.approver, w.actor, x.ID, nil))
	if got.Status != changes.TemplateDraft {
		t.Errorf("withdrawn: %s", got.Status)
	}
	if _, err := w.svc.Raise(ctx, w.tech, x.ID, saturday); !errors.Is(err, changes.ErrNotApproved) {
		t.Errorf("raised after withdrawal: %v", err)
	}

	// Deleting it unlinks the changes and keeps their trail.
	if err := w.svc.DeleteTemplate(ctx, w.tech, w.actor, x.ID); err != nil {
		t.Fatal(err)
	}
	old = w.must(w.svc.Get(ctx, w.tech, c.Number))
	if old.TemplateID.Valid || old.Status != changes.Scheduled {
		t.Errorf("after delete: %+v", old)
	}
}

func TestTemplateRejection(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.template(w.tech, "Patch")
	w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver))
	if _, err := w.decideTemplate(w.approver, x.ID, false, " "); !fieldError(err, "comment") {
		t.Errorf("no reason: %v", err)
	}
	got := w.mustTemplate(w.decideTemplate(w.approver, x.ID, false, "no window"))
	if got.Status != changes.TemplateDraft || got.Approvals[0].Comment != "no window" {
		t.Fatalf("rejected: %+v", got)
	}
	if _, err := w.submitTemplate(w.tech, x.ID, dan); !fieldError(err, "approvers") {
		t.Errorf("round the rejecter: %v", err)
	}
	ps, err := w.svc.TemplateCandidates(ctx, w.tech, x.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Required != (p.ID == w.approver.UserID) {
			t.Errorf("required: %+v", p)
		}
	}
	w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver))
	// Replacing them while it waits can't drop the rejecter either.
	if _, err := w.svc.SetTemplateApprovers(ctx, w.tech, x.ID, ids(dan), nil); !fieldError(err, "approvers") {
		t.Errorf("dropped: %v", err)
	}
	got = w.mustTemplate(w.svc.SetTemplateApprovers(ctx, w.tech, x.ID, ids(w.approver, dan), nil))
	if len(got.Approvals) != 2 {
		t.Errorf("approvals = %+v", got.Approvals)
	}
}

// Whoever submits a version can't approve it, whoever wrote the first one.
func TestTemplateSubmitterCannotApprove(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.template(w.tech, "Patch")
	if _, err := w.submitTemplate(w.admin, x.ID, w.admin); !fieldError(err, "approvers") {
		t.Fatalf("self listed: %v", err)
	}
	// Someone else wrote it, then ada submits: the writer's approval would do,
	// hers wouldn't.
	w.mustTemplate(w.submitTemplate(w.admin, x.ID, w.approver))
	if _, err := w.decideTemplate(w.admin, x.ID, true, ""); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("submitter decided: %v", err)
	}

	// Unless nobody else can.
	w.only(w.admin)
	y := w.template(w.admin, "Reboot")
	w.mustTemplate(w.submitTemplate(w.admin, y.ID, w.admin))
	got := w.mustTemplate(w.decideTemplate(w.admin, y.ID, true, ""))
	if got.Status != changes.TemplateApproved || !got.Approvals[0].Self {
		t.Fatalf("sole: %+v", got)
	}
	var marked int
	if err := w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log
		WHERE action = 'change.template_approved' AND json_extract(details, '$.self_approval') = 1`).Scan(&marked); err != nil || marked != 1 {
		t.Errorf("self approval audited %d times, %v", marked, err)
	}
}

// Listed while they were the only approver, a submitter loses the decision
// as soon as someone else can approve.
func TestTemplateSoleApproverStopsBeingSole(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.only(w.admin)
	x := w.template(w.admin, "Patch")
	w.mustTemplate(w.submitTemplate(w.admin, x.ID, w.admin))
	w.approverNamed("dan")
	got := w.mustTemplate(w.svc.GetTemplate(ctx, w.admin, x.ID))
	if got.CanDecide || !got.NeedsApprover || got.Approvals[0].Eligible {
		t.Fatalf("can decide %v, needs %v, %+v", got.CanDecide, got.NeedsApprover, got.Approvals)
	}
	if _, err := w.decideTemplate(w.admin, x.ID, true, ""); !errors.Is(err, changes.ErrForbidden) {
		t.Errorf("decided: %v", err)
	}
}

// The database itself refuses a change pointing at another department's
// template.
func TestTemplateLinkStaysInItsDepartment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.approvedTemplate("Patch")
	_, err := w.db.ExecContext(ctx, `INSERT INTO changes (id, department_id, number, title, type, risk, raised_by, template_id)
		VALUES (?, ?, 1, 't', 'standard', 'low', ?, ?)`,
		uuid.Must(uuid.NewV7()), w.outsider.DepartmentID, w.outsider.UserID, x.ID)
	if err == nil || !strings.Contains(err.Error(), "no such template") {
		t.Errorf("err = %v", err)
	}
}

// Template events go to the outbox, internal only and without the plans.
func TestTemplateEventsArePublished(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	types := func() []string {
		t.Helper()
		rows, err := w.db.QueryContext(ctx, `SELECT type, visibility, payload FROM outbox_events ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var typ, vis, payload string
			if err := rows.Scan(&typ, &vis, &payload); err != nil {
				t.Fatal(err)
			}
			if vis != "internal" {
				t.Errorf("%s is %s", typ, vis)
			}
			for _, secret := range []string{templateContent("x").Implementation, templateContent("x").Rollback, "not like that"} {
				if strings.Contains(payload, secret) {
					t.Errorf("%s carries %q: %s", typ, secret, payload)
				}
			}
			out = append(out, strings.TrimPrefix(typ, "change_template."))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	x := w.template(w.tech, "Patching")
	w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver, dan))
	w.mustTemplate(w.decideTemplate(w.approver, x.ID, true, ""))
	if got := types(); !slices.Equal(got, []string{"awaiting_approval"}) {
		t.Fatalf("one of two: %v", got)
	}
	w.mustTemplate(w.decideTemplate(dan, x.ID, false, "not like that"))
	w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver, dan))
	w.mustTemplate(w.decideTemplate(w.approver, x.ID, true, ""))
	w.mustTemplate(w.decideTemplate(dan, x.ID, true, ""))
	want := []string{"awaiting_approval", "rejected", "awaiting_approval", "approved"}
	if got := types(); !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

func TestTemplatesWaitingForMe(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dan := w.approverNamed("dan")
	x := w.template(w.tech, "Patch")
	w.template(w.tech, "A draft")
	waiting := func(c changes.Caller) []string {
		t.Helper()
		list, err := w.svc.Templates(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, x := range list {
			if x.CanDecide {
				names = append(names, x.Name)
			}
		}
		return names
	}
	check := func(when string, c changes.Caller, want ...string) {
		t.Helper()
		if got := waiting(c); !slices.Equal(got, want) {
			t.Errorf("%s: waiting = %v, want %v", when, got, want)
		}
	}
	check("a draft", w.approver)
	w.mustTemplate(w.submitTemplate(w.tech, x.ID, w.approver, dan))
	check("listed", w.approver, "Patch")
	check("also listed", dan, "Patch")
	check("not listed", w.tech)
	// Listed, but no longer holding the permission.
	lost := w.approver
	lost.Perms = w.tech.Perms
	check("lost the permission", lost)
	w.mustTemplate(w.decideTemplate(w.approver, x.ID, true, ""))
	check("answered", w.approver)
	check("still to answer", dan, "Patch")
	w.mustTemplate(w.decideTemplate(dan, x.ID, false, "no"))
	check("rejected", dan)
}
