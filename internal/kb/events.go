// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package kb

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/kb/kbdb"
	"github.com/kate-0713/linnet/internal/outbox"
)

// Outbox events (ADR 34). Unpublishing and archiving send nothing.
const (
	EventPublished = "kb.published"
	EventUpdated   = "kb.updated"
)

type eventData struct {
	Article eventArticle `json:"article"`
	Actor   eventActor   `json:"actor"`
}

// eventArticle never carries the body, and only the published title.
type eventArticle struct {
	ID         uuid.UUID      `json:"id"`
	Slug       string         `json:"slug"`
	Title      string         `json:"title"`
	Visibility Visibility     `json:"visibility"`
	Revision   int64          `json:"revision"`
	Category   *eventCategory `json:"category"`
}

type eventCategory struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type eventActor struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"display_name"`
}

// announce records an event about a published revision in tx. Only an
// article for requesters makes a public event: the outbox then keeps
// internal ones from requester-facing targets.
func (s *Service) announce(ctx context.Context, tx *sql.Tx, q *kbdb.Queries, c Caller, typ string, a kbdb.GetArticleRow, title string, revision int64) error {
	name, err := q.UserName(ctx, c.UserID)
	if err != nil {
		return fmt.Errorf("actor name: %w", err)
	}
	art := eventArticle{ID: a.ID, Title: title, Visibility: Visibility(a.Visibility), Revision: revision}
	if a.Slug != nil {
		art.Slug = *a.Slug
	}
	if a.CategoryID.Valid && a.CategoryName != nil {
		art.Category = &eventCategory{ID: a.CategoryID.UUID, Name: *a.CategoryName}
	}
	vis := outbox.Internal
	if art.Visibility == Requesters {
		vis = outbox.Public
	}
	data := eventData{Article: art, Actor: eventActor{ID: c.UserID, DisplayName: name}}
	if _, err := s.outbox.Publish(ctx, tx, c.DepartmentID, typ, vis, data); err != nil {
		return fmt.Errorf("publish %s: %w", typ, err)
	}
	return nil
}
