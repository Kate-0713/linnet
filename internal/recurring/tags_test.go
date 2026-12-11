// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package recurring_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/tickets"
)

func (w *world) tag(dept uuid.UUID, name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO tags (id, department_id, name) VALUES (?1, ?2, ?3)`, id, dept, name)
	return id
}

func TestTemplateTags(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	backup, servers, old := w.tag(w.it, "backup"), w.tag(w.it, "servers"), w.tag(w.it, "old")
	facTag := w.tag(w.fac, "boiler")
	w.exec(`UPDATE tags SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?`, old)

	tpl := w.template("Backups", recurring.TemplatePatch{Tags: &[]uuid.UUID{servers, backup, backup}})
	if len(tpl.TagIDs) != 2 {
		t.Fatalf("tags = %v", tpl.TagIDs)
	}

	t.Run("staff-only", func(t *testing.T) {
		got, err := w.svc.GetTemplate(ctx, w.it, tpl.ID, false)
		if err != nil || got.TagIDs != nil {
			t.Errorf("GetTemplate without tag access = %v, %v", got.TagIDs, err)
		}
		list, _ := w.svc.Templates(ctx, w.it, false)
		if len(list) != 1 || list[0].TagIDs != nil {
			t.Errorf("Templates without tag access = %+v", list)
		}
		if _, err := w.svc.UpdateTemplate(ctx, w.actor, w.it, tpl.ID, recurring.TemplatePatch{Tags: &[]uuid.UUID{}}, false); !errors.Is(err, recurring.ErrForbidden) {
			t.Errorf("set tags without access: %v", err)
		}
		if _, err := w.svc.CreateTemplate(ctx, w.actor, w.it, recurring.TemplatePatch{Name: ptr("x"), Title: ptr("x"), Tags: &[]uuid.UUID{backup}}, false); !errors.Is(err, recurring.ErrForbidden) {
			t.Errorf("create with tags without access: %v", err)
		}
		// Other changes don't touch tags.
		upd, err := w.svc.UpdateTemplate(ctx, w.actor, w.it, tpl.ID, recurring.TemplatePatch{Title: ptr("Check the backups")}, false)
		if err != nil || upd.TagIDs != nil {
			t.Fatalf("update = %v, %v", upd.TagIDs, err)
		}
		if got, _ := w.svc.GetTemplate(ctx, w.it, tpl.ID, true); len(got.TagIDs) != 2 {
			t.Errorf("tags after an unrelated update = %v", got.TagIDs)
		}
	})

	t.Run("rejects", func(t *testing.T) {
		for name, ids := range map[string][]uuid.UUID{
			"archived":                 {old},
			"another department's tag": {facTag},
			"unknown":                  {uuid.Must(uuid.NewV7())},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := w.svc.UpdateTemplate(ctx, w.actor, w.it, tpl.ID, recurring.TemplatePatch{Tags: &ids}, true)
				fieldErr(t, err, "tag_ids")
			})
		}
	})

	t.Run("recurring tickets start with the tags", func(t *testing.T) {
		s := w.schedule(tpl.ID, "FREQ=DAILY", "2026-12-01T09:00", nil)
		w.clock.Set(at("2026-12-08T09:00"))
		w.run(recurring.RunResult{Created: 1})
		got := w.raised(s.ID)
		if len(got) != 1 {
			t.Fatalf("raised %d", len(got))
		}
		var names []string
		for _, g := range got[0].Tags {
			names = append(names, g.Name)
		}
		if !slices.Equal(names, []string{"backup", "servers"}) {
			t.Errorf("tags = %v", names)
		}
		// The created event is public and says nothing about tags.
		if ev := w.createdEvent(got[0].Number); ev["dropped"] != nil {
			t.Errorf("created event = %v", ev)
		}
		var vis string
		if err := w.pool.QueryRowContext(ctx, `SELECT visibility FROM ticket_events WHERE ticket_id = ? AND type = 'tags_changed'`, got[0].ID).Scan(&vis); err != nil || vis != "internal" {
			t.Errorf("tags_changed visibility = %q, %v", vis, err)
		}
		// Outbox: the public ticket.created carries no tags; an internal
		// ticket.updated does.
		var out string
		if err := w.pool.QueryRowContext(ctx, `SELECT group_concat(type || ':' || visibility || ':' || (payload->'$.data.ticket.tags' IS NOT NULL), ' ' ORDER BY id)
			FROM outbox_events WHERE payload->>'$.data.ticket.id' = ?`, got[0].ID.String()).Scan(&out); err != nil {
			t.Fatal(err)
		}
		if out != "ticket.created:public:0 ticket.updated:internal:1" {
			t.Errorf("outbox = %q", out)
		}

		// A tag archived since is dropped, not a failed run.
		w.exec(`UPDATE tags SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?`, servers)
		w.clock.Set(at("2026-12-09T09:00"))
		w.run(recurring.RunResult{Created: 1})
		got = w.raised(s.ID)
		if tg := got[1].Tags; len(tg) != 1 || tg[0].Name != "backup" {
			t.Errorf("tags = %+v", tg)
		}
		evs, err := w.tickets.Events(ctx, tickets.Caller{UserID: w.admin, DepartmentID: w.it, Perms: w.perms(w.admin)}, got[1].Number)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.Type == tickets.EventTagsChanged && e.After["dropped"] != float64(1) {
				t.Errorf("tags_changed after = %v", e.After)
			}
		}
	})
}
