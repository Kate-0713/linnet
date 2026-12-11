// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"database/sql"
	"fmt"
	"time"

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

// SLA is the sla package as the ticket service sees it. *sla.Service
// implements it.
type SLA interface {
	// PickPolicy picks the policy for a ticket; nil: none applies.
	PickPolicy(ctx context.Context, dept uuid.UUID, f SLAFacts) (*SLAPolicyRef, error)
	// Track moves the ticket's SLA clocks for a change, in the change's
	// transaction (after the ticket row and its policy are written).
	Track(ctx context.Context, tx *sql.Tx, ch SLAChange) error
	// Status reports the clocks of some tickets (staff-only).
	Status(ctx context.Context, dept uuid.UUID, tickets []uuid.UUID) (map[uuid.UUID]SLAStatus, error)
}

// SLAChange is what happened to a ticket, for its SLA clocks.
type SLAChange struct {
	TicketID     uuid.UUID
	DepartmentID uuid.UUID
	At           time.Time
	Created      bool
	// From and To are the status before and after (equal: unchanged).
	From, To Status
	// PublicStaffReply: someone other than the requester replied
	// publicly. The first one meets the response target (ADR 16).
	PublicStaffReply bool
	// PolicyChanged: the SLA policy was re-picked.
	PolicyChanged bool
}

// SLAStatus is a ticket's two clocks; nil: none (no timers yet).
type SLAStatus struct {
	Response, Resolution *SLATimer
}

// SLATimer is one clock as it stands now.
type SLATimer struct {
	TargetMins *int // nil: no target
	Elapsed    time.Duration
	State      string // "running", "paused" or "stopped"
	DueAt      *time.Time
	StoppedAt  *time.Time
	WarnedAt   *time.Time
	BreachedAt *time.Time
}

// SLA filters.
const (
	SLABreached = "breached"
	SLAAtRisk   = "at_risk"
)

// Timer states.
const (
	SLARunning = "running"
	SLAPaused  = "paused"
	SLAStopped = "stopped"
)

// SetSLA turns on SLA policies and clocks. Without it, tickets get none.
func (s *Service) SetSLA(p SLA) { s.sla = p }

// track tells the SLA clocks about a change.
func (s *Service) track(ctx context.Context, tx *sql.Tx, ch SLAChange) error {
	if s.sla == nil {
		return nil
	}
	if err := s.sla.Track(ctx, tx, ch); err != nil {
		return fmt.Errorf("SLA clocks: %w", err)
	}
	return nil
}

// repick chooses the ticket's policy again and records a change. It
// reports whether the policy changed.
func (s *Service) repick(ctx context.Context, ev *eventWriter, current uuid.NullUUID, f SLAFacts) (bool, error) {
	if s.sla == nil {
		return false, nil
	}
	ref, err := s.sla.PickPolicy(ctx, ev.dept, f)
	if err != nil {
		return false, fmt.Errorf("pick SLA policy: %w", err)
	}
	want := uuid.NullUUID{}
	if ref != nil {
		want = uuid.NullUUID{UUID: ref.ID, Valid: true}
	}
	if want == current {
		return false, nil
	}
	if err := ev.q.SetTicketPolicy(ctx, ticketsdb.SetTicketPolicyParams{ID: ev.ticketID, DepartmentID: ev.dept, SlaPolicyID: want}); err != nil {
		return false, fmt.Errorf("set SLA policy: %w", err)
	}
	after := map[string]any{"policy_id": nil}
	if ref != nil {
		after = map[string]any{"policy_id": ref.ID, "name": ref.Name}
	}
	return true, ev.add(ctx, EventSLAPolicyChanged, map[string]any{"policy_id": nullID(current)}, after)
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
	if s.sla == nil {
		return nil
	}
	st, err := s.sla.Status(ctx, dept, ids)
	if err != nil {
		return fmt.Errorf("SLA status: %w", err)
	}
	for id, x := range st {
		if t := byID[id]; t != nil {
			x := x
			t.SLA = &x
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
