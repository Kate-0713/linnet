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
	"github.com/kate-0713/linnet/internal/recurring/recurringdb"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

const (
	// UpcomingCount is how many future runs a schedule shows.
	UpcomingCount = 5
	// catchUpGrace is how late a run may be before its ticket is flagged
	// as a catch-up. The scheduler wakes every minute, so anything past a
	// few minutes means it wasn't running.
	catchUpGrace = 10 * time.Minute
	// missedLimit caps how far back missed runs are counted.
	missedLimit = 1000
	// maxPerRun caps the tickets one scheduler pass raises, so a backlog
	// can't hold up shutdown; the rest follow a minute later.
	maxPerRun = 200
)

// Schedule raises a ticket from a template on an RRULE.
type Schedule struct {
	ID               uuid.UUID
	TemplateID       uuid.UUID
	TemplateName     string
	Rule             string
	Timezone         string
	StartsAt         time.Time // in Timezone
	NextRunAt        *time.Time
	LastRunAt        *time.Time
	LastResult       string // "created", "skipped" or ""
	LastTicketNumber *int64
	Active           bool
	SkipIfOpen       bool
	Upcoming         []time.Time // next runs, in Timezone
}

// SchedulePatch creates or changes a schedule; nil fields are left alone.
// On create, Template, Rule and StartsAt are required; Timezone defaults
// to the instance's and Active to true.
type SchedulePatch struct {
	Template   *uuid.UUID
	Rule       *string
	Timezone   *string
	StartsAt   *string // LocalLayout, in Timezone
	Active     *bool
	SkipIfOpen *bool
}

// parsed is a schedule's timing, checked.
type parsed struct {
	rule  *Rule
	loc   *time.Location
	start time.Time
}

// parseTiming checks rule, zone and start together and reports problems
// against the API's field names.
func parseTiming(rule, tz string, start time.Time, startLocal *string) (parsed, validate.FieldErrors) {
	f := validate.FieldErrors{}
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" || tz == "Local" {
		f.Add("timezone", "must be an IANA time zone such as Europe/London")
		return parsed{}, f
	}
	if startLocal != nil {
		start, err = time.ParseInLocation(LocalLayout, *startLocal, loc)
		if err != nil {
			f.Add("starts_at", "must be a local date and time like 2026-01-14T09:00")
			return parsed{}, f
		}
	}
	r, err := ParseRule(rule, loc, start)
	if err != nil {
		f.Add("rrule", err.Error())
		return parsed{}, f
	}
	return parsed{rule: r, loc: loc, start: start}, nil
}

func (s *Service) toSchedule(r recurringdb.RecurringSchedule, templateName string, lastNumber *int64) Schedule {
	out := Schedule{
		ID: r.ID, TemplateID: r.TemplateID, TemplateName: templateName, Rule: r.Rrule, Timezone: r.Timezone,
		StartsAt: r.StartsAt, NextRunAt: r.NextRunAt, LastRunAt: r.LastRunAt,
		LastTicketNumber: lastNumber, Active: r.Active, SkipIfOpen: r.SkipIfOpen,
	}
	if r.LastResult != nil {
		out.LastResult = *r.LastResult
	}
	if p, fe := parseTiming(r.Rrule, r.Timezone, r.StartsAt, nil); fe == nil {
		out.StartsAt = r.StartsAt.In(p.loc)
		if r.Active && r.NextRunAt != nil {
			// The next run, then the ones after it.
			out.Upcoming = append([]time.Time{r.NextRunAt.In(p.loc)}, p.rule.Upcoming(*r.NextRunAt, UpcomingCount-1)...)
		}
	}
	return out
}

// Schedules lists a department's schedules.
func (s *Service) Schedules(ctx context.Context, dept uuid.UUID) ([]Schedule, error) {
	rows, err := s.q.ListSchedules(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	out := make([]Schedule, len(rows))
	for i, r := range rows {
		out[i] = s.toSchedule(recurringdb.RecurringSchedule{
			ID: r.ID, DepartmentID: r.DepartmentID, TemplateID: r.TemplateID, Rrule: r.Rrule, Timezone: r.Timezone,
			StartsAt: r.StartsAt, NextRunAt: r.NextRunAt, LastRunAt: r.LastRunAt, LastResult: r.LastResult,
			LastTicketID: r.LastTicketID, Active: r.Active, SkipIfOpen: r.SkipIfOpen,
		}, r.TemplateName, r.LastTicketNumber)
	}
	return out, nil
}

// GetSchedule returns one schedule.
func (s *Service) GetSchedule(ctx context.Context, dept, id uuid.UUID) (Schedule, error) {
	r, err := s.q.GetSchedule(ctx, recurringdb.GetScheduleParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	if err != nil {
		return Schedule{}, fmt.Errorf("get schedule: %w", err)
	}
	return s.toSchedule(recurringdb.RecurringSchedule{
		ID: r.ID, DepartmentID: r.DepartmentID, TemplateID: r.TemplateID, Rrule: r.Rrule, Timezone: r.Timezone,
		StartsAt: r.StartsAt, NextRunAt: r.NextRunAt, LastRunAt: r.LastRunAt, LastResult: r.LastResult,
		LastTicketID: r.LastTicketID, Active: r.Active, SkipIfOpen: r.SkipIfOpen,
	}, r.TemplateName, r.LastTicketNumber), nil
}

// Preview returns the first runs of a rule after now, without saving
// anything, so the UI can show what an RRULE means before it's saved.
func (s *Service) Preview(ctx context.Context, rule, tz, startsAt string) ([]time.Time, error) {
	if tz == "" {
		loc, err := s.tz(ctx)
		if err != nil {
			return nil, err
		}
		tz = loc.String()
	}
	p, fe := parseTiming(rule, tz, time.Time{}, &startsAt)
	if fe != nil {
		return nil, fe
	}
	out := p.rule.Upcoming(s.now(), UpcomingCount)
	for i := range out {
		out[i] = out[i].In(p.loc)
	}
	return out, nil
}

// CreateSchedule adds a schedule. Its first run is the first occurrence
// after now (never one in the past).
func (s *Service) CreateSchedule(ctx context.Context, actor audit.Actor, dept uuid.UUID, p SchedulePatch) (Schedule, error) {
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
		return Schedule{}, err
	}
	if p.Timezone == nil || *p.Timezone == "" {
		loc, err := s.tz(ctx)
		if err != nil {
			return Schedule{}, err
		}
		tz := loc.String()
		p.Timezone = &tz
	}
	row := recurringdb.RecurringSchedule{
		ID: uuid.Must(uuid.NewV7()), DepartmentID: dept, TemplateID: *p.Template,
		Rrule: *p.Rule, Timezone: *p.Timezone, Active: true,
	}
	if p.Active != nil {
		row.Active = *p.Active
	}
	if p.SkipIfOpen != nil {
		row.SkipIfOpen = *p.SkipIfOpen
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := s.requireTemplate(ctx, q, dept, row.TemplateID); err != nil {
			return err
		}
		if err := s.retime(&row, p.StartsAt); err != nil {
			return err
		}
		if err := q.InsertSchedule(ctx, recurringdb.InsertScheduleParams{
			ID: row.ID, DepartmentID: dept, TemplateID: row.TemplateID, Rrule: row.Rrule, Timezone: row.Timezone,
			StartsAt: row.StartsAt, NextRunAt: row.NextRunAt, Active: row.Active, SkipIfOpen: row.SkipIfOpen,
		}); err != nil {
			return fmt.Errorf("insert schedule: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.schedule_created", TargetType: "recurring_schedule", TargetID: row.ID,
			Details: scheduleDetails(dept, row),
		})
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.GetSchedule(ctx, dept, row.ID)
}

// UpdateSchedule changes a schedule. Changing its timing, or turning it
// back on, recomputes the next run from now: runs missed while it was
// paused are not caught up.
func (s *Service) UpdateSchedule(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, p SchedulePatch) (Schedule, error) {
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetSchedule(ctx, recurringdb.GetScheduleParams{ID: id, DepartmentID: dept})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load schedule: %w", err)
		}
		row := recurringdb.RecurringSchedule{
			ID: id, DepartmentID: dept, TemplateID: cur.TemplateID, Rrule: cur.Rrule, Timezone: cur.Timezone,
			StartsAt: cur.StartsAt, NextRunAt: cur.NextRunAt, Active: cur.Active, SkipIfOpen: cur.SkipIfOpen,
		}
		retime := false
		if p.Template != nil && *p.Template != row.TemplateID {
			if err := s.requireTemplate(ctx, q, dept, *p.Template); err != nil {
				return err
			}
			row.TemplateID = *p.Template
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
		if p.SkipIfOpen != nil {
			row.SkipIfOpen = *p.SkipIfOpen
		}
		if retime {
			if err := s.retime(&row, p.StartsAt); err != nil {
				return err
			}
		}
		if err := q.UpdateSchedule(ctx, recurringdb.UpdateScheduleParams{
			ID: id, DepartmentID: dept, TemplateID: row.TemplateID, Rrule: row.Rrule, Timezone: row.Timezone,
			StartsAt: row.StartsAt, NextRunAt: row.NextRunAt, Active: row.Active, SkipIfOpen: row.SkipIfOpen,
		}); err != nil {
			return fmt.Errorf("update schedule: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.schedule_updated", TargetType: "recurring_schedule", TargetID: id,
			Details: scheduleDetails(dept, row),
		})
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.GetSchedule(ctx, dept, id)
}

// retime validates the schedule's timing and sets its next run.
func (s *Service) retime(row *recurringdb.RecurringSchedule, startLocal *string) error {
	p, fe := parseTiming(row.Rrule, row.Timezone, row.StartsAt, startLocal)
	if fe != nil {
		return fe
	}
	row.StartsAt = p.start
	row.NextRunAt = nil
	if !row.Active {
		return nil
	}
	next, ok := p.rule.After(s.now())
	if !ok {
		return validate.FieldErrors{"rrule": "has no runs after now"}
	}
	row.NextRunAt = &next
	return nil
}

func (s *Service) requireTemplate(ctx context.Context, q *recurringdb.Queries, dept, id uuid.UUID) error {
	_, err := q.GetTemplate(ctx, recurringdb.GetTemplateParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return validate.FieldErrors{"template_id": "must be a template in this department"}
	}
	if err != nil {
		return fmt.Errorf("check template: %w", err)
	}
	return nil
}

func scheduleDetails(dept uuid.UUID, r recurringdb.RecurringSchedule) map[string]any {
	return map[string]any{
		"department_id": dept, "template_id": r.TemplateID, "rrule": r.Rrule, "timezone": r.Timezone,
		"active": r.Active, "skip_if_open": r.SkipIfOpen,
	}
}

// DeleteSchedule removes a schedule. Its tickets keep everything but the
// link.
func (s *Service) DeleteSchedule(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.DeleteSchedule(ctx, recurringdb.DeleteScheduleParams{ID: id, DepartmentID: dept})
		if err != nil {
			return fmt.Errorf("delete schedule: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "recurring.schedule_deleted", TargetType: "recurring_schedule", TargetID: id,
			Details: map[string]any{"department_id": dept},
		})
	})
}

// ---- Scheduler ----

// RunResult counts what one scheduler pass did.
type RunResult struct {
	Created int
	Skipped int
	Failed  int
	// Missed counts standard changes whose window passed unraised.
	Missed int
}

// RunDue raises tickets for every schedule that is due, each in its own
// transaction that also advances the schedule, so a ticket is raised at
// most once per run whatever crashes. Only one process runs it per
// database (the instance lock), and each run holds the write lock.
//
// A run that was missed (the server was down) raises one ticket flagged
// as a catch-up, never a burst, and the schedule moves on to its next
// future run.
func (s *Service) RunDue(ctx context.Context) (RunResult, error) {
	var res RunResult
	// Never empty: sqlc renders an empty slice as NULL, and NOT IN (NULL)
	// matches nothing. uuid.Nil is no schedule's ID.
	failed := []uuid.UUID{uuid.Nil}
	for range maxPerRun {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		var (
			id   uuid.UUID
			done bool
		)
		err := s.db.InTx(ctx, func(tx *sql.Tx) error {
			row, err := s.q.WithTx(tx).LockDueSchedule(ctx, recurringdb.LockDueScheduleParams{Now: s.now(), Exclude: failed})
			if errors.Is(err, sql.ErrNoRows) {
				done = true
				return nil
			}
			if err != nil {
				return fmt.Errorf("find due schedule: %w", err)
			}
			id = row.ID
			return s.runOne(ctx, tx, row, &res)
		})
		if done {
			break
		}
		if err != nil {
			if id == uuid.Nil {
				return res, err
			}
			// One broken schedule mustn't hold up the rest. It stays due,
			// so it is retried next pass.
			s.log.Error("recurring schedule failed", "schedule_id", id, "err", err)
			res.Failed++
			failed = append(failed, id)
		}
	}
	return res, s.runDueChanges(ctx, &res)
}

func (s *Service) runOne(ctx context.Context, tx *sql.Tx, row recurringdb.LockDueScheduleRow, res *RunResult) error {
	q := s.q.WithTx(tx)
	now := s.now()
	p, fe := parseTiming(row.Rrule, row.Timezone, row.StartsAt, nil)
	if fe != nil {
		// Saved rules were checked, so this means the time zone database
		// changed under us. Stop rather than fail every minute.
		s.log.Error("recurring schedule has an invalid rule; deactivating", "schedule_id", row.ID, "err", fe)
		return q.DeactivateSchedule(ctx, row.ID)
	}

	due := *row.NextRunAt
	missed, latest := p.rule.Missed(due, now, missedLimit)
	scheduledFor := due
	if missed > 0 {
		scheduledFor = latest
	}
	catchUp := missed > 0 || now.Sub(due) > catchUpGrace
	next, more := p.rule.After(now)

	result := "created"
	var ticketID uuid.NullUUID
	skip := false
	if row.SkipIfOpen {
		open, err := q.ScheduleHasOpenTicket(ctx, uuid.NullUUID{UUID: row.ID, Valid: true})
		if err != nil {
			return fmt.Errorf("check open tickets: %w", err)
		}
		skip = open
	}
	if skip {
		result = "skipped"
		res.Skipped++
	} else {
		in := tickets.ScheduledInput{
			DepartmentID: row.DepartmentID, TemplateID: row.TemplateID, ScheduleID: row.ID,
			Title: row.Title, Description: row.DescriptionMd, Requester: row.RequesterID,
			Assignee: ptrID(row.AssigneeID), Category: ptrID(row.CategoryID),
			Impact: tickets.LevelFromNum(row.Impact), Urgency: tickets.LevelFromNum(row.Urgency),
			CatchUp: catchUp,
			Details: map[string]any{"scheduled_for": scheduledFor.UTC()},
		}
		if catchUp {
			in.Details["missed_runs"] = missed + 1
		}
		if row.Priority != nil {
			pr := tickets.PriorityFromNum(*row.Priority)
			in.Priority = &pr
		}
		if row.DueAfterHours != nil {
			d := now.Add(time.Duration(*row.DueAfterHours) * time.Hour)
			in.DueAt = &d
		}
		tags, err := q.TemplateTags(ctx, recurringdb.TemplateTagsParams{DepartmentID: row.DepartmentID, TemplateIds: []uuid.UUID{row.TemplateID}})
		if err != nil {
			return fmt.Errorf("load template tags: %w", err)
		}
		for _, tg := range tags {
			in.Tags = append(in.Tags, tg.TagID)
		}
		t, err := s.tickets.CreateScheduled(ctx, tx, in)
		if err != nil {
			return err
		}
		ticketID = uuid.NullUUID{UUID: t.ID, Valid: true}
		res.Created++
	}

	var nextAt *time.Time
	if more {
		nextAt = &next
	}
	if err := q.AdvanceSchedule(ctx, recurringdb.AdvanceScheduleParams{
		ID: row.ID, NextRunAt: nextAt, Active: more, LastRunAt: &now, LastResult: &result, LastTicketID: ticketID,
	}); err != nil {
		return fmt.Errorf("advance schedule: %w", err)
	}
	return nil
}
