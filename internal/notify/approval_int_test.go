// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify_test

import (
	"mime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/rbac"
)

type approvalWorld struct {
	*mailWorld
	changes         *changes.Service
	dan, cleo, carl uuid.UUID
}

func newApprovalWorld(t *testing.T) *approvalWorld {
	t.Helper()
	w := &approvalWorld{mailWorld: newMailWorld(t)}
	w.changes = changes.NewService(w.db, w.rbac, func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now })
	w.svc.SetApprovals(w.changes)
	w.disp.Register(w.svc.ApprovalEmailSink())
	w.dan = w.user("dan", "Dan Admin", "dan@example.org", rbac.RoleDepartmentAdmin)
	w.cleo = w.user("cleo", "Cleo Client", "cleo@example.org", rbac.RoleChangeApprover)
	w.carl = w.user("carl", "Carl Client", "carl@example.org", rbac.RoleChangeApprover)
	return w
}

func (w *approvalWorld) caller(user uuid.UUID) changes.Caller {
	w.t.Helper()
	p, err := w.rbac.PermissionsFor(ctx, user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return changes.Caller{UserID: user, DepartmentID: w.it, Perms: p}
}

func (w *approvalWorld) change(typ changes.Type) changes.Change {
	w.t.Helper()
	start := time.Date(2027, 1, 9, 9, 0, 0, 0, time.UTC)
	x, err := w.changes.Create(ctx, w.caller(w.tech), changes.Content{
		Title: "Patch the DCs", Type: typ, Risk: changes.RiskHigh, Implementation: "the admin password is hunter2",
		Rollback: "snapshot", Planned: &changes.Window{Start: start, End: start.Add(time.Hour)},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return x
}

func (w *approvalWorld) move(by uuid.UUID, n int64, to changes.Status, approvers ...uuid.UUID) {
	w.t.Helper()
	if _, err := w.changes.Transition(ctx, w.caller(by), w.actor, n, changes.Move{To: to, Approvers: approvers}, nil); err != nil {
		w.t.Fatal(err)
	}
}

// to lists who has been mailed since from, and checks nothing leaked.
func (w *approvalWorld) to(from int) []string {
	w.t.Helper()
	w.run()
	out := []string{}
	for _, m := range w.smtp.sent()[from:] {
		if strings.Contains(m.text+m.html, "hunter2") {
			w.t.Errorf("the plan was emailed:\n%s", m.text)
		}
		out = append(out, m.to)
	}
	slices.Sort(out)
	return out
}

func TestApproverEmails(t *testing.T) {
	t.Parallel()
	w := newApprovalWorld(t)
	x := w.change(changes.Normal)
	w.move(w.tech, x.Number, changes.AwaitingApproval, w.dan, w.cleo)
	if got := w.to(0); !slices.Equal(got, []string{"cleo@example.org", "dan@example.org"}) {
		t.Fatalf("mailed %v", got)
	}
	m := w.smtp.sent()[0]
	subj, _ := new(mime.WordDecoder).DecodeHeader(m.msg.Header.Get("Subject"))
	if subj != "[IT-C1] Approval needed: Patch the DCs" || m.msg.Header.Get("Reply-To") != "" {
		t.Errorf("subject %q, Reply-To %q", subj, m.msg.Header.Get("Reply-To"))
	}
	for _, body := range []string{m.text, m.html} {
		if !strings.Contains(body, "needs your approval") || !strings.Contains(body, "Tess Tech") ||
			!strings.Contains(body, "https://help.example.org/it/changes/IT-C1") || strings.Contains(body, "Reply to this") {
			t.Errorf("body:\n%s", body)
		}
	}
}

// Who is still waited on is checked as the mail goes out.
func TestApproverEmailsAreRechecked(t *testing.T) {
	t.Parallel()
	w := newApprovalWorld(t)
	x := w.change(changes.Normal)
	w.move(w.tech, x.Number, changes.AwaitingApproval, w.dan, w.cleo, w.carl)
	// Before anything is sent: dan answers, and cleo loses the role.
	if _, err := w.changes.Decide(ctx, w.caller(w.dan), w.actor, x.Number, changes.Decision{Approve: true, PlanVersion: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ExecContext(ctx, `DELETE FROM memberships WHERE user_id = ?`, w.cleo); err != nil {
		t.Fatal(err)
	}
	if got := w.to(0); !slices.Equal(got, []string{"carl@example.org"}) {
		t.Errorf("mailed %v", got)
	}
}

func TestEmergencyEmails(t *testing.T) {
	t.Parallel()
	w := newApprovalWorld(t)
	x := w.change(changes.Emergency)
	// Dan starts it and is listed: no mail to himself.
	w.move(w.dan, x.Number, changes.InProgress, w.dan, w.cleo)
	if got := w.to(0); !slices.Equal(got, []string{"cleo@example.org"}) {
		t.Fatalf("started: %v", got)
	}
	if m := w.smtp.sent()[0]; !strings.Contains(m.text, "started an emergency change") || strings.Contains(m.text, "needs your approval") {
		t.Errorf("started:\n%s", m.text)
	}
	w.move(w.tech, x.Number, changes.Completed)
	if got := w.to(1); !slices.Equal(got, []string{"cleo@example.org", "dan@example.org"}) {
		t.Fatalf("finished: %v", got)
	}
}

// A department that doesn't send email doesn't send these either.
func TestApproverEmailsOff(t *testing.T) {
	t.Parallel()
	w := newApprovalWorld(t)
	if _, err := w.db.ExecContext(ctx, `UPDATE departments SET email_enabled = 0 WHERE id = ?`, w.it); err != nil {
		t.Fatal(err)
	}
	x := w.change(changes.Normal)
	w.move(w.tech, x.Number, changes.AwaitingApproval, w.dan)
	if got := w.to(0); len(got) != 0 {
		t.Errorf("mailed %v", got)
	}
}

// Approvers of a standard change template are told the same way, and the
// plans stay out of the mail.
func TestTemplateApproverEmails(t *testing.T) {
	t.Parallel()
	w := newApprovalWorld(t)
	tpl, err := w.changes.CreateTemplate(ctx, w.caller(w.tech), w.actor, changes.TemplateContent{
		Name: "Patch <DCs>", Title: "Patch the DCs", Risk: changes.RiskLow, Implementation: "the admin password is hunter2",
		Rollback: "snapshot", Duration: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.changes.SubmitTemplate(ctx, w.caller(w.tech), w.actor, tpl.ID, []uuid.UUID{w.cleo}, nil); err != nil {
		t.Fatal(err)
	}
	if got := w.to(0); !slices.Equal(got, []string{"cleo@example.org"}) {
		t.Fatalf("mailed %v", got)
	}
	m := w.smtp.sent()[0]
	subj, _ := new(mime.WordDecoder).DecodeHeader(m.msg.Header.Get("Subject"))
	if subj != "Approval needed: standard change template Patch <DCs>" {
		t.Errorf("subject %q", subj)
	}
	link := "https://help.example.org/it/changes/templates/" + tpl.ID.String()
	for _, body := range []string{m.text, m.html} {
		if !strings.Contains(body, "needs your approval") || !strings.Contains(body, link) {
			t.Errorf("body:\n%s", body)
		}
	}
	if strings.Contains(m.html, "<DCs>") {
		t.Errorf("the name wasn't escaped:\n%s", m.html)
	}
	// Only the newly listed are asked when the list changes.
	if _, err := w.changes.SetTemplateApprovers(ctx, w.caller(w.tech), tpl.ID, []uuid.UUID{w.cleo, w.carl}, nil); err != nil {
		t.Fatal(err)
	}
	if got := w.to(1); !slices.Equal(got, []string{"carl@example.org"}) {
		t.Errorf("added: mailed %v", got)
	}
}
