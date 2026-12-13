// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package recurring_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
)

// The clock starts on Monday 7 December 2026; the schedules below are for
// Saturdays at 09:00 London, which is 09:00 UTC in winter.
type changeSchedules struct {
	*world
	changes  *changes.Service
	approver uuid.UUID
	template uuid.UUID
}

func newChangeSchedules(t *testing.T) *changeSchedules {
	t.Helper()
	w := &changeSchedules{world: newWorld(t)}
	w.changes = changes.NewService(w.pool, w.rbac, w.clock.Now)
	w.svc.SetChanges(w.changes)
	w.approver = w.user("cleo", w.it, rbac.RoleChangeApprover)
	x, err := w.changes.CreateTemplate(context.Background(), w.caller(w.admin), w.actor, changes.TemplateContent{
		Name: "Patching", Title: "Patch the servers", Risk: changes.RiskLow,
		Implementation: "patch it", Rollback: "restore it", Duration: 90 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.template = x.ID
	w.approve()
	return w
}

func (w *changeSchedules) caller(user uuid.UUID) changes.Caller {
	w.t.Helper()
	p, err := w.rbac.PermissionsFor(context.Background(), user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return changes.Caller{UserID: user, DepartmentID: w.it, Perms: p}
}

func (w *changeSchedules) approve() {
	w.t.Helper()
	ctx := context.Background()
	x, err := w.changes.SubmitTemplate(ctx, w.caller(w.admin), w.actor, w.template, []uuid.UUID{w.approver}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.changes.DecideTemplate(ctx, w.caller(w.approver), w.actor, w.template,
		changes.Decision{Approve: true, PlanVersion: x.PlanVersion}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *changeSchedules) withdraw() {
	w.t.Helper()
	if _, err := w.changes.WithdrawTemplate(context.Background(), w.caller(w.admin), w.actor, w.template, nil); err != nil {
		w.t.Fatal(err)
	}
}

func (w *changeSchedules) weekly(leadDays int) recurring.ChangeSchedulePatch {
	return recurring.ChangeSchedulePatch{
		Template: &w.template, Rule: ptr("FREQ=WEEKLY;BYDAY=SA"), StartsAt: ptr("2026-12-05T09:00"),
		LeadMinutes: ptr(int64(leadDays * 24 * 60)),
	}
}

func (w *changeSchedules) schedule(leadDays int) recurring.ChangeSchedule {
	w.t.Helper()
	s, err := w.svc.CreateChangeSchedule(context.Background(), w.actor, w.it, w.weekly(leadDays), true)
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

// run moves the clock to a London time and runs the scheduler.
func (w *changeSchedules) run(when string, created, missed int) {
	w.t.Helper()
	w.clock.Set(at(when))
	res, err := w.svc.RunDue(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	if res.Created != created || res.Missed != missed || res.Failed != 0 {
		w.t.Fatalf("%s: %+v, want %d created and %d missed", when, res, created, missed)
	}
}

func (w *changeSchedules) get(id uuid.UUID) recurring.ChangeSchedule {
	w.t.Helper()
	s, err := w.svc.GetChangeSchedule(context.Background(), w.it, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

// planned lists the planned starts of the changes raised so far.
func (w *changeSchedules) planned() []string {
	w.t.Helper()
	rows, err := w.pool.QueryContext(context.Background(), `SELECT substr(planned_start_at, 1, 16) || ' ' || status || ' ' || type FROM changes ORDER BY number`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *changeSchedules) expectPlanned(dates ...string) {
	w.t.Helper()
	got := w.planned()
	if len(got) != len(dates) {
		w.t.Fatalf("changes %v, want %v", got, dates)
	}
	for i, d := range dates {
		if want := d + "T09:00 scheduled standard"; got[i] != want {
			w.t.Errorf("change %d = %q, want %q", i+1, got[i], want)
		}
	}
}

func day(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(london).Format(recurring.LocalLayout)
}

func TestChangeIsRaisedItsLeadTimeAhead(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	s := w.schedule(3)
	if day(s.NextPlannedAt) != "2026-12-12T09:00" || day(s.NextRaiseAt) != "2026-12-09T09:00" || !s.TemplateApproved {
		t.Fatalf("new schedule: %+v", s)
	}
	w.run("2026-12-09T08:59", 0, 0)
	w.run("2026-12-09T09:00", 1, 0)
	w.run("2026-12-09T09:01", 0, 0)
	w.expectPlanned("2026-12-12")
	s = w.get(s.ID)
	if s.LastResult != "created" || s.LastChangeNumber == nil || *s.LastChangeNumber != 1 ||
		day(s.NextPlannedAt) != "2026-12-19T09:00" || day(s.NextRaiseAt) != "2026-12-16T09:00" {
		t.Errorf("after the run: %+v", s)
	}
	c, err := w.changes.Get(context.Background(), w.caller(w.admin), 1)
	if err != nil {
		t.Fatal(err)
	}
	if c.RaisedBy != w.admin || c.TemplateID.UUID != w.template || !c.Planned.End.Equal(c.Planned.Start.Add(90*time.Minute)) {
		t.Errorf("change: %+v", c)
	}
}

// A lead longer than the gap between runs raises each one that is within it.
func TestLongLeadRaisesEachOccurrence(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	w.schedule(30)
	w.run("2026-12-07T12:01", 4, 0)
	w.expectPlanned("2026-12-12", "2026-12-19", "2026-12-26", "2027-01-02")
	w.run("2026-12-07T12:02", 0, 0)
}

func TestLeadZeroRaisesAtTheStart(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	w.schedule(0)
	w.run("2026-12-12T08:59", 0, 0)
	w.run("2026-12-12T09:01", 1, 0)
	w.expectPlanned("2026-12-12")
}

// Editing a schedule after it has raised a change ahead of time mustn't
// raise that one again.
func TestEditingAScheduleDoesNotRaiseTwice(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	ctx := context.Background()
	s := w.schedule(3)
	w.run("2026-12-09T09:00", 1, 0)
	for _, p := range []recurring.ChangeSchedulePatch{
		{Active: ptr(false)}, {Active: ptr(true)}, {StartsAt: ptr("2026-11-28T09:00")}, {LeadMinutes: ptr(int64(7 * 24 * 60))},
	} {
		if _, err := w.svc.UpdateChangeSchedule(ctx, w.actor, w.it, s.ID, p, true); err != nil {
			t.Fatal(err)
		}
		w.run("2026-12-09T09:05", 0, 0)
	}
	if got := w.get(s.ID); day(got.NextPlannedAt) != "2026-12-19T09:00" || day(got.NextRaiseAt) != "2026-12-12T09:00" {
		t.Errorf("after the edits: %+v", got)
	}
	w.expectPlanned("2026-12-12")
}

func TestUnapprovedTemplateWaits(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	s := w.schedule(3)
	w.withdraw()
	w.run("2026-12-09T09:00", 0, 0)
	w.run("2026-12-11T09:00", 0, 0)
	if got := w.get(s.ID); got.TemplateApproved || day(got.NextPlannedAt) != "2026-12-12T09:00" || got.LastResult != "" {
		t.Fatalf("waiting: %+v", got)
	}
	// Approved while there's still time: raised.
	w.approve()
	w.run("2026-12-11T10:00", 1, 0)
	w.expectPlanned("2026-12-12")
}

func TestUnapprovedPastTheWindowIsMissed(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	s := w.schedule(3)
	w.withdraw()
	w.run("2026-12-12T10:29", 0, 0)
	w.run("2026-12-12T10:30", 0, 1)
	got := w.get(s.ID)
	if got.LastResult != "missed" || got.LastChangeNumber != nil || day(got.NextPlannedAt) != "2026-12-19T09:00" {
		t.Errorf("missed: %+v", got)
	}
	var n int
	if err := w.pool.QueryRowContext(context.Background(),
		`SELECT count(*) FROM audit_log WHERE action = 'recurring.change_missed' AND target_id = ?`, s.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("audit entries = %d, %v", n, err)
	}
	w.expectPlanned()
}

// A server that was down raises a change whose window is still open, and
// records one miss for those that have passed, not one each.
func TestChangeScheduleAfterDowntime(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	s := w.schedule(3)
	w.run("2026-12-12T09:30", 1, 0)
	w.expectPlanned("2026-12-12")
	w.run("2027-01-04T12:00", 0, 1)
	w.expectPlanned("2026-12-12")
	if got := w.get(s.ID); day(got.NextPlannedAt) != "2027-01-09T09:00" {
		t.Errorf("moved to %s", day(got.NextPlannedAt))
	}
	w.run("2027-01-06T09:00", 1, 0)
	w.expectPlanned("2026-12-12", "2027-01-09")
}

func TestChangeScheduleRefusals(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	ctx := context.Background()
	for name, edit := range map[string]func(*recurring.ChangeSchedulePatch){
		"template_id":  func(p *recurring.ChangeSchedulePatch) { p.Template = ptr(uuid.Must(uuid.NewV7())) },
		"rrule":        func(p *recurring.ChangeSchedulePatch) { p.Rule = ptr("FREQ=HOURLY") },
		"lead_minutes": func(p *recurring.ChangeSchedulePatch) { p.LeadMinutes = ptr(int64(43201)) },
		"starts_at":    func(p *recurring.ChangeSchedulePatch) { p.StartsAt = nil },
	} {
		p := w.weekly(1)
		edit(&p)
		_, err := w.svc.CreateChangeSchedule(ctx, w.actor, w.it, p, true)
		fieldErr(t, err, name)
	}
	// Another department's template is as unknown as no template.
	_, err := w.svc.CreateChangeSchedule(ctx, w.actor, w.fac, w.weekly(1), true)
	fieldErr(t, err, "template_id")
	if _, err := w.svc.CreateChangeSchedule(ctx, w.actor, w.it, w.weekly(1), false); !errors.Is(err, recurring.ErrForbidden) {
		t.Errorf("without change.create: %v", err)
	}
	s := w.schedule(1)
	if _, err := w.svc.UpdateChangeSchedule(ctx, w.actor, w.it, s.ID, recurring.ChangeSchedulePatch{Active: ptr(false)}, false); !errors.Is(err, recurring.ErrForbidden) {
		t.Errorf("update without change.create: %v", err)
	}
	other := audit.Actor{UserID: w.facTech, Username: "factech"}
	if _, err := w.svc.GetChangeSchedule(ctx, w.fac, s.ID); !errors.Is(err, recurring.ErrNotFound) {
		t.Errorf("get from another department: %v", err)
	}
	if _, err := w.svc.UpdateChangeSchedule(ctx, other, w.fac, s.ID, recurring.ChangeSchedulePatch{Active: ptr(false)}, true); !errors.Is(err, recurring.ErrNotFound) {
		t.Errorf("update from another department: %v", err)
	}
	if err := w.svc.DeleteChangeSchedule(ctx, other, w.fac, s.ID); !errors.Is(err, recurring.ErrNotFound) {
		t.Errorf("delete from another department: %v", err)
	}
	if list, err := w.svc.ChangeSchedules(ctx, w.fac); err != nil || len(list) != 0 {
		t.Errorf("another department's list: %v, %v", list, err)
	}
	// A template that isn't approved can't be scheduled.
	w.withdraw()
	_, err = w.svc.CreateChangeSchedule(ctx, w.actor, w.it, w.weekly(1), true)
	fieldErr(t, err, "template_id")
}

func TestTemplateWithAScheduleStays(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	ctx := context.Background()
	s := w.schedule(3)
	w.run("2026-12-09T09:00", 1, 0)
	if err := w.changes.DeleteTemplate(ctx, w.caller(w.admin), w.actor, w.template); !errors.Is(err, changes.ErrInUse) {
		t.Fatalf("delete while scheduled: %v", err)
	}
	if err := w.svc.DeleteChangeSchedule(ctx, w.actor, w.it, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.changes.DeleteTemplate(ctx, w.caller(w.admin), w.actor, w.template); err != nil {
		t.Fatal(err)
	}
	w.expectPlanned("2026-12-12")
}

func TestArchivedDepartmentRaisesNoChanges(t *testing.T) {
	t.Parallel()
	w := newChangeSchedules(t)
	w.schedule(3)
	w.exec(`UPDATE departments SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?1`, w.it)
	w.run("2026-12-09T09:00", 0, 0)
	w.expectPlanned()
}
