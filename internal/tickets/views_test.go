// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

func TestSavedViews(t *testing.T) {
	t.Parallel()
	sw := newSearchWorld(t)
	ctx := context.Background()
	boss := sw.as(sw.user("boss", sw.it, rbac.RoleDepartmentAdmin), sw.it)
	tech, tech2, req := sw.as(sw.tech, sw.it), sw.as(sw.tech2, sw.it), sw.as(sw.req, sw.it)

	mine, err := sw.svc.CreateView(ctx, tech, " My queue ", "assignee:me is:open", false)
	if err != nil || mine.Name != "My queue" || mine.Shared || !mine.Mine {
		t.Fatalf("personal view = %+v, %v", mine, err)
	}
	if _, err := sw.svc.CreateView(ctx, tech, "Team", "is:open", true); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("technician created a shared view: %v", err)
	}
	shared, err := sw.svc.CreateView(ctx, boss, "Unassigned", "assignee:none is:open sort:priority", true)
	if err != nil || !shared.Shared {
		t.Fatalf("shared view = %+v, %v", shared, err)
	}

	t.Run("who sees what", func(t *testing.T) {
		names := func(c tickets.Caller) map[string]bool {
			vs, err := sw.svc.Views(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]bool{}
			for _, v := range vs {
				out[v.Name] = v.Mine
			}
			return out
		}
		if got := names(tech); len(got) != 2 || !got["My queue"] || got["Unassigned"] {
			t.Errorf("tech sees %v (Mine flags)", got)
		}
		if got := names(tech2); len(got) != 1 || got["Unassigned"] {
			t.Errorf("tech2 sees %v", got)
		}
		if got := names(boss); !got["Unassigned"] {
			t.Errorf("boss can't edit the shared view: %v", got)
		}
		if _, err := sw.svc.View(ctx, tech2, mine.ID); !errors.Is(err, tickets.ErrNotFound) {
			t.Errorf("tech2 opened tech's personal view: %v", err)
		}
		other := sw.as(sw.facTech, sw.fac)
		if _, err := sw.svc.View(ctx, other, shared.ID); !errors.Is(err, tickets.ErrNotFound) {
			t.Errorf("view visible from another department: %v", err)
		}
	})

	t.Run("editing rules", func(t *testing.T) {
		if _, err := sw.svc.UpdateView(ctx, tech, shared.ID, ptr("Mine now"), nil); !errors.Is(err, tickets.ErrForbidden) {
			t.Errorf("tech edited the shared view: %v", err)
		}
		if err := sw.svc.DeleteView(ctx, tech, shared.ID); !errors.Is(err, tickets.ErrForbidden) {
			t.Errorf("tech deleted the shared view: %v", err)
		}
		if _, err := sw.svc.UpdateView(ctx, tech2, mine.ID, ptr("x"), nil); !errors.Is(err, tickets.ErrNotFound) {
			t.Errorf("tech2 edited tech's view: %v", err)
		}
		got, err := sw.svc.UpdateView(ctx, tech, mine.ID, nil, ptr("assignee:me"))
		if err != nil || got.Query != "assignee:me" || got.Name != "My queue" {
			t.Errorf("update = %+v, %v", got, err)
		}
	})

	t.Run("validation", func(t *testing.T) {
		cases := []struct {
			field, name, query string
		}{
			{"query", "Broken", "status:bogus"},
			{"name", " ", "is:open"},
			{"name", "my QUEUE", "is:open"}, // clashes with tech's own view, ignoring case
		}
		for _, c := range cases {
			_, err := sw.svc.CreateView(ctx, tech, c.name, c.query, false)
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe[c.field] == "" {
				t.Errorf("%q/%q: err = %v, want field error on %s", c.name, c.query, err, c.field)
			}
		}
		if _, err := sw.svc.CreateView(ctx, tech2, "My queue", "assignee:me", false); err != nil {
			t.Errorf("same name for another user: %v", err)
		}
	})

	t.Run("a shared view never widens access", func(t *testing.T) {
		v, err := sw.svc.CreateView(ctx, boss, "Req2's tickets", "requester:req2", true)
		if err != nil {
			t.Fatal(err)
		}
		got, err := sw.svc.View(ctx, req, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		if found := sw.find(t, req, got.Query); len(found) != 0 {
			t.Errorf("requester ran a shared view and saw %v", found)
		}
		if found := sw.find(t, tech, got.Query); len(found) != 2 {
			t.Errorf("technician running the same view saw %v", found)
		}
	})

	t.Run("delete", func(t *testing.T) {
		if err := sw.svc.DeleteView(ctx, tech, mine.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := sw.svc.View(ctx, tech, mine.ID); !errors.Is(err, tickets.ErrNotFound) {
			t.Errorf("still there: %v", err)
		}
		if err := sw.svc.DeleteView(ctx, tech, uuid.Must(uuid.NewV7())); !errors.Is(err, tickets.ErrNotFound) {
			t.Errorf("unknown: %v", err)
		}
	})
}
