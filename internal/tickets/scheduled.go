// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// ScheduledInput is a ticket raised from a template by a recurring
// schedule. The recurring package validated it when the template was
// saved; anything that has gone stale since is handled here.
type ScheduledInput struct {
	DepartmentID uuid.UUID
	TemplateID   uuid.UUID
	ScheduleID   uuid.UUID
	Title        string
	Description  string
	Requester    uuid.UUID
	Assignee     *uuid.UUID
	Category     *uuid.UUID
	Impact       Level
	Urgency      Level
	Priority     *Priority // nil: from the impact × urgency matrix
	DueAt        *time.Time
	CatchUp      bool
	// Tags are the template's default tags. Ones archived since are
	// dropped, and counted in the (internal) tags_changed event.
	Tags []uuid.UUID
	// Details are added to the created event (scheduled_for, missed_runs).
	Details map[string]any
}

// CreateScheduled raises a ticket as the system, inside the caller's
// transaction so the schedule advances in the same commit.
//
// A default assignee who is no longer a technician in the department, or
// a category that has since been archived, is dropped rather than
// failing the run: a recurring check that silently stops is worse than
// one that arrives unassigned. The created event lists what was dropped.
func (s *Service) CreateScheduled(ctx context.Context, tx *sql.Tx, in ScheduledInput) (Ticket, error) {
	q := s.q.WithTx(tx)
	var dropped []string

	var assignee uuid.NullUUID
	if in.Assignee != nil {
		p, err := s.perms.PermissionsFor(ctx, *in.Assignee, in.DepartmentID)
		switch {
		case err == nil && p.Has(rbac.TicketRead):
			assignee = uuid.NullUUID{UUID: *in.Assignee, Valid: true}
		case err == nil, errors.Is(err, rbac.ErrNotFound):
			dropped = append(dropped, "assignee")
		default:
			return Ticket{}, fmt.Errorf("check assignee: %w", err)
		}
	}
	category := in.Category
	if category != nil {
		err := s.requireCategory(ctx, q, in.DepartmentID, *category)
		var fe validate.FieldErrors
		switch {
		case errors.As(err, &fe):
			category = nil
			dropped = append(dropped, "category")
		case err != nil:
			return Ticket{}, err
		}
	}

	status := StatusNew
	if assignee.Valid {
		status = StatusOpen
	}
	priority, overridden := matrix(in.Impact, in.Urgency), false
	if in.Priority != nil {
		priority, overridden = *in.Priority, true
	}
	details := map[string]any{"template_id": in.TemplateID, "schedule_id": in.ScheduleID}
	for k, v := range in.Details {
		details[k] = v
	}
	if in.CatchUp {
		details["catch_up"] = true
	}
	if len(dropped) > 0 {
		details["dropped"] = dropped
	}
	return s.insert(ctx, tx, newTicket{
		dept: in.DepartmentID, title: in.Title, description: in.Description,
		requester: in.Requester, assignee: assignee, status: status,
		impact: in.Impact, urgency: in.Urgency, priority: priority, overridden: overridden,
		dueAt: in.DueAt, category: category,
		template:       uuid.NullUUID{UUID: in.TemplateID, Valid: true},
		schedule:       uuid.NullUUID{UUID: in.ScheduleID, Valid: true},
		catchUp:        in.CatchUp,
		createdDetails: details,
		tags:           in.Tags,
	})
}
