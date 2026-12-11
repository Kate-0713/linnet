// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Tags are staff-only, like internal notes: Ticket.Tags is filled only for
// callers with ticket.read_internal, tag changes are internal events, tag
// filters are refused to everyone else, and outbox events carry tags only
// when they are internal.

// MaxTagsPerTicket bounds the tags on one ticket.
const MaxTagsPerTicket = 20

// TagRef is a tag on a ticket.
type TagRef struct {
	ID       uuid.UUID
	Name     string
	Colour   string
	Archived bool
}

// canSeeTags reports whether c may see tags.
func (c Caller) canSeeTags() bool { return c.Perms.Has(rbac.TicketReadInternal) }

// loadTags fills Tags (non-nil, possibly empty) on each ticket. Only call
// it for callers who may see tags.
func (s *Service) loadTags(ctx context.Context, q *ticketsdb.Queries, dept uuid.UUID, ts []Ticket) error {
	if len(ts) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(ts))
	byID := make(map[uuid.UUID]*Ticket, len(ts))
	for i := range ts {
		ids[i] = ts[i].ID
		ts[i].Tags = []TagRef{}
		byID[ts[i].ID] = &ts[i]
	}
	rows, err := q.TicketTags(ctx, ticketsdb.TicketTagsParams{DepartmentID: dept, TicketIds: ids})
	if err != nil {
		return fmt.Errorf("load tags: %w", err)
	}
	for _, r := range rows {
		if t := byID[r.TicketID]; t != nil {
			t.Tags = append(t.Tags, TagRef{ID: r.ID, Name: r.Name, Colour: r.Colour, Archived: r.ArchivedAt != nil})
		}
	}
	return nil
}

// tagsFor returns one ticket's tags (for events and the outbox).
func (s *Service) tagsFor(ctx context.Context, q *ticketsdb.Queries, dept, ticket uuid.UUID) ([]TagRef, error) {
	ts := []Ticket{{ID: ticket}}
	if err := s.loadTags(ctx, q, dept, ts); err != nil {
		return nil, err
	}
	return ts[0].Tags, nil
}

// withTagsFor adds tags to t when c may see them.
func (s *Service) withTagsFor(ctx context.Context, q *ticketsdb.Queries, c Caller, t Ticket) (Ticket, error) {
	if !c.canSeeTags() {
		return t, nil
	}
	ts := []Ticket{t}
	if err := s.loadInternal(ctx, q, t.DepartmentID, ts); err != nil {
		return Ticket{}, err
	}
	return ts[0], nil
}

// setTags makes the ticket's tags exactly want. Tags it already has may be
// archived; new ones must be active tags of the department. It returns
// the tags before and after, or changed == false if nothing changed.
func (s *Service) setTags(ctx context.Context, q *ticketsdb.Queries, dept, ticket uuid.UUID, want []uuid.UUID) (before, after []TagRef, changed bool, err error) {
	want = slices.Clone(want)
	slices.SortFunc(want, func(a, b uuid.UUID) int { return cmp.Compare(a.String(), b.String()) })
	want = slices.Compact(want)
	if len(want) > MaxTagsPerTicket {
		return nil, nil, false, validate.FieldErrors{"tag_ids": fmt.Sprintf("at most %d tags", MaxTagsPerTicket)}
	}
	before, err = s.tagsFor(ctx, q, dept, ticket)
	if err != nil {
		return nil, nil, false, err
	}
	have := map[uuid.UUID]bool{}
	for _, t := range before {
		have[t.ID] = true
	}
	var added []uuid.UUID
	for _, id := range want {
		if !have[id] {
			added = append(added, id)
		}
	}
	if len(added) > 0 {
		rows, err := q.GetTagsByID(ctx, ticketsdb.GetTagsByIDParams{DepartmentID: dept, Ids: added})
		if err != nil {
			return nil, nil, false, fmt.Errorf("check tags: %w", err)
		}
		if len(rows) != len(added) {
			// Includes another department's tag: same answer, no hint.
			return nil, nil, false, validate.FieldErrors{"tag_ids": "unknown tag"}
		}
		for _, r := range rows {
			if r.ArchivedAt != nil {
				return nil, nil, false, validate.FieldErrors{"tag_ids": fmt.Sprintf("%q is archived", r.Name)}
			}
		}
	}
	keep := map[uuid.UUID]bool{}
	for _, id := range want {
		keep[id] = true
	}
	for _, t := range before {
		if !keep[t.ID] {
			changed = true
			if err := q.RemoveTicketTag(ctx, ticketsdb.RemoveTicketTagParams{TicketID: ticket, DepartmentID: dept, TagID: t.ID}); err != nil {
				return nil, nil, false, fmt.Errorf("remove tag: %w", err)
			}
		}
	}
	for _, id := range added {
		changed = true
		if err := q.AddTicketTag(ctx, ticketsdb.AddTicketTagParams{TicketID: ticket, DepartmentID: dept, TagID: id}); err != nil {
			return nil, nil, false, fmt.Errorf("add tag: %w", err)
		}
	}
	if !changed {
		return before, before, false, nil
	}
	after, err = s.tagsFor(ctx, q, dept, ticket)
	return before, after, true, err
}

// tagsEventState is how tags appear in a tags_changed event: IDs and the
// names at the time, so the history reads right after a rename.
func tagsEventState(ts []TagRef) map[string]any {
	out := make([]map[string]any, len(ts))
	for i, t := range ts {
		out[i] = map[string]any{"id": t.ID, "name": t.Name}
	}
	return map[string]any{"tags": out}
}

// initialTags puts a new ticket's starting tags on, dropping any that are
// no longer active tags of the department (a template made before a tag
// was archived). It returns the tags applied and how many were dropped.
func (s *Service) initialTags(ctx context.Context, q *ticketsdb.Queries, dept, ticket uuid.UUID, ids []uuid.UUID) ([]TagRef, int, error) {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return cmp.Compare(a.String(), b.String()) })
	ids = slices.Compact(ids)
	if len(ids) > MaxTagsPerTicket {
		ids = ids[:MaxTagsPerTicket]
	}
	rows, err := q.GetTagsByID(ctx, ticketsdb.GetTagsByIDParams{DepartmentID: dept, Ids: ids})
	if err != nil {
		return nil, 0, fmt.Errorf("check tags: %w", err)
	}
	applied := 0
	for _, r := range rows {
		if r.ArchivedAt != nil {
			continue
		}
		if err := q.AddTicketTag(ctx, ticketsdb.AddTicketTagParams{TicketID: ticket, DepartmentID: dept, TagID: r.ID}); err != nil {
			return nil, 0, fmt.Errorf("add tag: %w", err)
		}
		applied++
	}
	tags, err := s.tagsFor(ctx, q, dept, ticket)
	if err != nil {
		return nil, 0, err
	}
	return tags, len(ids) - applied, nil
}

// checkTags validates tags someone has picked for a new ticket: at most
// MaxTagsPerTicket, every one an active tag of the department. It returns
// them without duplicates.
func (s *Service) checkTags(ctx context.Context, q *ticketsdb.Queries, dept uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return cmp.Compare(a.String(), b.String()) })
	ids = slices.Compact(ids)
	if len(ids) > MaxTagsPerTicket {
		return nil, validate.FieldErrors{"tag_ids": fmt.Sprintf("at most %d tags", MaxTagsPerTicket)}
	}
	rows, err := q.GetTagsByID(ctx, ticketsdb.GetTagsByIDParams{DepartmentID: dept, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("check tags: %w", err)
	}
	if len(rows) != len(ids) {
		return nil, validate.FieldErrors{"tag_ids": "unknown tag"} // or another department's
	}
	for _, r := range rows {
		if r.ArchivedAt != nil {
			return nil, validate.FieldErrors{"tag_ids": fmt.Sprintf("%q is archived", r.Name)}
		}
	}
	return ids, nil
}
