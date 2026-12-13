// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package kb_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/kb"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

type world struct {
	t   *testing.T
	db  *store.DB
	svc *kb.Service
	// In the IT department.
	editor, publisher, auditor, requester kb.Caller
	// A publisher in another department.
	outsider kb.Caller
	actor    audit.Actor
	category uuid.UUID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := storetest.New(t)
	w := &world{t: t, db: db, svc: kb.NewService(db, nil), category: uuid.Must(uuid.NewV7())}
	files, err := attachments.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.svc.SetStore(files)

	user, it, hr := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'sam', 'Sam')`, user)
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'HR', 'hr', 'HR')`, it, hr)
	w.exec(`INSERT INTO categories (id, department_id, name) VALUES (?, ?, 'Network')`, w.category, it)

	caller := func(dept uuid.UUID, perms ...rbac.Permission) kb.Caller {
		return kb.Caller{UserID: user, DepartmentID: dept, Perms: rbac.NewSet(perms...)}
	}
	all := []rbac.Permission{rbac.KBReadInternal, rbac.KBWrite, rbac.KBPublish}
	w.editor = caller(it, rbac.KBReadInternal, rbac.KBWrite)
	w.publisher = caller(it, all...)
	w.auditor = caller(it, rbac.KBReadInternal)
	w.requester = caller(it, rbac.TicketReplyOwn)
	w.outsider = caller(hr, all...)
	w.actor = audit.Actor{UserID: user, Username: "sam"}
	return w
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) create(title, body string, v kb.Visibility) kb.Article {
	w.t.Helper()
	a, err := w.svc.Create(ctx, w.editor, kb.NewArticle{Title: title, Body: body, Visibility: v})
	if err != nil {
		w.t.Fatal(err)
	}
	return a
}

func (w *world) publish(a kb.Article) kb.Article {
	w.t.Helper()
	out, err := w.svc.Publish(ctx, w.publisher, w.actor, a.ID, a.Latest.Number)
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) save(a kb.Article, title, body string, files ...uuid.UUID) kb.Article {
	w.t.Helper()
	out, err := w.svc.Save(ctx, w.editor, a.ID, a.Latest.Number, kb.Draft{Title: title, Body: body, Files: files})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) titles(c kb.Caller, f kb.Filter) string {
	w.t.Helper()
	items, _, err := w.svc.List(ctx, c, f)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, i := range items {
		out = append(out, i.Title)
	}
	return strings.Join(out, ",")
}

// Who sees what, at each stage of an article's life.
func TestVisibility(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                       string
		visibility                 kb.Visibility
		publish, archive           bool
		editor, auditor, requester bool
	}{
		{"internal draft", kb.Internal, false, false, true, false, false},
		{"requester draft", kb.Requesters, false, false, true, false, false},
		{"internal published", kb.Internal, true, false, true, true, false},
		{"requester published", kb.Requesters, true, false, true, true, true},
		{"archived", kb.Requesters, true, true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			a := w.create("Vpn setup", "secret steps", tc.visibility)
			if tc.publish {
				w.publish(a)
			}
			if tc.archive {
				if err := w.svc.SetArchived(ctx, w.publisher, w.actor, a.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			for who, c := range map[string]struct {
				caller kb.Caller
				sees   bool
			}{
				"editor":    {w.editor, tc.editor},
				"auditor":   {w.auditor, tc.auditor},
				"requester": {w.requester, tc.requester},
				"outsider":  {w.outsider, false},
				"nobody":    {kb.Caller{DepartmentID: w.editor.DepartmentID}, false},
			} {
				_, err := w.svc.Get(ctx, c.caller, a.ID)
				if c.sees && err != nil || !c.sees && !errors.Is(err, kb.ErrNotFound) {
					t.Errorf("%s: Get err = %v, sees = %v", who, err, c.sees)
				}
				if who == "nobody" {
					continue
				}
				f := kb.Filter{Archived: tc.archive && c.caller.Perms.Has(rbac.KBWrite)}
				for _, text := range []string{"", "secret"} {
					f.Text = text
					if got := w.titles(c.caller, f) != ""; got != c.sees {
						t.Errorf("%s: listed by %q = %v, want %v", who, text, got, c.sees)
					}
				}
			}
		})
	}
}

// A newer draft must not show through to readers by any path.
func TestDraftStaysPrivate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.publish(w.create("Printer help", "turn it off and on", kb.Requesters))
	up, err := w.svc.AddFile(ctx, w.editor, a.ID, "old.txt", strings.NewReader("old"))
	if err != nil {
		t.Fatal(err)
	}
	a = w.publish(w.save(a, "Printer help", "turn it off and on", up.ID))
	secret, err := w.svc.AddFile(ctx, w.editor, a.ID, "secret.txt", strings.NewReader("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	a = w.save(a, "Zebra merger", "hunter2 pelican", up.ID, secret.ID)

	got, err := w.svc.Get(ctx, w.requester, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Latest != nil || got.Published.Title != "Printer help" || got.Published.Number != 2 || len(got.Published.Files) != 1 {
		t.Errorf("requester sees %+v", got)
	}
	if got := w.titles(w.requester, kb.Filter{}); got != "Printer help" {
		t.Errorf("requester list = %q", got)
	}
	for _, text := range []string{"zebra", "pelican", "hunter2", "zebrra", "-printer"} {
		if got := w.titles(w.requester, kb.Filter{Text: text}); got != "" {
			t.Errorf("requester search %q = %q", text, got)
		}
	}
	for _, text := range []string{"zebra", "pelican", "printer"} {
		if got := w.titles(w.editor, kb.Filter{Text: text}); got != "Zebra merger" {
			t.Errorf("editor search %q = %q", text, got)
		}
	}
	if _, err := w.svc.History(ctx, w.requester, a.ID); !errors.Is(err, kb.ErrForbidden) {
		t.Errorf("history: %v", err)
	}
	if _, err := w.svc.Revision(ctx, w.auditor, a.ID, 3); !errors.Is(err, kb.ErrForbidden) {
		t.Errorf("revision: %v", err)
	}

	open := func(c kb.Caller, file uuid.UUID) (string, error) {
		_, r, err := w.svc.OpenFile(ctx, c, a.ID, file)
		if err != nil {
			return "", err
		}
		defer r.Close()
		b, err := io.ReadAll(r)
		return string(b), err
	}
	if s, err := open(w.requester, up.ID); err != nil || s != "old" {
		t.Errorf("published file: %q, %v", s, err)
	}
	if _, err := open(w.requester, secret.ID); !errors.Is(err, kb.ErrNotFound) {
		t.Errorf("draft file: %v", err)
	}
	if s, err := open(w.editor, secret.ID); err != nil || s != "hunter2" {
		t.Errorf("editor draft file: %q, %v", s, err)
	}
	if _, err := open(w.outsider, up.ID); !errors.Is(err, kb.ErrNotFound) {
		t.Errorf("outsider file: %v", err)
	}
}

func TestPermissionsOnChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.publish(w.create("Wifi", "x", kb.Internal))
	save := func(c kb.Caller) error {
		_, err := w.svc.Save(ctx, c, a.ID, a.Latest.Number, kb.Draft{Title: "Wifi", Body: "y"})
		return err
	}
	none := uuid.NullUUID{}
	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"auditor creates": {func() error { _, err := w.svc.Create(ctx, w.auditor, kb.NewArticle{Title: "a"}); return err }(), kb.ErrForbidden},
		"auditor saves":   {save(w.auditor), kb.ErrForbidden},
		"editor publishes": {func() error {
			_, err := w.svc.Publish(ctx, w.editor, w.actor, a.ID, 1)
			return err
		}(), kb.ErrForbidden},
		"editor unpublishes":                {w.svc.Unpublish(ctx, w.editor, w.actor, a.ID), kb.ErrForbidden},
		"editor archives":                   {w.svc.SetArchived(ctx, w.editor, w.actor, a.ID, true), kb.ErrForbidden},
		"editor widens a published article": {w.svc.SetMeta(ctx, w.editor, w.actor, a.ID, kb.Requesters, none), kb.ErrForbidden},
		"outsider saves":                    {save(w.outsider), kb.ErrNotFound},
		"outsider publishes": {func() error {
			_, err := w.svc.Publish(ctx, w.outsider, w.actor, a.ID, 1)
			return err
		}(), kb.ErrNotFound},
		"outsider archives": {w.svc.SetArchived(ctx, w.outsider, w.actor, a.ID, true), kb.ErrNotFound},
		"outsider adds a file": {func() error {
			_, err := w.svc.AddFile(ctx, w.outsider, a.ID, "a.txt", strings.NewReader("a"))
			return err
		}(), kb.ErrNotFound},
	} {
		if !errors.Is(tc.err, tc.want) {
			t.Errorf("%s: %v, want %v", name, tc.err, tc.want)
		}
	}
}

func TestRevisionsRestoreAndConflicts(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.create("Backups", "one", "")
	if a.Visibility != kb.Internal || a.Slug != "" || a.Published != nil {
		t.Fatalf("created %+v", a)
	}
	file, err := w.svc.AddFile(ctx, w.editor, a.ID, "plan.txt", strings.NewReader("p"))
	if err != nil {
		t.Fatal(err)
	}
	v2 := w.save(a, "Backups v2", "two", file.ID, file.ID)
	if _, err := w.svc.Save(ctx, w.editor, a.ID, 1, kb.Draft{Title: "stale"}); !errors.Is(err, kb.ErrConflict) {
		t.Errorf("stale save: %v", err)
	}
	if _, err := w.svc.Publish(ctx, w.publisher, w.actor, a.ID, 1); !errors.Is(err, kb.ErrConflict) {
		t.Errorf("publishing an old revision: %v", err)
	}
	v3 := w.save(v2, "Backups v3", "three")
	restored, err := w.svc.Restore(ctx, w.editor, a.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	r := restored.Latest
	if r.Number != v3.Latest.Number+1 || r.Title != "Backups v2" || r.Body != "two" || len(r.Files) != 1 {
		t.Errorf("restored = %+v", r)
	}
	history, err := w.svc.History(ctx, w.editor, a.ID)
	if err != nil || len(history) != 4 || history[0].Number != 4 {
		t.Errorf("history = %+v, %v", history, err)
	}
	if _, err := w.db.ExecContext(ctx, `UPDATE kb_revisions SET body_md = 'x'`); store.ConstraintOf(err) != store.Trigger {
		t.Errorf("revisions can be changed: %v", err)
	}
}

// The link comes from the first published title, never a draft's, and
// doesn't change after that.
func TestSlugComesFromThePublishedTitle(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.create("Layoffs 2027", "", kb.Requesters)
	a = w.publish(w.save(a, "Leaving the company", ""))
	if a.Slug != "leaving-the-company" {
		t.Fatalf("slug = %q", a.Slug)
	}
	if err := w.svc.Unpublish(ctx, w.publisher, w.actor, a.ID); err != nil {
		t.Fatal(err)
	}
	if a = w.publish(w.save(a, "Offboarding", "")); a.Slug != "leaving-the-company" {
		t.Errorf("slug changed to %q", a.Slug)
	}
	if got := w.publish(w.create("Leaving the company", "", "")).Slug; got != "leaving-the-company-2" {
		t.Errorf("second slug = %q", got)
	}
}

func TestCategoryChangeKeepsVisibility(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.publish(w.create("VPN", "", kb.Requesters))
	if err := w.svc.SetMeta(ctx, w.publisher, w.actor, a.ID, kb.Internal, uuid.NullUUID{}); err != nil {
		t.Fatal(err)
	}
	category := uuid.NullUUID{UUID: w.category, Valid: true}
	if err := w.svc.SetMeta(ctx, w.editor, w.actor, a.ID, "", category); err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.Get(ctx, w.editor, a.ID)
	if err != nil || got.Visibility != kb.Internal || got.CategoryID != category {
		t.Errorf("visibility %q, category %v, %v", got.Visibility, got.CategoryID, err)
	}
}

func TestSlugNeverShadowsTheNewPage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if got := w.publish(w.create("New", "", "")).Slug; got != "new-2" {
		t.Errorf("slug = %q", got)
	}
}

// A file belongs to one article: no revision of another may list it.
func TestFilesStayWithTheirArticle(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	private := w.create("Private", "", kb.Internal)
	file, err := w.svc.AddFile(ctx, w.editor, private.ID, "keys.txt", strings.NewReader("k"))
	if err != nil {
		t.Fatal(err)
	}
	public := w.create("Public", "", kb.Requesters)
	_, err = w.svc.Save(ctx, w.editor, public.ID, 1, kb.Draft{Title: "Public", Files: []uuid.UUID{file.ID}})
	var fields validate.FieldErrors
	if !errors.As(err, &fields) {
		t.Errorf("save: %v", err)
	}
	w.publish(public)
	if _, _, err := w.svc.OpenFile(ctx, w.requester, public.ID, file.ID); !errors.Is(err, kb.ErrNotFound) {
		t.Errorf("open through another article: %v", err)
	}
	if _, err := w.svc.AddFile(ctx, w.editor, public.ID, "a.html", strings.NewReader("<html>")); !errors.Is(err, attachments.ErrTypeNotAllowed) {
		t.Errorf("html upload: %v", err)
	}
}

func TestPublishingIsAudited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.publish(w.create("Wifi", "x", kb.Internal))
	if err := w.svc.SetMeta(ctx, w.publisher, w.actor, a.ID, kb.Requesters, uuid.NullUUID{UUID: w.category, Valid: true}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second of each changes nothing
		if err := w.svc.Unpublish(ctx, w.publisher, w.actor, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, archived := range []bool{true, true, false} {
		if err := w.svc.SetArchived(ctx, w.publisher, w.actor, a.ID, archived); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := w.db.QueryContext(ctx, `SELECT action FROM audit_log WHERE target_id = ? ORDER BY id`, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	want := "kb.published,kb.visibility_changed,kb.unpublished,kb.archived,kb.unarchived"
	if strings.Join(got, ",") != want {
		t.Errorf("audit = %v", got)
	}
}

func TestCategoryMustBelongToTheDepartment(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cat := uuid.NullUUID{UUID: w.category, Valid: true}
	a, err := w.svc.Create(ctx, w.editor, kb.NewArticle{Title: "a", CategoryID: cat})
	if err != nil || a.CategoryName != "Network" {
		t.Fatalf("create = %+v, %v", a, err)
	}
	var fields validate.FieldErrors
	if _, err := w.svc.Create(ctx, w.outsider, kb.NewArticle{Title: "a", CategoryID: cat}); !errors.As(err, &fields) {
		t.Errorf("another department's category: %v", err)
	}
}

func TestListOrderSearchAndPaging(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.create("delta", "the router reboots", kb.Internal)
	w.create("Alpha", "nothing", kb.Internal)
	w.create("charlie router", "nothing", kb.Internal)
	w.create("Bravo", "nothing", kb.Internal)

	var got []string
	f := kb.Filter{Page: page.Request{Limit: 3}}
	for {
		items, next, err := w.svc.List(ctx, w.editor, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range items {
			got = append(got, i.Title)
		}
		if next == "" {
			break
		}
		f.Page.Cursor = next
	}
	if s := strings.Join(got, ","); s != "Alpha,Bravo,charlie router,delta" {
		t.Errorf("paged = %s", s)
	}
	for text, want := range map[string]string{
		"router":  "charlie router,delta", // title matches rank first
		"routr":   "charlie router",       // a typo, in titles only
		`"`:       "",
		"the and": "",
	} {
		if got := w.titles(w.editor, kb.Filter{Text: text}); got != want {
			t.Errorf("search %q = %q, want %q", text, got, want)
		}
	}
}
