// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
)

// SLA policies are chosen by the sla package (ADR 16): the first active
// policy, in the department's order, that matches the ticket. The choice
// is made when a ticket is raised and again whenever its priority,
// category or tags change, until it's resolved. Like tags, the policy is
// staff-only.

// SLAFacts are what policies match on.
type SLAFacts struct {
	Priority Priority
	Category *uuid.UUID
	Tags     []uuid.UUID
}

// SLAPolicyRef names a policy.
type SLAPolicyRef struct {
	ID   uuid.UUID
	Name string
}

// SLAPicker picks the policy for a ticket; nil: none applies. *sla.Service
// implements it.
type SLAPicker interface {
	PickPolicy(ctx context.Context, dept uuid.UUID, f SLAFacts) (*SLAPolicyRef, error)
}

// SetSLA turns on SLA policies. Without it, tickets get none.
func (s *Service) SetSLA(p SLAPicker) { s.sla = p }

// repick chooses the ticket's policy again and records a change.
func (s *Service) repick(ctx context.Context, ev *eventWriter, current uuid.NullUUID, f SLAFacts) error {
	if s.sla == nil {
		return nil
	}
	ref, err := s.sla.PickPolicy(ctx, ev.dept, f)
	if err != nil {
		return fmt.Errorf("pick SLA policy: %w", err)
	}
	want := uuid.NullUUID{}
	if ref != nil {
		want = uuid.NullUUID{UUID: ref.ID, Valid: true}
	}
	if want == current {
		return nil
	}
	if err := ev.q.SetTicketPolicy(ctx, ticketsdb.SetTicketPolicyParams{ID: ev.ticketID, DepartmentID: ev.dept, SlaPolicyID: want}); err != nil {
		return fmt.Errorf("set SLA policy: %w", err)
	}
	after := map[string]any{"policy_id": nil}
	if ref != nil {
		after = map[string]any{"policy_id": ref.ID, "name": ref.Name}
	}
	return ev.add(ctx, EventSLAPolicyChanged, map[string]any{"policy_id": nullID(current)}, after)
}

// loadInternal fills the staff-only fields (tags, SLA policy). Only call
// it for callers who may see them.
func (s *Service) loadInternal(ctx context.Context, q *ticketsdb.Queries, dept uuid.UUID, ts []Ticket) error {
	if err := s.loadTags(ctx, q, dept, ts); err != nil {
		return err
	}
	if len(ts) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(ts))
	byID := make(map[uuid.UUID]*Ticket, len(ts))
	for i := range ts {
		ids[i] = ts[i].ID
		byID[ts[i].ID] = &ts[i]
	}
	rows, err := q.TicketPolicies(ctx, ticketsdb.TicketPoliciesParams{DepartmentID: dept, TicketIds: ids})
	if err != nil {
		return fmt.Errorf("load SLA policies: %w", err)
	}
	for _, r := range rows {
		if t := byID[r.TicketID]; t != nil {
			t.SLAPolicy = &SLAPolicyRef{ID: r.ID, Name: r.Name}
		}
	}
	return nil
}

func (s *Service) tagIDs(ctx context.Context, q *ticketsdb.Queries, dept, ticket uuid.UUID) ([]uuid.UUID, error) {
	tags, err := s.tagsFor(ctx, q, dept, ticket)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(tags))
	for i, t := range tags {
		ids[i] = t.ID
	}
	return ids, nil
}

func isDone(st Status) bool { return st == StatusResolved || st == StatusClosed }

func ptrUUID(n uuid.NullUUID) *uuid.UUID {
	if !n.Valid {
		return nil
	}
	return &n.UUID
}
