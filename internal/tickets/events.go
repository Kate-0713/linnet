// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
)

// Outbox event types (ADR 15).
const (
	OutboxCreated      = "ticket.created"
	OutboxUpdated      = "ticket.updated"
	OutboxAssigned     = "ticket.assigned"
	OutboxMessageAdded = "ticket.message_added"
)

// outboxType maps each event type to the outbox event that carries it.
// Every event type must be listed: publish fails on one that isn't, as
// addWith does for visibility.
var outboxType = map[string]string{
	EventCreated:          OutboxCreated,
	EventAssigned:         OutboxAssigned,
	EventMessageAdded:     OutboxMessageAdded,
	EventStatusChanged:    OutboxUpdated,
	EventPriorityChanged:  OutboxUpdated,
	EventDueChanged:       OutboxUpdated,
	EventFieldsChanged:    OutboxUpdated,
	EventCategoryChanged:  OutboxUpdated,
	EventTagsChanged:      OutboxUpdated,
	EventSLAPolicyChanged: OutboxUpdated,
	EventAlertFired:       OutboxUpdated,
	EventAlertRecovered:   OutboxUpdated,
}

// eventWriter appends events for one ticket within one transaction, and
// publishes them to the outbox once the ticket is written. It is the only
// writer of ticket_events, so every event reaches the outbox.
type eventWriter struct {
	s        *Service
	tx       *sql.Tx
	q        *ticketsdb.Queries
	ticketID uuid.UUID
	dept     uuid.UUID
	actor    uuid.UUID // uuid.Nil for the system

	written []writtenEvent
	message *messageSnapshot // set before adding a message_added event
}

type writtenEvent struct {
	id         uuid.UUID
	typ        string
	visibility Visibility
	before     map[string]any
	after      map[string]any
}

func (s *Service) events(tx *sql.Tx, ticketID, dept, actor uuid.UUID) *eventWriter {
	return &eventWriter{s: s, tx: tx, q: s.q.WithTx(tx), ticketID: ticketID, dept: dept, actor: actor}
}

func (w *eventWriter) add(ctx context.Context, typ string, before, after map[string]any) error {
	return w.addWith(ctx, typ, eventVisibility[typ], before, after)
}

func (w *eventWriter) addWith(ctx context.Context, typ string, vis Visibility, before, after map[string]any) error {
	if vis == "" {
		return fmt.Errorf("event %s: no visibility", typ) // fail closed on a new event type
	}
	before, after = orEmpty(before), orEmpty(after)
	b, err := json.Marshal(before)
	if err != nil {
		return err
	}
	a, err := json.Marshal(after)
	if err != nil {
		return err
	}
	id := uuid.Must(uuid.NewV7())
	if err := w.q.InsertEvent(ctx, ticketsdb.InsertEventParams{
		ID: id, TicketID: w.ticketID, DepartmentID: w.dept,
		ActorID: uuid.NullUUID{UUID: w.actor, Valid: w.actor != uuid.Nil},
		Type:    typ, Visibility: string(vis), Before: b, After: a,
	}); err != nil {
		return fmt.Errorf("record %s event: %w", typ, err)
	}
	w.written = append(w.written, writtenEvent{id: id, typ: typ, visibility: vis, before: before, after: after})
	return nil
}

// Outbox payload data. Field names are the public webhook format: change
// them only compatibly.

type outboxData struct {
	Ticket   ticketSnapshot   `json:"ticket"`
	Actor    *personSnapshot  `json:"actor"` // null for the system
	Changes  []changeSnapshot `json:"changes"`
	Message  *messageSnapshot `json:"message,omitempty"`
	EventIDs []uuid.UUID      `json:"event_ids"`
}

// ticketSnapshot leaves out the description, which can be 100 KB.
type ticketSnapshot struct {
	ID                 uuid.UUID         `json:"id"`
	Key                string            `json:"key"`
	Number             int64             `json:"number"`
	Title              string            `json:"title"`
	Status             Status            `json:"status"`
	Priority           Priority          `json:"priority"`
	Impact             Level             `json:"impact"`
	Urgency            Level             `json:"urgency"`
	PriorityOverridden bool              `json:"priority_overridden"`
	Requester          personSnapshot    `json:"requester"`
	Assignee           *personSnapshot   `json:"assignee"`
	Category           *categorySnapshot `json:"category"`
	DueAt              *time.Time        `json:"due_at"`
	ResolvedAt         *time.Time        `json:"resolved_at"`
	ClosedAt           *time.Time        `json:"closed_at"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
	CatchUp            bool              `json:"catch_up"`
	// Tags are staff-only: present on internal events only.
	Tags *[]tagSnapshot `json:"tags,omitempty"`
}

type tagSnapshot struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Colour string    `json:"colour"`
}

type personSnapshot struct {
	ID          uuid.UUID `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
}

type categorySnapshot struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type changeSnapshot struct {
	Type   string         `json:"type"`
	Before map[string]any `json:"before"`
	After  map[string]any `json:"after"`
}

type messageSnapshot struct {
	ID          uuid.UUID  `json:"id"`
	Visibility  Visibility `json:"visibility"`
	BodyMD      string     `json:"body_md"`
	Attachments int        `json:"attachments"`
}

func snapshot(t Ticket) ticketSnapshot {
	s := ticketSnapshot{
		ID: t.ID, Key: t.Key, Number: t.Number, Title: t.Title, Status: t.Status,
		Priority: t.Priority, Impact: t.Impact, Urgency: t.Urgency, PriorityOverridden: t.PriorityOverridden,
		Requester: personSnapshot(t.Requester),
		DueAt:     t.DueAt, ResolvedAt: t.ResolvedAt, ClosedAt: t.ClosedAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, CatchUp: t.CatchUp,
	}
	if t.Assignee != nil {
		p := personSnapshot(*t.Assignee)
		s.Assignee = &p
	}
	if t.Category != nil {
		c := categorySnapshot(*t.Category)
		s.Category = &c
	}
	return s
}

// publish turns the events written so far into outbox events, with t (the
// ticket as written) as the snapshot. Call it once, after the ticket row
// is written, in the same transaction.
//
// Field changes in one transaction (title, status, priority…) become one
// ticket.updated per visibility: public changes and internal ones (tags)
// are never merged, so a requester-facing target still hears about a
// status change made alongside a tag change. An outbox event is internal
// if any event in it is, and only internal ones carry the ticket's tags.
func (w *eventWriter) publish(ctx context.Context, t Ticket) error {
	if len(w.written) == 0 {
		return nil
	}
	if t.ID != w.ticketID {
		return fmt.Errorf("publish: snapshot of ticket %s for events of %s", t.ID, w.ticketID)
	}
	var actor *personSnapshot
	if w.actor != uuid.Nil {
		p, err := w.q.GetPerson(ctx, w.actor)
		if err != nil {
			return fmt.Errorf("load actor: %w", err)
		}
		actor = &personSnapshot{ID: p.ID, Username: p.Username, DisplayName: p.DisplayName}
	}

	type group struct {
		typ        string
		visibility Visibility
		data       outboxData
	}
	var groups []*group
	updated := map[Visibility]*group{} // the ticket.updated groups
	snap := snapshot(t)
	for _, e := range w.written {
		typ, ok := outboxType[e.typ]
		if !ok {
			return fmt.Errorf("event %s: no outbox event type", e.typ) // fail closed
		}
		vis := Internal
		if e.visibility == Public {
			vis = Public
		}
		g := updated[vis]
		if typ != OutboxUpdated || g == nil {
			g = &group{typ: typ, visibility: vis, data: outboxData{Ticket: snap, Actor: actor}}
			groups = append(groups, g)
			if typ == OutboxUpdated {
				updated[vis] = g
			}
		}
		if e.typ == EventMessageAdded {
			if w.message == nil {
				return fmt.Errorf("event %s: no message", e.typ)
			}
			g.data.Message = w.message
		}
		g.data.Changes = append(g.data.Changes, changeSnapshot{Type: e.typ, Before: e.before, After: e.after})
		g.data.EventIDs = append(g.data.EventIDs, e.id)
	}
	var tags *[]tagSnapshot
	for _, g := range groups {
		if g.visibility != Internal {
			continue
		}
		if tags == nil {
			refs, err := w.s.tagsFor(ctx, w.q, w.dept, w.ticketID)
			if err != nil {
				return err
			}
			ts := make([]tagSnapshot, len(refs))
			for i, r := range refs {
				ts[i] = tagSnapshot{ID: r.ID, Name: r.Name, Colour: r.Colour}
			}
			tags = &ts
		}
		g.data.Ticket.Tags = tags
	}
	for _, g := range groups {
		if _, err := w.s.outbox.Publish(ctx, w.tx, w.dept, g.typ, outbox.Visibility(g.visibility), g.data); err != nil {
			return err
		}
	}
	w.written, w.message = nil, nil
	return nil
}
