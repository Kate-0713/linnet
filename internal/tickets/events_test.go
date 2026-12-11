// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/tickets"
)

// outboxEvent is an outbox row with its payload decoded.
type outboxEvent struct {
	Type, Visibility string
	Dept             uuid.UUID
	Payload          struct {
		Version    int       `json:"version"`
		ID         uuid.UUID `json:"id"`
		Type       string    `json:"type"`
		Department uuid.UUID `json:"department_id"`
		Visibility string    `json:"visibility"`
		Data       struct {
			Ticket struct {
				ID       uuid.UUID `json:"id"`
				Key      string    `json:"key"`
				Title    string    `json:"title"`
				Status   string    `json:"status"`
				Assignee *struct {
					ID uuid.UUID `json:"id"`
				} `json:"assignee"`
				Description *string `json:"description"` // must be absent
				Tags        *[]struct {
					Name string `json:"name"`
				} `json:"tags"` // internal events only
			} `json:"ticket"`
			Actor *struct {
				ID       uuid.UUID `json:"id"`
				Username string    `json:"username"`
			} `json:"actor"`
			Changes []struct {
				Type   string         `json:"type"`
				Before map[string]any `json:"before"`
				After  map[string]any `json:"after"`
			} `json:"changes"`
			Message *struct {
				ID         uuid.UUID `json:"id"`
				Visibility string    `json:"visibility"`
				BodyMD     string    `json:"body_md"`
			} `json:"message"`
			EventIDs []uuid.UUID `json:"event_ids"`
		} `json:"data"`
	}
}

// outbox returns the outbox events written after `after` (an outbox event
// ID, or uuid.Nil for all), oldest first.
func (w *world) outbox(after uuid.UUID) []outboxEvent {
	w.t.Helper()
	rows, err := w.pool.QueryContext(context.Background(),
		`SELECT type, visibility, department_id, payload FROM outbox_events WHERE id > ? ORDER BY id`, after.String())
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxEvent
	for rows.Next() {
		var e outboxEvent
		var payload string
		if err := rows.Scan(&e.Type, &e.Visibility, &e.Dept, &payload); err != nil {
			w.t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(payload), &e.Payload); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) lastOutboxID() uuid.UUID {
	w.t.Helper()
	var id uuid.NullUUID
	if err := w.pool.QueryRowContext(context.Background(), `SELECT max(id) FROM outbox_events`).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id.UUID
}

func outboxTypes(evs []outboxEvent) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}

func changeTypes(e outboxEvent) []string {
	var out []string
	for _, c := range e.Payload.Data.Changes {
		out = append(out, c.Type)
	}
	return out
}

func TestOutboxEvents(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, tech := w.as(w.req, w.it), w.as(w.tech, w.it)

	var tk tickets.Ticket
	t.Run("created with an assignee", func(t *testing.T) {
		mark := w.lastOutboxID()
		var err error
		tk, err = w.svc.Create(ctx, tech, tickets.CreateInput{Title: "VPN down", Description: "secret-ish detail", Requester: &w.req, Assignee: &w.tech2})
		if err != nil {
			t.Fatal(err)
		}
		got := w.outbox(mark)
		if want := []string{"ticket.created", "ticket.assigned"}; !slices.Equal(outboxTypes(got), want) {
			t.Fatalf("outbox = %v, want %v", outboxTypes(got), want)
		}
		c := got[0]
		p := c.Payload
		if p.Version != 1 || p.Type != "ticket.created" || p.Department != w.it || c.Dept != w.it ||
			p.Visibility != "public" || c.Visibility != "public" || p.ID == uuid.Nil {
			t.Errorf("envelope = %+v", p)
		}
		if p.Data.Ticket.ID != tk.ID || p.Data.Ticket.Key != "IT-1" || p.Data.Ticket.Title != "VPN down" ||
			p.Data.Ticket.Assignee == nil || p.Data.Ticket.Assignee.ID != w.tech2 {
			t.Errorf("ticket snapshot = %+v", p.Data.Ticket)
		}
		if p.Data.Ticket.Description != nil {
			t.Error("snapshot includes the description")
		}
		if p.Data.Actor == nil || p.Data.Actor.ID != w.tech || p.Data.Actor.Username != "tech" {
			t.Errorf("actor = %+v", p.Data.Actor)
		}
		if p.Data.Message != nil {
			t.Error("created event has a message")
		}
		if a := got[1].Payload.Data.Changes; len(a) != 1 || a[0].After["assignee_id"] != w.tech2.String() {
			t.Errorf("assigned changes = %+v", a)
		}
	})

	t.Run("one update with several changes is one ticket.updated", func(t *testing.T) {
		mark := w.lastOutboxID()
		if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{
			Title: ptr("VPN down for everyone"), Urgency: ptr(tickets.LevelHigh), Status: ptr(tickets.StatusWaitingThirdParty),
		}); err != nil {
			t.Fatal(err)
		}
		got := w.outbox(mark)
		if !slices.Equal(outboxTypes(got), []string{"ticket.updated"}) {
			t.Fatalf("outbox = %v", outboxTypes(got))
		}
		want := []string{tickets.EventFieldsChanged, tickets.EventPriorityChanged, tickets.EventStatusChanged}
		if !slices.Equal(changeTypes(got[0]), want) {
			t.Errorf("changes = %v, want %v", changeTypes(got[0]), want)
		}
		// The snapshot is the ticket as written, not as it was.
		if s := got[0].Payload.Data.Ticket; s.Title != "VPN down for everyone" || s.Status != "waiting_third_party" {
			t.Errorf("snapshot = %+v", s)
		}
	})

	t.Run("internal note is an internal event", func(t *testing.T) {
		mark := w.lastOutboxID()
		msg, _, err := w.svc.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "router password is in the vault", Visibility: tickets.Internal})
		if err != nil {
			t.Fatal(err)
		}
		got := w.outbox(mark)
		if len(got) != 1 || got[0].Type != "ticket.message_added" {
			t.Fatalf("outbox = %v", outboxTypes(got))
		}
		e := got[0]
		if e.Visibility != "internal" || e.Payload.Visibility != "internal" {
			t.Errorf("visibility = %s / %s, want internal", e.Visibility, e.Payload.Visibility)
		}
		if m := e.Payload.Data.Message; m == nil || m.ID != msg.ID || m.Visibility != "internal" || m.BodyMD != "router password is in the vault" {
			t.Errorf("message = %+v", m)
		}
	})

	t.Run("requester reply is public and reopens", func(t *testing.T) {
		if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusWaitingRequester)}); err != nil {
			t.Fatal(err)
		}
		mark := w.lastOutboxID()
		if _, _, err := w.svc.AddMessage(ctx, req, tk.Number, tickets.MessageInput{Body: "still broken"}); err != nil {
			t.Fatal(err)
		}
		got := w.outbox(mark)
		if want := []string{"ticket.message_added", "ticket.updated"}; !slices.Equal(outboxTypes(got), want) {
			t.Fatalf("outbox = %v, want %v", outboxTypes(got), want)
		}
		for _, e := range got {
			if e.Visibility != "public" {
				t.Errorf("%s is %s", e.Type, e.Visibility)
			}
			if a := e.Payload.Data.Actor; a == nil || a.ID != w.req {
				t.Errorf("%s actor = %+v", e.Type, a)
			}
		}
		if got[1].Payload.Data.Ticket.Status != "open" {
			t.Errorf("status = %s", got[1].Payload.Data.Ticket.Status)
		}
	})

	t.Run("tag changes are internal and kept apart from public changes", func(t *testing.T) {
		tag := w.tag(w.it, "network", false)
		mark := w.lastOutboxID()
		if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusWaitingThirdParty), Tags: &[]uuid.UUID{tag}}); err != nil {
			t.Fatal(err)
		}
		got := w.outbox(mark)
		if want := []string{"ticket.updated", "ticket.updated"}; !slices.Equal(outboxTypes(got), want) {
			t.Fatalf("outbox = %v", outboxTypes(got))
		}
		var pub, internal *outboxEvent
		for i := range got {
			if got[i].Visibility == "public" {
				pub = &got[i]
			} else {
				internal = &got[i]
			}
		}
		if pub == nil || internal == nil {
			t.Fatalf("want one public and one internal: %+v", got)
		}
		if !slices.Equal(changeTypes(*pub), []string{tickets.EventStatusChanged}) || pub.Payload.Data.Ticket.Tags != nil {
			t.Errorf("public event: changes %v, tags %v", changeTypes(*pub), pub.Payload.Data.Ticket.Tags)
		}
		if !slices.Equal(changeTypes(*internal), []string{tickets.EventTagsChanged}) {
			t.Errorf("internal changes = %v", changeTypes(*internal))
		}
		if tg := internal.Payload.Data.Ticket.Tags; tg == nil || len(*tg) != 1 || (*tg)[0].Name != "network" {
			t.Errorf("internal event tags = %+v", tg)
		}
		// And an internal note carries the tags too.
		mark = w.lastOutboxID()
		if _, _, err := w.svc.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{Body: "x", Visibility: tickets.Internal}); err != nil {
			t.Fatal(err)
		}
		if got := w.outbox(mark); len(got) != 1 || got[0].Payload.Data.Ticket.Tags == nil {
			t.Errorf("internal note outbox = %+v", got)
		}
	})

	t.Run("auto-close has no actor", func(t *testing.T) {
		if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(tickets.StatusResolved)}); err != nil {
			t.Fatal(err)
		}
		w.clock.Add(8 * 24 * time.Hour)
		mark := w.lastOutboxID()
		if n, err := w.svc.CloseResolved(ctx); err != nil || n != 1 {
			t.Fatalf("closed %d, %v", n, err)
		}
		got := w.outbox(mark)
		if len(got) != 1 || got[0].Type != "ticket.updated" || got[0].Payload.Data.Actor != nil ||
			got[0].Payload.Data.Ticket.Status != "closed" {
			t.Errorf("outbox = %+v", got)
		}
	})
}

// A change that rolls back publishes nothing, even if it had already
// written events.
func TestRolledBackChangePublishesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tech := w.as(w.tech, w.it)
	tk, err := w.svc.Create(context.Background(), tech, tickets.CreateInput{Title: "printer", Assignee: &w.tech}) // open
	if err != nil {
		t.Fatal(err)
	}
	mark := w.lastOutboxID()
	// The title change is recorded before the status check fails.
	_, err = w.svc.Update(context.Background(), tech, tk.Number, tickets.Patch{Title: ptr("new title"), Status: ptr(tickets.StatusNew)})
	if !errors.Is(err, tickets.ErrInvalidTransition) {
		t.Fatalf("update: %v, want ErrInvalidTransition", err)
	}
	if got := w.outbox(mark); len(got) != 0 {
		t.Errorf("outbox = %v", outboxTypes(got))
	}
}

// Every ticket event reaches the outbox exactly once, in its department,
// and an outbox event is internal exactly when one of its events is.
func TestEveryTicketEventReachesTheOutbox(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech, req, fac := w.as(w.tech, w.it), w.as(w.req, w.it), w.as(w.facTech, w.fac)
	cat := w.category(w.it, "Network", false)

	a := w.create(req, "a")
	b, err := w.svc.Create(ctx, tech, tickets.CreateInput{Title: "b", Assignee: &w.tech})
	if err != nil {
		t.Fatal(err)
	}
	w.create(fac, "c")
	due := w.clock.Now().Add(48 * time.Hour)
	steps := []func() error{
		func() error {
			_, err := w.svc.Update(ctx, tech, a.Number, tickets.Patch{
				Assignee: tickets.Field[uuid.UUID]{Set: true, Value: &w.tech2}, Category: tickets.Field[uuid.UUID]{Set: true, Value: &cat},
				DueAt: tickets.Field[time.Time]{Set: true, Value: &due}, Priority: ptr(tickets.PriorityCritical),
				Description: ptr("more"),
			})
			return err
		},
		func() error {
			_, _, err := w.svc.AddMessage(ctx, tech, a.Number, tickets.MessageInput{Body: "note", Visibility: tickets.Internal})
			return err
		},
		func() error {
			tag := w.tag(w.it, "vip", false)
			_, err := w.svc.Update(ctx, tech, a.Number, tickets.Patch{Tags: &[]uuid.UUID{tag}, Title: ptr("a!")})
			return err
		},
		func() error {
			_, _, err := w.svc.AddMessage(ctx, tech, b.Number, tickets.MessageInput{Body: "fixed?", SetStatus: ptr(tickets.StatusResolved)})
			return err
		},
		func() error {
			_, _, err := w.svc.AddMessage(ctx, req, a.Number, tickets.MessageInput{Body: "thanks"})
			return err
		},
		func() error {
			w.clock.Add(30 * 24 * time.Hour)
			_, err := w.svc.CloseResolved(ctx)
			return err
		},
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}

	type ev struct {
		dept       uuid.UUID
		visibility string
	}
	events := map[uuid.UUID]ev{}
	func() {
		rows, err := w.pool.QueryContext(ctx, `SELECT id, department_id, visibility FROM ticket_events`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, dept uuid.UUID
			var vis string
			if err := rows.Scan(&id, &dept, &vis); err != nil {
				t.Fatal(err)
			}
			events[id] = ev{dept, vis}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}()

	seen := map[uuid.UUID]int{}
	for _, o := range w.outbox(uuid.Nil) {
		anyInternal := false
		for _, id := range o.Payload.Data.EventIDs {
			seen[id]++
			e, ok := events[id]
			if !ok {
				t.Errorf("%s lists unknown event %s", o.Type, id)
				continue
			}
			if e.dept != o.Dept {
				t.Errorf("%s in department %s covers an event in %s", o.Type, o.Dept, e.dept)
			}
			anyInternal = anyInternal || e.visibility == "internal"
		}
		if (o.Visibility == "internal") != anyInternal {
			t.Errorf("%s is %s; covers internal events: %v", o.Type, o.Visibility, anyInternal)
		}
	}
	if len(events) < 15 {
		t.Fatalf("only %d events; the scenario didn't run", len(events))
	}
	for id := range events {
		if seen[id] != 1 {
			t.Errorf("event %s is in %d outbox events, want 1", id, seen[id])
		}
	}
}
