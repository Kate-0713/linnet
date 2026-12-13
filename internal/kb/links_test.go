// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package kb_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/kb"
	"github.com/kate-0713/linnet/internal/rbac"
)

type linkWorld struct {
	*world
	// tech can update tickets and edit articles; asker raised ticket 1,
	// other didn't.
	tech, asker, other kb.Caller
}

func newLinkWorld(t *testing.T) *linkWorld {
	t.Helper()
	w := &linkWorld{world: newWorld(t)}
	asker, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'rory', 'Rory'), (?, 'ola', 'Ola')`, asker, other)
	w.tech = w.editor
	w.tech.Perms = rbac.NewSet(rbac.TicketRead, rbac.TicketUpdate, rbac.KBReadInternal, rbac.KBWrite, rbac.KBPublish)
	w.asker = kb.Caller{UserID: asker, DepartmentID: w.tech.DepartmentID, Perms: rbac.NewSet(rbac.TicketCreate, rbac.TicketReadOwn, rbac.TicketReplyOwn)}
	w.other = kb.Caller{UserID: other, DepartmentID: w.tech.DepartmentID, Perms: rbac.NewSet(rbac.TicketCreate, rbac.TicketReadOwn, rbac.TicketReplyOwn)}
	w.exec(`INSERT INTO tickets (id, department_id, number, title, requester_id, priority) VALUES (?, ?, 1, 'VPN', ?, 3)`,
		uuid.Must(uuid.NewV7()), w.tech.DepartmentID, asker)
	return w
}

func (w *linkWorld) link(a kb.Article) {
	w.t.Helper()
	if err := w.svc.Link(ctx, w.tech, w.actor, 1, a.ID); err != nil {
		w.t.Fatal(err)
	}
}

func (w *linkWorld) titles(c kb.Caller) []string {
	w.t.Helper()
	links, err := w.svc.TicketLinks(ctx, c, 1)
	if err != nil {
		w.t.Fatal(err)
	}
	out := []string{}
	for _, l := range links {
		out = append(out, l.Title)
	}
	slices.Sort(out)
	return out
}

func TestLinksShowOnlyWhatTheCallerMayOpen(t *testing.T) {
	t.Parallel()
	w := newLinkWorld(t)
	public := w.publish(w.create("Public", "", kb.Requesters))
	public = w.save(public, "Public, unpublished rename", "")
	internal := w.publish(w.create("Secret", "", kb.Internal))
	draft := w.create("Draft", "", kb.Requesters)
	gone := w.publish(w.create("Gone", "", kb.Requesters))
	for _, a := range []kb.Article{public, internal, draft, gone} {
		w.link(a)
		w.link(a) // again does nothing
	}
	if err := w.svc.SetArchived(ctx, w.publisher, w.actor, gone.ID, true); err != nil {
		t.Fatal(err)
	}

	reader := w.tech
	reader.Perms = rbac.NewSet(rbac.TicketRead, rbac.KBReadInternal)
	for name, tc := range map[string]struct {
		c    kb.Caller
		want []string
	}{
		"editor":    {w.tech, []string{"Draft", "Gone", "Public, unpublished rename", "Secret"}},
		"reader":    {reader, []string{"Public", "Secret"}},
		"requester": {w.asker, []string{"Public"}},
	} {
		if got := w.titles(tc.c); !slices.Equal(got, tc.want) {
			t.Errorf("%s sees %q, want %q", name, got, tc.want)
		}
	}
	if _, err := w.svc.TicketLinks(ctx, w.other, 1); !errors.Is(err, kb.ErrNotFound) {
		t.Errorf("someone else's ticket: %v", err)
	}
	// As for an API token scoped only for the KB, even on your own ticket.
	kbOnly := w.asker
	kbOnly.Perms = rbac.NewSet(rbac.KBReadInternal)
	if _, err := w.svc.TicketLinks(ctx, kbOnly, 1); !errors.Is(err, kb.ErrNotFound) {
		t.Errorf("no ticket permission: %v", err)
	}
}

func TestLinkPermissions(t *testing.T) {
	t.Parallel()
	w := newLinkWorld(t)
	a := w.publish(w.create("Public", "", kb.Requesters))
	noKB := w.tech
	noKB.Perms = rbac.NewSet(rbac.TicketRead, rbac.TicketUpdate)
	hidden := w.create("Draft", "", kb.Internal)
	hr := w.outsider
	hr.Perms = rbac.NewSet(rbac.TicketRead, rbac.TicketUpdate, rbac.KBReadInternal, rbac.KBWrite)

	for name, tc := range map[string]struct {
		c       kb.Caller
		article uuid.UUID
		want    error
	}{
		"requester":                   {w.asker, a.ID, kb.ErrForbidden},
		"not their ticket":            {w.other, a.ID, kb.ErrNotFound},
		"another department":          {hr, a.ID, kb.ErrNotFound},
		"an article they can't see":   {noKB, hidden.ID, kb.ErrNotFound},
		"an article that isn't there": {w.tech, uuid.Must(uuid.NewV7()), kb.ErrNotFound},
	} {
		if err := w.svc.Link(ctx, tc.c, w.actor, 1, tc.article); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}

	if err := w.svc.Unlink(ctx, w.tech, w.actor, 1, a.ID); !errors.Is(err, kb.ErrNotFound) {
		t.Errorf("unlink what isn't linked: %v", err)
	}
	w.link(a)
	if err := w.svc.Unlink(ctx, w.asker, w.actor, 1, a.ID); !errors.Is(err, kb.ErrForbidden) {
		t.Errorf("requester unlinks: %v", err)
	}
	w.exec(`UPDATE tickets SET status = 'closed', resolved_at = created_at, closed_at = created_at`)
	if err := w.svc.Unlink(ctx, w.tech, w.actor, 1, a.ID); !errors.Is(err, kb.ErrTicketClosed) {
		t.Errorf("closed ticket: %v", err)
	}
}

func TestLinksStayInTheDepartment(t *testing.T) {
	t.Parallel()
	w := newLinkWorld(t)
	a := w.create("IT article", "", "")
	// Even a bug in the service couldn't link across departments.
	_, err := w.db.ExecContext(ctx, `INSERT INTO ticket_kb_links (ticket_id, article_id, department_id, created_by)
		SELECT id, ?, department_id, requester_id FROM tickets`, uuid.Must(uuid.NewV7()))
	if err == nil {
		t.Error("linked an unknown article")
	}
	_, err = w.db.ExecContext(ctx, `INSERT INTO ticket_kb_links (ticket_id, article_id, department_id, created_by)
		SELECT id, ?, ?, requester_id FROM tickets`, a.ID, w.outsider.DepartmentID)
	if err == nil {
		t.Error("linked across departments")
	}
}

func TestTicketHasALinkLimit(t *testing.T) {
	t.Parallel()
	w := newLinkWorld(t)
	for i := range kb.MaxLinksPerTicket {
		w.link(w.create(fmt.Sprintf("Article %d", i), "", ""))
	}
	if err := w.svc.Link(ctx, w.tech, w.actor, 1, w.create("One more", "", "").ID); err == nil {
		t.Error("want an error")
	}
	if n := len(w.titles(w.tech)); n != kb.MaxLinksPerTicket {
		t.Errorf("%d links", n)
	}
}

func TestSuggestions(t *testing.T) {
	t.Parallel()
	w := newLinkWorld(t)
	vpn := w.publish(w.create("Connecting to the VPN", "Open the client.", kb.Requesters))
	w.publish(w.create("Printing", "The VPN isn't needed to print.", kb.Requesters))
	w.publish(w.create("VPN server keys", "", kb.Internal))
	w.create("VPN draft", "", kb.Requesters)
	old := w.publish(w.create("Old VPN", "", kb.Requesters))
	if err := w.svc.SetArchived(ctx, w.publisher, w.actor, old.ID, true); err != nil {
		t.Fatal(err)
	}
	w.save(vpn, "Unpublished printer wording", "toner")

	for text, want := range map[string][]string{
		"My VPN won't connect":     {"Connecting to the VPN", "Printing"},
		"toner":                    {},
		"I can't do this":          {},
		`VPN" OR title : * NEAR (`: {"Connecting to the VPN", "Printing"},
		"":                         {},
	} {
		for who, c := range map[string]kb.Caller{"requester": w.asker, "editor": w.tech} {
			got, err := w.svc.Suggest(ctx, c, text)
			titles := []string{}
			for _, s := range got {
				titles = append(titles, s.Title)
			}
			if err != nil || !slices.Equal(titles, want) {
				t.Errorf("%s %q: %q, %v, want %q", who, text, titles, err, want)
			}
		}
	}
	got, err := w.svc.Suggest(ctx, w.outsider, "VPN")
	if err != nil || len(got) != 0 {
		t.Errorf("another department: %v, %v", got, err)
	}
}
