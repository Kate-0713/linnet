// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sla is service-level agreements: business calendars (this file),
// SLA policies and the timers they put on tickets (ADR 16).
package sla

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/calendar"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/sla/sladb"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrNotFound means no such calendar.
	ErrNotFound = errors.New("sla: not found")
	// ErrInUse means a department (or policy) still uses the calendar.
	ErrInUse = errors.New("sla: calendar is in use")
)

// Limits.
const (
	MaxClosures      = 200
	MaxClosureName   = 100
	MaxIntervalsADay = 6
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	sladb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service implements business calendars (and, later, policies and timers).
type Service struct {
	db     DB
	q      *sladb.Queries
	now    func() time.Time
	outbox *outbox.Publisher
}

// NewService returns a Service. now may be nil for the real clock.
func NewService(db DB, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: sladb.New(db), now: now, outbox: outbox.NewPublisher(now)}
}

// Closure is one of the organisation's own closed days.
type Closure struct {
	Date calendar.Date `json:"date"`
	Name string        `json:"name"`
}

// MarshalJSON stores the date as "2026-06-12" or "--12-24".
func (c Closure) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Date string `json:"date"`
		Name string `json:"name"`
	}{c.Date.String(), c.Name})
}

// UnmarshalJSON reads what MarshalJSON writes.
func (c *Closure) UnmarshalJSON(b []byte) error {
	var raw struct {
		Date string `json:"date"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	d, err := calendar.ParseDate(raw.Date)
	if err != nil {
		return err
	}
	c.Date, c.Name = d, raw.Name
	return nil
}

// Calendar is a stored business calendar.
type Calendar struct {
	ID          uuid.UUID
	Name        string
	Timezone    string
	Hours       calendar.Week
	Regions     []calendar.Region
	Closures    []Closure
	Departments int // how many use it
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Build makes the arithmetic calendar.
func (c Calendar) Build() (*calendar.Calendar, error) {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("calendar %s: %w", c.ID, err)
	}
	return calendar.New(loc, c.Hours, c.holidays())
}

func (c Calendar) holidays() calendar.HolidaySet {
	h := calendar.HolidaySet{Regions: c.Regions}
	for _, x := range c.Closures {
		h.Dates = append(h.Dates, x.Date)
	}
	return h
}

// Upcoming lists the closed days from the local date of from, for days
// days, with their names: built-in holidays and the organisation's own.
func (c Calendar) Upcoming(from time.Time, days int) []calendar.Holiday {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		loc = time.UTC
	}
	y, m, d := from.In(loc).Date()
	var out []calendar.Holiday
	for i := 0; i < days; i++ {
		t := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC)
		ty, tm, td := t.Date()
		var names []string
		for _, x := range c.Closures {
			if x.Date.Month == tm && x.Date.Day == td && (x.Date.Year == 0 || x.Date.Year == ty) {
				names = append(names, x.Name)
			}
		}
		for _, r := range c.Regions {
			for _, h := range calendar.RegionHolidays(r, ty) {
				if h.Date.Equal(t) && !slices.Contains(names, h.Name) {
					names = append(names, h.Name)
				}
			}
		}
		if len(names) > 0 {
			out = append(out, calendar.Holiday{Date: t, Name: strings.Join(names, "; ")})
		}
	}
	return out
}

// CalendarInput is a new calendar, or changes to one (nil: unchanged).
type CalendarInput struct {
	Name     *string
	Timezone *string
	Hours    *calendar.Week
	Regions  *[]calendar.Region
	Closures *[]Closure
}

func (in CalendarInput) apply(c *Calendar) {
	if in.Name != nil {
		c.Name = strings.TrimSpace(*in.Name)
	}
	if in.Timezone != nil {
		c.Timezone = *in.Timezone
	}
	if in.Hours != nil {
		c.Hours = *in.Hours
	}
	if in.Regions != nil {
		c.Regions = *in.Regions
	}
	if in.Closures != nil {
		c.Closures = *in.Closures
	}
}

func checkCalendar(c *Calendar) error {
	f := validate.FieldErrors{}
	if !validate.NonBlank(c.Name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	if _, err := time.LoadLocation(c.Timezone); c.Timezone == "" || c.Timezone == "Local" || err != nil {
		f.Add("timezone", "must be an IANA time zone such as Europe/London")
	}
	for _, day := range c.Hours {
		if len(day) > MaxIntervalsADay {
			f.Add("hours", fmt.Sprintf("at most %d stretches of hours a day", MaxIntervalsADay))
			break
		}
	}
	if f["hours"] == "" {
		switch err := c.Hours.Validate(); {
		case errors.Is(err, calendar.ErrNoHours):
			f.Add("hours", "needs some business hours in the week")
		case err != nil:
			f.Add("hours", "each day's hours must run forwards, in order, without overlapping")
		}
	}
	seen := map[calendar.Region]bool{}
	for _, r := range c.Regions {
		if !r.Valid() || seen[r] {
			f.Add("regions", "unknown or repeated holiday region")
			break
		}
		seen[r] = true
	}
	if len(c.Closures) > MaxClosures {
		f.Add("closures", fmt.Sprintf("at most %d", MaxClosures))
	}
	for i := range c.Closures {
		x := &c.Closures[i]
		x.Name = strings.TrimSpace(x.Name)
		if !x.Date.Valid() || !validate.NonBlank(x.Name, MaxClosureName) {
			f.Add("closures", fmt.Sprintf("each needs a real date and a name (at most %d characters)", MaxClosureName))
			break
		}
	}
	slices.SortFunc(c.Closures, func(a, b Closure) int { return strings.Compare(sortKey(a.Date), sortKey(b.Date)) })
	return f.Err()
}

func sortKey(d calendar.Date) string { return fmt.Sprintf("%02d-%02d-%04d", d.Month, d.Day, d.Year) }

func encodeHours(w calendar.Week) store.JSON {
	out := make([][][2]int, 7)
	for d, day := range w {
		out[d] = [][2]int{}
		for _, iv := range day {
			out[d] = append(out[d], [2]int{iv.Start, iv.End})
		}
	}
	b, _ := json.Marshal(out)
	return b
}

func decodeHours(b []byte) (calendar.Week, error) {
	var raw [][][2]int
	if err := json.Unmarshal(b, &raw); err != nil || len(raw) != 7 {
		return calendar.Week{}, fmt.Errorf("bad stored hours: %w", err)
	}
	var w calendar.Week
	for d, day := range raw {
		for _, p := range day {
			w[d] = append(w[d], calendar.Interval{Start: p[0], End: p[1]})
		}
	}
	return w, nil
}

func fromRow(id uuid.UUID, name, tz string, hours store.JSON, regions store.StringList, dates store.JSON, depts int64, created, updated time.Time) (Calendar, error) {
	w, err := decodeHours(hours)
	if err != nil {
		return Calendar{}, err
	}
	c := Calendar{ID: id, Name: name, Timezone: tz, Hours: w, Departments: int(depts), CreatedAt: created, UpdatedAt: updated}
	for _, r := range regions {
		c.Regions = append(c.Regions, calendar.Region(r))
	}
	if err := json.Unmarshal(dates, &c.Closures); err != nil {
		return Calendar{}, fmt.Errorf("bad stored closures: %w", err)
	}
	return c, nil
}

func regionStrings(rs []calendar.Region) store.StringList {
	out := store.StringList{}
	for _, r := range rs {
		out = append(out, string(r))
	}
	return out
}

func encodeClosures(cs []Closure) store.JSON {
	if cs == nil {
		cs = []Closure{}
	}
	b, _ := json.Marshal(cs)
	return b
}

// Calendars lists the business calendars.
func (s *Service) Calendars(ctx context.Context) ([]Calendar, error) {
	rows, err := s.q.ListCalendars(ctx)
	if err != nil {
		return nil, fmt.Errorf("list calendars: %w", err)
	}
	out := make([]Calendar, 0, len(rows))
	for _, r := range rows {
		c, err := fromRow(r.ID, r.Name, r.Timezone, r.Hours, r.Regions, r.Dates, r.Departments, r.CreatedAt, r.UpdatedAt)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// GetCalendar returns one calendar.
func (s *Service) GetCalendar(ctx context.Context, id uuid.UUID) (Calendar, error) {
	return s.getCalendar(ctx, s.q, id)
}

func (s *Service) getCalendar(ctx context.Context, q *sladb.Queries, id uuid.UUID) (Calendar, error) {
	r, err := q.GetCalendar(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Calendar{}, ErrNotFound
	}
	if err != nil {
		return Calendar{}, fmt.Errorf("get calendar: %w", err)
	}
	return fromRow(r.ID, r.Name, r.Timezone, r.Hours, r.Regions, r.Dates, r.Departments, r.CreatedAt, r.UpdatedAt)
}

func nameClash(err error) error {
	if store.UniqueTarget(err) == "business_calendars_name_key" {
		return validate.FieldErrors{"name": "is already used by another calendar"}
	}
	return fmt.Errorf("save calendar: %w", err)
}

// CreateCalendar adds a calendar (system admins).
func (s *Service) CreateCalendar(ctx context.Context, actor audit.Actor, in CalendarInput) (Calendar, error) {
	c := Calendar{ID: uuid.Must(uuid.NewV7())}
	in.apply(&c)
	if err := checkCalendar(&c); err != nil {
		return Calendar{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).InsertCalendar(ctx, sladb.InsertCalendarParams{
			ID: c.ID, Name: c.Name, Timezone: c.Timezone, Hours: encodeHours(c.Hours),
			Regions: regionStrings(c.Regions), Dates: encodeClosures(c.Closures),
		}); err != nil {
			return nameClash(err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "calendar.created", TargetType: "business_calendar", TargetID: c.ID,
			Details: map[string]any{"name": c.Name},
		})
	})
	if err != nil {
		return Calendar{}, err
	}
	return s.GetCalendar(ctx, c.ID)
}

// UpdateCalendar changes a calendar (system admins). Open SLA clocks use
// the new hours from now on.
func (s *Service) UpdateCalendar(ctx context.Context, actor audit.Actor, id uuid.UUID, in CalendarInput) (Calendar, error) {
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		c, err := s.getCalendar(ctx, q, id)
		if err != nil {
			return err
		}
		in.apply(&c)
		if err := checkCalendar(&c); err != nil {
			return err
		}
		if _, err := q.UpdateCalendar(ctx, sladb.UpdateCalendarParams{
			ID: id, Name: c.Name, Timezone: c.Timezone, Hours: encodeHours(c.Hours),
			Regions: regionStrings(c.Regions), Dates: encodeClosures(c.Closures),
		}); err != nil {
			return nameClash(err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "calendar.updated", TargetType: "business_calendar", TargetID: id,
			Details: map[string]any{"name": c.Name},
		})
	})
	if err != nil {
		return Calendar{}, err
	}
	// Running clocks on this calendar get new deadlines now.
	if _, err := s.Recompute(ctx); err != nil {
		return Calendar{}, err
	}
	return s.GetCalendar(ctx, id)
}

// DeleteCalendar removes a calendar no department or policy uses.
func (s *Service) DeleteCalendar(ctx context.Context, actor audit.Actor, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		c, err := s.getCalendar(ctx, q, id)
		if err != nil {
			return err
		}
		if c.Departments > 0 {
			return ErrInUse
		}
		if n, err := q.CalendarPolicies(ctx, uuid.NullUUID{UUID: id, Valid: true}); err != nil {
			return fmt.Errorf("count policies: %w", err)
		} else if n > 0 {
			return ErrInUse
		}
		if _, err := q.DeleteCalendar(ctx, id); err != nil {
			if store.ConstraintOf(err) == store.ForeignKey {
				return ErrInUse
			}
			return fmt.Errorf("delete calendar: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "calendar.deleted", TargetType: "business_calendar", TargetID: id,
			Details: map[string]any{"name": c.Name},
		})
	})
}

// ForDepartment is the calendar a department's SLA clocks count: its
// business calendar, or round the clock if it has none.
func (s *Service) ForDepartment(ctx context.Context, dept uuid.UUID) (*calendar.Calendar, error) {
	id, err := s.q.DepartmentCalendarID(ctx, dept)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("department calendar: %w", err)
	}
	if !id.Valid {
		return calendar.Always(time.UTC), nil
	}
	c, err := s.GetCalendar(ctx, id.UUID)
	if err != nil {
		return nil, err
	}
	return c.Build()
}
