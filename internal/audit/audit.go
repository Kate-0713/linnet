// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package audit writes the append-only audit log of admin actions and
// permission changes.
//
// Record runs on the caller's transaction, so an action and its audit entry
// commit or roll back together: there is never an action without a record.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit/auditdb"
)

// Actor is who performed an action. A zero Actor means the system itself.
type Actor struct {
	UserID   uuid.UUID
	Username string
	IP       string
	// TokenID is set when the actor used an API token; it's recorded in
	// the entry's details as via_token.
	TokenID uuid.UUID
}

// Entry is one audit record.
type Entry struct {
	Actor      Actor
	Action     string // dotted, e.g. "user.deactivated"
	TargetType string // e.g. "user", "role"
	TargetID   uuid.UUID
	Details    map[string]any
}

// Record writes e using db, which should be the transaction doing the work.
func Record(ctx context.Context, db auditdb.DBTX, e Entry) error {
	details := []byte("{}")
	if e.Actor.TokenID != uuid.Nil {
		d := make(map[string]any, len(e.Details)+1)
		for k, v := range e.Details {
			d[k] = v
		}
		d["via_token"] = e.Actor.TokenID
		e.Details = d
	}
	if len(e.Details) > 0 {
		b, err := json.Marshal(e.Details)
		if err != nil {
			return fmt.Errorf("audit details: %w", err)
		}
		details = b
	}
	nullable := func(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: id != uuid.Nil} }
	err := auditdb.New(db).InsertEntry(ctx, auditdb.InsertEntryParams{
		ID:            uuid.Must(uuid.NewV7()),
		ActorID:       nullable(e.Actor.UserID),
		ActorUsername: e.Actor.Username,
		Action:        e.Action,
		TargetType:    e.TargetType,
		TargetID:      nullable(e.TargetID),
		Details:       details,
		Ip:            e.Actor.IP,
	})
	if err != nil {
		return fmt.Errorf("write audit entry %s: %w", e.Action, err)
	}
	return nil
}
