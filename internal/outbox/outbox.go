// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package outbox is the transactional outbox (ADR 15): domains publish
// events inside the transaction that makes the change, and a Dispatcher
// fans them out to sinks (webhooks, Matrix, email) and delivers them with
// retries, outside any transaction.
//
// Internal events reach only targets marked internal. The Dispatcher
// enforces that, at fan-out and again before every delivery attempt, so no
// sink can get it wrong.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/outbox/outboxdb"
	"github.com/kate-0713/linnet/internal/store"
)

// Version is the payload envelope version. Bump it only for a breaking
// change to the envelope; adding fields is not one.
const Version = 1

// Visibility is who an event may reach.
type Visibility string

// Visibilities.
const (
	Public   Visibility = "public"
	Internal Visibility = "internal"
)

// Valid reports whether v is a known visibility.
func (v Visibility) Valid() bool { return v == Public || v == Internal }

var typeRE = regexp.MustCompile(`^[a-z][a-z_]*(\.[a-z_]+)+$`)

// ValidType reports whether t is a well-formed event type, such as
// ticket.created or sla.breached.
func ValidType(t string) bool { return typeRE.MatchString(t) }

// Event is a published event as sinks receive it.
type Event struct {
	ID           uuid.UUID
	Type         string
	DepartmentID uuid.UUID
	Visibility   Visibility
	CreatedAt    time.Time
	// Payload is the complete envelope (see ADR 15), ready to send.
	Payload json.RawMessage
}

// envelope is the JSON sent to targets. Data is the domain's part.
type envelope struct {
	Version      int        `json:"version"`
	ID           uuid.UUID  `json:"id"`
	Type         string     `json:"type"`
	OccurredAt   string     `json:"occurred_at"`
	DepartmentID uuid.UUID  `json:"department_id"`
	Visibility   Visibility `json:"visibility"`
	Data         any        `json:"data"`
}

// Publisher writes events into the outbox within a caller's transaction.
type Publisher struct {
	now func() time.Time
}

// NewPublisher returns a Publisher. now may be nil for the real clock.
func NewPublisher(now func() time.Time) *Publisher {
	if now == nil {
		now = time.Now
	}
	return &Publisher{now: now}
}

// Publish records an event. tx must be the transaction making the change,
// so the event exists if and only if the change commits. data must marshal
// to a JSON object.
func (p *Publisher) Publish(ctx context.Context, tx outboxdb.DBTX, dept uuid.UUID, typ string, vis Visibility, data any) (uuid.UUID, error) {
	switch {
	case tx == nil:
		return uuid.Nil, errors.New("outbox: publish needs a transaction")
	case dept == uuid.Nil:
		return uuid.Nil, errors.New("outbox: event has no department")
	case !ValidType(typ):
		return uuid.Nil, fmt.Errorf("outbox: bad event type %q", typ)
	case !vis.Valid():
		return uuid.Nil, fmt.Errorf("outbox: event %s: bad visibility %q", typ, vis) // fail closed
	}
	id := uuid.Must(uuid.NewV7())
	now := p.now().UTC().Round(time.Microsecond)
	payload, err := json.Marshal(envelope{
		Version: Version, ID: id, Type: typ, OccurredAt: store.FormatTime(now),
		DepartmentID: dept, Visibility: vis, Data: data,
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("outbox: encode %s: %w", typ, err)
	}
	if err := outboxdb.New(tx).InsertEvent(ctx, outboxdb.InsertEventParams{
		ID: id, DepartmentID: dept, Type: typ, Visibility: string(vis),
		Payload: store.JSON(payload), CreatedAt: now,
	}); err != nil {
		return uuid.Nil, fmt.Errorf("outbox: record %s: %w", typ, err)
	}
	return id, nil
}
