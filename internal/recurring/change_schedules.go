// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package recurring

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/recurring/recurringdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Recurring standard changes (ADR 39). A rule's occurrences are planned
// starts, and each change is raised its lead time ahead.

// MaxLeadMinutes is the furthest ahead a change can be raised: 30 days.
const MaxLeadMinutes = 30 * 24 * 60

// ChangeRaiser raises a standard change. *changes.Service implements it.
type ChangeRaiser interface {
	RaiseScheduled(ctx context.Context, tx *sql.Tx, in changes.ScheduledInput) (uuid.UUID, error)
}

// SetChanges turns on recurring standard changes.
func (s *Service) SetChanges(c ChangeRaiser) { s.changes = c }

var schedulerActor = audit.Actor{Username: "scheduler"}

// ChangeSchedule raises standard changes from a template on an RRULE.
type ChangeSchedule struct {
	ID           uuid.UUID
	TemplateID   uuid.UUID
	TemplateName string
	// TemplateApproved is false while the template can't be used: nothing is
	// raised until it's approved again.
	TemplateApproved bool
	Rule             string
	Timezone         string
	StartsAt         time.Time // in Timezone
	LeadMinutes      int64
	NextPlannedAt    *time.Time
	NextRaiseAt      *time.Time
	LastRunAt        *time.Time
	LastResult       string // "created", "missed" or ""
	LastChangeNumber *int64
	Active           bool
	RaisedByName     string
	Upcoming         []time.Time // planned starts, in Timezone
}

// ChangeSchedulePatch creates or changes a schedule; nil fields are left
// alone. On create, Template, Rule and StartsAt are required; Timezone
// defaults to the instance's, LeadMinutes to 0 and Active to true.
type ChangeSchedulePatch struct {
	Template    *uuid.UUID
	Rule        *string
	Timezone    *string
	StartsAt    *string // LocalLayout, in Timezone
	LeadMinutes *int64
	Active      *bool
}

func toChangeSchedule(r recurringdb.GetChangeScheduleRow) ChangeSchedule {
	s := r.ChangeSchedule
	out := ChangeSchedule{
		ID: s.ID, TemplateID: s.ChangeTemplateID, TemplateName: r.TemplateName,
		TemplateApproved: r.TemplateStatus == string(changes.TemplateApproved),
		Rule:             s.Rrule, Timezone: s.Timezone, StartsAt: s.StartsAt, LeadMinutes: s.LeadMinutes,
		NextPlannedAt: s.NextPlannedAt, NextRaiseAt: s.NextRunAt, LastRunAt: s.LastRunAt,
		LastChangeNumber: r.LastChangeNumber, Active: s.Active, RaisedByName: r.RaisedByName,
	}
	if s.LastResult != nil {
		out.LastResult = *s.LastResult
	}
	if p, fe := parseTiming(s.Rrule, s.Timezone, s.StartsAt, nil); fe == nil {
		out.StartsAt = s.StartsAt.In(p.loc)
		if s.Active && s.NextPlannedAt != nil {
			out.Upcoming = append([]time.Time{s.NextPlannedAt.In(p.loc)}, p.rule.Upcoming(*s.NextPlannedAt, UpcomingCount-1)...)
		}
	}
	return out
}

// ChangeSchedules lists a department's recurring standard changes.
func (s *Service) ChangeSchedules(ctx context.Context, dept uuid.UUID) ([]ChangeSchedule, error) {
	rows, err := s.q.ListChangeSchedules(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list change schedules: %w", err)
	}
	out := make([]ChangeSchedule, len(rows))
	for i, r := range rows {
		out[i] = toChangeSchedule(recurringdb.GetChangeScheduleRow(r))
	}
	return out, nil
}

// GetChangeSchedule returns one.
func (s *Service) GetChangeSchedule(ctx context.Context, dept, id uuid.UUID) (ChangeSchedule, error) {
	r, err := s.q.GetChangeSchedule(ctx, recurringdb.GetChangeScheduleParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return ChangeSchedule{}, ErrNotFound
	}
	if err != nil {
		return ChangeSchedule{}, fmt.Errorf("get change schedule: %w", err)
	}
	return toChangeSchedule(r), nil
}

// requireApproved refuses a template that couldn't be raised from today.
func requireApproved(ctx context.Context, q *recurringdb.Queries, dept, id uuid.UUID) error {
	status, err := q.ScheduleChangeTemplate(ctx, recurringdb.ScheduleChangeTemplateParams{ID: id, DepartmentID: dept})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return validate.FieldErrors{"template_id": "must be a template in this department"}
	case err != nil:
		return fmt.Errorf("check template: %w", err)
	case status != string(changes.TemplateApproved):
		return validate.FieldErrors{"template_id": "must be an approved template"}
	}
	return nil
}

func checkLead(minutes int64) error {
	if minutes < 0 || minutes > MaxLeadMinutes {
		return validate.FieldErrors{"lead_minutes": "must be between 0 and 43200 (30 days)"}
	}
	return nil
}

// retimeChange validates a schedule's timing and finds its next planned
// start: never one already dealt with, so editing a schedule after it has
// raised a change ahead of time doesn't raise it again.
func (s *Service) retimeChange(row *recurringdb.ChangeSchedule, startLocal *string) error {
	p, fe := parseTiming(row.Rrule, row.Timezone, row.StartsAt, startLocal)
	if fe != nil {
		return fe
	}
	if p.rule.hourly() {
		return validate.FieldErrors{"rrule": "a standard change may repeat at most daily"}
	}
	row.StartsAt = p.start
	row.NextPlannedAt, row.NextRunAt = nil, nil
	if !row.Active {
		return nil
	}
	from := s.now()
	if row.LastPlannedAt != nil && row.LastPlannedAt.After(from) {
		from = *row.LastPlannedAt
	}
	next, ok := p.rule.After(from)
	if !ok {
		return validate.FieldErrors{"rrule": "has no runs after now"}
	}
	setNext(row, next, true)
	return nil
}

func setNext(row *recurringdb.ChangeSchedule, planned time.Time, more bool) {
	row.NextPlannedAt, row.NextRunAt, row.Active = nil, nil, more
	if more {
		run := planned.Add(-time.Duration(row.LeadMinutes) * time.Minute)
		row.NextPlannedAt, row.NextRunAt = &planned, &run
	}
}

// CreateChangeSchedule adds a schedule. mayRaise says whether the caller
// may raise changes: recurring.manage alone mustn't be a way to do it.
func (s *Service) CreateChangeSchedule(ctx context.Context, actor audit.Actor, dept uuid.UUID, p ChangeSchedulePatch, mayRaise bool) (ChangeSchedule, error) {
	if !mayRaise {
		return ChangeSchedule{}, ErrForbidden
	}
	f := validate.FieldErrors{}
	if p.Template == nil {
		f.Add("template_id", "is required")
	}
	if p.Rule == nil {
		f.Add("rrule", "is required")
	}
	if p.StartsAt == nil {
		f.Add("starts_at", "is required")
	}
	if err := f.Err(); err != nil {
		return ChangeSchedule{}, err
	}
	if p.Timezone == nil || *p.Timezone == "" {
		loc, err := s.tz(ctx)
		if err != nil {
			return ChangeSchedule{}, err
		}
		tz := loc.String()
		p.Timezone = &tz
	}
	row := recurringdb.ChangeSchedule{
		ID: uuid.Must(uuid.NewV7()), DepartmentID: dept, ChangeTemplateID: *p.Template,
		Rrule: *p.Rule, Timezone: *p.Timezone, Active: true, RaisedBy: actor.UserID,
	}
	if p.Active != nil {
		row.Active = *p.Active
	}
	if p.LeadMinutes != nil {
		row.LeadMinutes = *p.LeadMinutes
	}
	if err := checkLead(row.LeadMinutes); err != nil {
		return ChangeSchedule{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := requireApproved(ctx, q, dept, row.ChangeTemplateID); err != nil {
			return err
		}
		if err := s.retimeChange(&row, p.StartsAt); err != nil {
			return err
		}
		if err := q.InsertChangeSchedule(ctx, recurringdb.InsertChangeScheduleParams{
			ID: row.ID, DepartmentID: dept, ChangeTemplateID: row.ChangeTemplateID, Rrule: row.Rrule,
			Timezone: row.Timezone, StartsAt: row.StartsAt, LeadMinutes: row.LeadMinutes,
			NextPlannedAt: row.NextPlannedAt, NextRunAt: row.NextRunAt, Active: row.Active, RaisedBy: row.RaisedBy,
		}); err != nil {
			return fmt.Errorf("insert change schedule: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.change_schedule_created", TargetType: "change_schedule", TargetID: row.ID,
			Details: changeScheduleDetails(row),
		})
	})
	if err != nil {
		return ChangeSchedule{}, err
	}
	return s.GetChangeSchedule(ctx, dept, row.ID)
}

// UpdateChangeSchedule changes a schedule, and puts its later changes in the
// caller's name. mayRaise as for CreateChangeSchedule.
func (s *Service) UpdateChangeSchedule(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, p ChangeSchedulePatch, mayRaise bool) (ChangeSchedule, error) {
	if !mayRaise {
		return ChangeSchedule{}, ErrForbidden
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetChangeSchedule(ctx, recurringdb.GetChangeScheduleParams{ID: id, DepartmentID: dept})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load change schedule: %w", err)
		}
		row := cur.ChangeSchedule
		row.RaisedBy = actor.UserID
		retime, lead := false, false
		if p.Template != nil && *p.Template != row.ChangeTemplateID {
			if err := requireApproved(ctx, q, dept, *p.Template); err != nil {
				return err
			}
			row.ChangeTemplateID = *p.Template
		}
		if p.Rule != nil && *p.Rule != row.Rrule {
			row.Rrule, retime = *p.Rule, true
		}
		if p.Timezone != nil && *p.Timezone != row.Timezone {
			if p.StartsAt == nil {
				// Keep the same wall-clock start in the new zone.
				old, err := time.LoadLocation(row.Timezone)
				if err != nil {
					old = time.UTC
				}
				local := row.StartsAt.In(old).Format(LocalLayout)
				p.StartsAt = &local
			}
			row.Timezone, retime = *p.Timezone, true
		}
		if p.StartsAt != nil {
			retime = true
		}
		if p.Active != nil && *p.Active != row.Active {
			row.Active, retime = *p.Active, true
		}
		if p.LeadMinutes != nil && *p.LeadMinutes != row.LeadMinutes {
			if err := checkLead(*p.LeadMinutes); err != nil {
				return err
			}
			row.LeadMinutes, lead = *p.LeadMinutes, true
		}
		switch {
		case retime:
			if err := s.retimeChange(&row, p.StartsAt); err != nil {
				return err
			}
		case lead && row.NextPlannedAt != nil:
			setNext(&row, *row.NextPlannedAt, true)
		}
		if err := q.UpdateChangeSchedule(ctx, recurringdb.UpdateChangeScheduleParams{
			ID: id, DepartmentID: dept, ChangeTemplateID: row.ChangeTemplateID, Rrule: row.Rrule,
			Timezone: row.Timezone, StartsAt: row.StartsAt, LeadMinutes: row.LeadMinutes,
			NextPlannedAt: row.NextPlannedAt, NextRunAt: row.NextRunAt, Active: row.Active, RaisedBy: row.RaisedBy,
		}); err != nil {
			return fmt.Errorf("update change schedule: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.change_schedule_updated", TargetType: "change_schedule", TargetID: id,
			Details: changeScheduleDetails(row),
		})
	})
	if err != nil {
		return ChangeSchedule{}, err
	}
	return s.GetChangeSchedule(ctx, dept, id)
}

// DeleteChangeSchedule removes a schedule. Changes it raised stay.
func (s *Service) DeleteChangeSchedule(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).DeleteChangeSchedule(ctx, recurringdb.DeleteChangeScheduleParams{ID: id, DepartmentID: dept})
		if err != nil {
			return fmt.Errorf("delete change schedule: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.change_schedule_deleted", TargetType: "change_schedule", TargetID: id,
			Details: map[string]any{"department_id": dept},
		})
	})
}

func changeScheduleDetails(r recurringdb.ChangeSchedule) map[string]any {
	return map[string]any{
		"department_id": r.DepartmentID, "change_template_id": r.ChangeTemplateID, "rrule": r.Rrule,
		"timezone": r.Timezone, "lead_minutes": r.LeadMinutes, "active": r.Active,
	}
}

// ---- Scheduler ----

// outcome is what one run of a change schedule did.
type outcome int

const (
	raised  outcome = iota
	missed          // the window passed with nothing raised
	waiting         // the template isn't approved, and there is still time
	stopped         // the rule can no longer be read
)

// runDueChanges is RunDue for standard changes.
func (s *Service) runDueChanges(ctx context.Context, res *RunResult) error {
	if s.changes == nil {
		return nil
	}
	skip := []uuid.UUID{uuid.Nil} // never empty, as in RunDue
	for range maxPerRun {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var (
			id   uuid.UUID
			done bool
			did  outcome
		)
		err := s.db.InTx(ctx, func(tx *sql.Tx) error {
			row, err := s.q.WithTx(tx).LockDueChangeSchedule(ctx, recurringdb.LockDueChangeScheduleParams{Now: s.now(), Exclude: skip})
			if errors.Is(err, sql.ErrNoRows) {
				done = true
				return nil
			}
			if err != nil {
				return fmt.Errorf("find due change schedule: %w", err)
			}
			id = row.ChangeSchedule.ID
			did, err = s.runChange(ctx, tx, row)
			return err
		})
		switch {
		case done:
			return nil
		case err != nil && id == uuid.Nil:
			return err
		case err != nil:
			s.log.Error("change schedule failed", "schedule_id", id, "err", err)
			res.Failed++
			skip = append(skip, id)
		case did == raised:
			res.Created++
		case did == missed:
			s.log.Warn("standard change not raised: its window passed", "schedule_id", id)
			res.Missed++
		case did == waiting:
			skip = append(skip, id)
		}
	}
	return nil
}

// runChange deals with a schedule's next planned start. A change can be
// raised from its lead time until its window ends. Waiting for the
// template's approval, or for the server to come back, past that records it
// as missed and moves on.
func (s *Service) runChange(ctx context.Context, tx *sql.Tx, r recurringdb.LockDueChangeScheduleRow) (outcome, error) {
	q := s.q.WithTx(tx)
	row := r.ChangeSchedule
	now := s.now()
	p, fe := parseTiming(row.Rrule, row.Timezone, row.StartsAt, nil)
	if fe != nil || row.NextPlannedAt == nil {
		s.log.Error("change schedule can't be read; deactivating", "schedule_id", row.ID, "err", fe)
		return stopped, q.DeactivateChangeSchedule(ctx, row.ID)
	}
	due := *row.NextPlannedAt
	duration := time.Duration(r.DurationMinutes) * time.Minute
	did, result, after := raised, "created", due
	var change uuid.NullUUID
	switch {
	case !now.Before(due.Add(duration)):
		did, result = missed, "missed"
		if t := now.Add(-duration); t.After(after) {
			after = t // skip everything else that has passed
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			Actor: schedulerActor, Action: "recurring.change_missed", TargetType: "change_schedule", TargetID: row.ID,
			Details: map[string]any{
				"department_id": row.DepartmentID, "planned_start": due.UTC(),
				"template_approved": r.TemplateStatus == string(changes.TemplateApproved),
			},
		}); err != nil {
			return 0, err
		}
	case r.TemplateStatus != string(changes.TemplateApproved):
		return waiting, nil
	default:
		id, err := s.changes.RaiseScheduled(ctx, tx, changes.ScheduledInput{
			DepartmentID: row.DepartmentID, TemplateID: row.ChangeTemplateID, ScheduleID: row.ID,
			RaisedBy: row.RaisedBy, Start: due,
		})
		if err != nil {
			return 0, err
		}
		change = uuid.NullUUID{UUID: id, Valid: true}
	}
	next, more := p.rule.After(after)
	setNext(&row, next, more)
	if err := q.AdvanceChangeSchedule(ctx, recurringdb.AdvanceChangeScheduleParams{
		ID: row.ID, NextPlannedAt: row.NextPlannedAt, NextRunAt: row.NextRunAt, Active: row.Active,
		LastPlannedAt: &due, LastRunAt: &now, LastResult: &result, LastChangeID: change,
	}); err != nil {
		return 0, fmt.Errorf("advance change schedule: %w", err)
	}
	return did, nil
}
