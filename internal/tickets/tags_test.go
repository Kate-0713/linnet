// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

func (w *world) tag(dept uuid.UUID, name string, archived bool) uuid.UUID {
	w.t.Helper()
	id := uuid.Must(uuid.NewV7())
	var at *time.Time
	if archived {
		now := w.clock.Now()
		at = &now
	}
	w.exec(`INSERT INTO tags (id, department_id, name, colour, archived_at) VALUES (?1, ?2, ?3, 'blue', ?4)`, id, dept, name, at)
	return id
}

func tagNames(ts []tickets.TagRef) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

func (w *world) setTags(c tickets.Caller, number int64, ids ...uuid.UUID) (tickets.Ticket, error) {
	return w.svc.Update(context.Background(), c, number, tickets.Patch{Tags: &ids})
}

func TestTicketTags(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech, req := w.as(w.tech, w.it), w.as(w.req, w.it)
	vip, vpn, old := w.tag(w.it, "VIP", false), w.tag(w.it, "vpn", false), w.tag(w.it, "legacy", true)
	facTag := w.tag(w.fac, "boiler", false)
	tk := w.create(req, "VPN drops")

	t.Run("staff set tags", func(t *testing.T) {
		got, err := w.setTags(tech, tk.Number, vpn, vip, vpn) // duplicates are fine
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(tagNames(got.Tags), []string{"VIP", "vpn"}) {
			t.Errorf("tags = %v", tagNames(got.Tags))
		}
		got, _ = w.svc.Get(ctx, tech, tk.Number)
		if !slices.Equal(tagNames(got.Tags), []string{"VIP", "vpn"}) {
			t.Errorf("Get tags = %v", tagNames(got.Tags))
		}
		evs, _ := w.svc.Events(ctx, tech, tk.Number)
		last := evs[len(evs)-1]
		if last.Type != tickets.EventTagsChanged || last.Visibility != tickets.Internal {
			t.Fatalf("last event = %+v", last)
		}
		raw, _ := json.Marshal(last.After)
		if !strings.Contains(string(raw), `"name":"VIP"`) {
			t.Errorf("event after = %s", raw)
		}
	})

	t.Run("setting the same tags records nothing", func(t *testing.T) {
		before, _ := w.svc.Events(ctx, tech, tk.Number)
		if _, err := w.setTags(tech, tk.Number, vip, vpn); err != nil {
			t.Fatal(err)
		}
		if after, _ := w.svc.Events(ctx, tech, tk.Number); len(after) != len(before) {
			t.Errorf("%d events, want %d", len(after), len(before))
		}
	})

	t.Run("replaces the set", func(t *testing.T) {
		got, err := w.setTags(tech, tk.Number, vpn)
		if err != nil || !slices.Equal(tagNames(got.Tags), []string{"vpn"}) {
			t.Errorf("tags = %v, %v", tagNames(got.Tags), err)
		}
		got, err = w.setTags(tech, tk.Number)
		if err != nil || got.Tags == nil || len(got.Tags) != 0 {
			t.Errorf("cleared: tags = %#v, %v", got.Tags, err)
		}
	})

	t.Run("requesters never see tags", func(t *testing.T) {
		if _, err := w.setTags(tech, tk.Number, vip); err != nil {
			t.Fatal(err)
		}
		if got, _ := w.svc.Get(ctx, req, tk.Number); got.Tags != nil {
			t.Errorf("Get gave a requester tags %v", got.Tags)
		}
		list, _, err := w.svc.List(ctx, req, tickets.Filter{Limit: 50})
		if err != nil || len(list) != 1 || list[0].Tags != nil {
			t.Errorf("List gave a requester tags: %+v, %v", list, err)
		}
		_, out, err := w.svc.AddMessage(ctx, req, tk.Number, tickets.MessageInput{Body: "any news?"})
		if err != nil || out.Tags != nil {
			t.Errorf("AddMessage gave a requester tags %v, %v", out.Tags, err)
		}
		evs, _ := w.svc.Events(ctx, req, tk.Number)
		if slices.Contains(eventTypes(evs), tickets.EventTagsChanged) {
			t.Error("requester sees tag changes in the history")
		}
		if _, err := w.setTags(req, tk.Number); !errors.Is(err, tickets.ErrForbidden) {
			t.Errorf("requester set tags: %v", err)
		}
		_, _, err = w.svc.List(ctx, req, tickets.Filter{Tags: [][]string{{"VIP"}}})
		var fe validate.FieldErrors
		if !errors.As(err, &fe) {
			t.Errorf("requester filtered by tag: %v", err)
		}
		if _, _, err := w.svc.List(ctx, req, tickets.Filter{NoTags: true}); !errors.As(err, &fe) {
			t.Errorf("requester filtered by tag:none: %v", err)
		}
	})

	t.Run("auditors see tags but can't change them", func(t *testing.T) {
		aud := w.as(w.auditor, w.it)
		got, err := w.svc.Get(ctx, aud, tk.Number)
		if err != nil || !slices.Equal(tagNames(got.Tags), []string{"VIP"}) {
			t.Errorf("auditor tags = %v, %v", tagNames(got.Tags), err)
		}
		if _, err := w.setTags(aud, tk.Number); !errors.Is(err, tickets.ErrForbidden) {
			t.Errorf("auditor set tags: %v", err)
		}
	})

	t.Run("archived tags stay but can't be added", func(t *testing.T) {
		other := w.create(tech, "old box")
		if _, err := w.setTags(tech, other.Number, old); err == nil {
			t.Fatal("added an archived tag")
		}
		// One that was put on before it was archived stays put.
		w.exec(`INSERT INTO ticket_tags (ticket_id, department_id, tag_id) VALUES (?1, ?2, ?3)`, other.ID, w.it, old)
		got, err := w.setTags(tech, other.Number, old, vpn)
		if err != nil || !slices.Equal(tagNames(got.Tags), []string{"legacy", "vpn"}) || !got.Tags[0].Archived {
			t.Errorf("tags = %+v, %v", got.Tags, err)
		}
	})

	t.Run("rejects", func(t *testing.T) {
		many := make([]uuid.UUID, tickets.MaxTagsPerTicket+1)
		for i := range many {
			many[i] = w.tag(w.it, "t"+uuid.NewString()[:8], false)
		}
		for name, ids := range map[string][]uuid.UUID{
			"another department's tag": {facTag},
			"an unknown tag":           {uuid.Must(uuid.NewV7())},
			"too many":                 many,
		} {
			_, err := w.setTags(tech, tk.Number, ids...)
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe["tag_ids"] == "" {
				t.Errorf("%s: err = %v", name, err)
			}
		}
		if got, _ := w.svc.Get(ctx, tech, tk.Number); !slices.Equal(tagNames(got.Tags), []string{"VIP"}) {
			t.Errorf("a rejected change left tags %v", tagNames(got.Tags))
		}
	})
}

func TestTagFilter(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech := w.as(w.tech, w.it)
	vpn, urgent, hold := w.tag(w.it, "VPN", false), w.tag(w.it, "urgent", false), w.tag(w.it, "On Hold", false)
	facVPN := w.tag(w.fac, "vpn", false) // same name elsewhere: must not matter

	a, b, c := w.create(tech, "a"), w.create(tech, "b"), w.create(tech, "c")
	w.create(tech, "d")
	for _, x := range []struct {
		t    tickets.Ticket
		tags []uuid.UUID
	}{{a, []uuid.UUID{vpn}}, {b, []uuid.UUID{vpn, urgent}}, {c, []uuid.UUID{hold}}} {
		if _, err := w.setTags(tech, x.t.Number, x.tags...); err != nil {
			t.Fatal(err)
		}
	}
	// A same-named tag on a Facilities ticket must not leak into IT results.
	fac := w.as(w.facTech, w.fac)
	facTk := w.create(fac, "boiler")
	if _, err := w.setTags(fac, facTk.Number, facVPN); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"tag:vpn", []string{"b", "a"}},
		{"tag:VPN,urgent", []string{"b", "a"}},
		{"tag:vpn tag:urgent", []string{"b"}},
		{`tag:"on hold"`, []string{"c"}},
		{"tag:none", []string{"d"}},
		{"tag:nope", nil},
		{"tag:vpn d", nil}, // with text
	} {
		f, err := tickets.ParseQuery(tc.q, w.tech)
		if err != nil {
			t.Fatalf("%s: %v", tc.q, err)
		}
		f.Limit = 50
		got, _, err := w.svc.List(ctx, tech, f)
		if err != nil {
			t.Fatalf("%s: %v", tc.q, err)
		}
		var titles []string
		for _, x := range got {
			titles = append(titles, x.Title)
			if x.Tags == nil {
				t.Errorf("%s: %s has no tags loaded", tc.q, x.Key)
			}
		}
		if !slices.Equal(titles, tc.want) {
			t.Errorf("%s = %v, want %v", tc.q, titles, tc.want)
		}
	}
}

func TestCreateWithTags(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech, req := w.as(w.tech, w.it), w.as(w.req, w.it)
	vip, vpn, old := w.tag(w.it, "VIP", false), w.tag(w.it, "vpn", false), w.tag(w.it, "legacy", true)
	facTag := w.tag(w.fac, "boiler", false)

	mark := w.lastOutboxID()
	tk, err := w.svc.Create(ctx, tech, tickets.CreateInput{Title: "Walk-up: VPN", Requester: &w.req, Tags: []uuid.UUID{vpn, vip, vpn}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tagNames(tk.Tags), []string{"VIP", "vpn"}) {
		t.Errorf("tags = %v", tagNames(tk.Tags))
	}
	evs, _ := w.svc.Events(ctx, tech, tk.Number)
	if !slices.Equal(eventTypes(evs), []string{tickets.EventCreated, tickets.EventTagsChanged}) || evs[1].Visibility != tickets.Internal {
		t.Errorf("events = %v", eventTypes(evs))
	}
	// The public ticket.created carries no tags; the internal update does.
	got := w.outbox(mark)
	if len(got) != 2 || got[0].Type != "ticket.created" || got[0].Visibility != "public" || got[0].Payload.Data.Ticket.Tags != nil ||
		got[1].Visibility != "internal" || got[1].Payload.Data.Ticket.Tags == nil {
		t.Errorf("outbox = %+v", got)
	}

	t.Run("the requester sees none of it", func(t *testing.T) {
		got, _ := w.svc.Get(ctx, req, tk.Number)
		if got.Tags != nil {
			t.Errorf("tags = %v", got.Tags)
		}
		evs, _ := w.svc.Events(ctx, req, tk.Number)
		if !slices.Equal(eventTypes(evs), []string{tickets.EventCreated}) {
			t.Errorf("events = %v", eventTypes(evs))
		}
	})

	t.Run("requesters can't tag what they raise", func(t *testing.T) {
		if _, err := w.svc.Create(ctx, req, tickets.CreateInput{Title: "x", Tags: []uuid.UUID{vip}}); !errors.Is(err, tickets.ErrForbidden) {
			t.Errorf("err = %v", err)
		}
		if _, err := w.svc.Create(ctx, req, tickets.CreateInput{Title: "x", Tags: []uuid.UUID{}}); err != nil {
			t.Errorf("no tags: %v", err)
		}
	})

	t.Run("rejects", func(t *testing.T) {
		many := make([]uuid.UUID, tickets.MaxTagsPerTicket+1)
		for i := range many {
			many[i] = w.tag(w.it, "c"+uuid.NewString()[:8], false)
		}
		before, _, _ := w.svc.List(ctx, tech, tickets.Filter{Limit: 200})
		for name, ids := range map[string][]uuid.UUID{
			"archived":                 {old},
			"another department's tag": {facTag},
			"unknown":                  {uuid.Must(uuid.NewV7())},
			"too many":                 many,
		} {
			_, err := w.svc.Create(ctx, tech, tickets.CreateInput{Title: "x", Tags: ids})
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe["tag_ids"] == "" {
				t.Errorf("%s: err = %v", name, err)
			}
		}
		if after, _, _ := w.svc.List(ctx, tech, tickets.Filter{Limit: 200}); len(after) != len(before) {
			t.Errorf("a rejected create made a ticket")
		}
	})
}
