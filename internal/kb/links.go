// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package kb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/kb/kbdb"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// MaxLinksPerTicket bounds the articles on one ticket.
const MaxLinksPerTicket = 20

// ErrTicketClosed means the ticket can no longer be changed.
var ErrTicketClosed = errors.New("kb: the ticket is closed")

// Linked is an article on a ticket, as the caller may see it.
type Linked struct {
	ID         uuid.UUID
	Title      string // the latest for editors, the published for readers
	Visibility Visibility
	Published  bool
	Archived   bool // editors only
}

// linkTarget finds a ticket the caller can see.
func linkTarget(ctx context.Context, q *kbdb.Queries, c Caller, number int64) (kbdb.LinkTargetRow, error) {
	var only uuid.NullUUID
	if !c.Perms.Has(rbac.TicketRead) {
		only = nullID(c.UserID)
	}
	// An API token scoped only for the KB sees no tickets.
	if !c.Perms.Has(rbac.TicketReadOwn) {
		return kbdb.LinkTargetRow{}, ErrNotFound
	}
	t, err := q.LinkTarget(ctx, kbdb.LinkTargetParams{DepartmentID: c.DepartmentID, Number: number, OnlyRequester: only})
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("find ticket: %w", err)
	}
	return t, nil
}

// TicketLinks lists a ticket's articles. Each is left out unless the
// caller could open it, so a requester never learns that an internal
// article, a draft or an archived one is linked.
func (s *Service) TicketLinks(ctx context.Context, c Caller, number int64) ([]Linked, error) {
	t, err := linkTarget(ctx, s.q, c, number)
	if err != nil {
		return nil, err
	}
	ids, err := s.q.ListLinks(ctx, kbdb.ListLinksParams{TicketID: t.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}
	out := []Linked{}
	for _, id := range ids {
		a, err := s.article(ctx, s.q, c, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		l := Linked{ID: id, Visibility: Visibility(a.Visibility), Published: a.CurrentRevisionID.Valid}
		if c.editor() {
			l.Archived = a.ArchivedAt != nil
			n, err := s.q.LatestRevisionNumber(ctx, kbdb.LatestRevisionNumberParams{ArticleID: id, DepartmentID: c.DepartmentID})
			if err != nil {
				return nil, fmt.Errorf("latest revision: %w", err)
			}
			r, err := s.q.GetRevision(ctx, kbdb.GetRevisionParams{ArticleID: id, DepartmentID: c.DepartmentID, Number: n})
			if err != nil {
				return nil, fmt.Errorf("get revision: %w", err)
			}
			l.Title = r.Title
		} else {
			r, err := s.q.GetRevisionByID(ctx, kbdb.GetRevisionByIDParams{
				ID: a.CurrentRevisionID.UUID, ArticleID: id, DepartmentID: c.DepartmentID,
			})
			if err != nil {
				return nil, fmt.Errorf("get published revision: %w", err)
			}
			l.Title = r.Title
		}
		out = append(out, l)
	}
	return out, nil
}

// Link puts an article on a ticket. It needs ticket.update, and an article
// the caller can see. Linking one that's already there does nothing.
func (s *Service) Link(ctx context.Context, c Caller, actor audit.Actor, number int64, article uuid.UUID) error {
	return s.changeLink(ctx, c, number, article, func(tx *sql.Tx, q *kbdb.Queries, t kbdb.LinkTargetRow, a kbdb.GetArticleRow) error {
		n, err := q.InsertLink(ctx, kbdb.InsertLinkParams{
			TicketID: t.ID, ArticleID: article, DepartmentID: c.DepartmentID, CreatedBy: c.UserID,
		})
		if err != nil {
			return fmt.Errorf("link article: %w", err)
		}
		if n == 0 {
			return nil
		}
		ids, err := q.ListLinks(ctx, kbdb.ListLinksParams{TicketID: t.ID, DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("list links: %w", err)
		}
		if len(ids) > MaxLinksPerTicket {
			return validate.FieldErrors{"article_id": "a ticket can have at most 20 articles"}
		}
		return record(ctx, tx, c, actor, a, "kb.linked", map[string]any{"ticket": number})
	})
}

// Unlink takes an article off a ticket; ErrNotFound if it isn't on it.
func (s *Service) Unlink(ctx context.Context, c Caller, actor audit.Actor, number int64, article uuid.UUID) error {
	return s.changeLink(ctx, c, number, article, func(tx *sql.Tx, q *kbdb.Queries, t kbdb.LinkTargetRow, a kbdb.GetArticleRow) error {
		n, err := q.DeleteLink(ctx, kbdb.DeleteLinkParams{TicketID: t.ID, ArticleID: article, DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("unlink article: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return record(ctx, tx, c, actor, a, "kb.unlinked", map[string]any{"ticket": number})
	})
}

// changeLink runs fn with the ticket and article both checked. Links are
// audited but make no ticket event: the timeline and its notifications
// reach people who may not see the article.
func (s *Service) changeLink(ctx context.Context, c Caller, number int64, article uuid.UUID,
	fn func(tx *sql.Tx, q *kbdb.Queries, t kbdb.LinkTargetRow, a kbdb.GetArticleRow) error,
) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		t, err := linkTarget(ctx, q, c, number)
		if err != nil {
			return err
		}
		if !c.Perms.Has(rbac.TicketUpdate) {
			return ErrForbidden
		}
		a, err := s.article(ctx, q, c, article)
		if err != nil {
			return err
		}
		if t.Status == "closed" {
			return ErrTicketClosed
		}
		return fn(tx, q, t, a)
	})
}
