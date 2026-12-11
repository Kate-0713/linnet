// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sla_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/calendar"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

func ptr[T any](v T) *T { return &v }

func weekdays(from, to int) *calendar.Week {
	var w calendar.Week
	for d := time.Monday; d <= time.Friday; d++ {
		w[d] = []calendar.Interval{{Start: from, End: to}}
	}
	return &w
}

func fieldErr(t *testing.T, err error, field string) {
	t.Helper()
	var fe validate.FieldErrors
	if !errors.As(err, &fe) || fe[field] == "" {
		t.Errorf("err = %v, want a field error on %s", err, field)
	}
}

type env struct {
	svc   *sla.Service
	actor audit.Actor
	exec  func(q string, args ...any)
}

func newEnv(t *testing.T) env {
	t.Helper()
	db := storetest.New(t)
	user := uuid.Must(uuid.NewV7())
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'admin', 'Admin')`, user)
	now := func() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) }
	return env{svc: sla.NewService(db, now), actor: audit.Actor{UserID: user, Username: "admin"}, exec: exec}
}

func office() sla.CalendarInput {
	return sla.CalendarInput{
		Name: ptr(" Office hours "), Timezone: ptr("Europe/London"), Hours: weekdays(540, 1050),
		Regions:  &[]calendar.Region{calendar.EnglandWales},
		Closures: &[]sla.Closure{{Date: calendar.Date{Month: time.December, Day: 24}, Name: "Christmas Eve"}},
	}
}

func TestCalendars(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, err := e.svc.CreateCalendar(ctx, e.actor, office())
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Office hours" || c.Timezone != "Europe/London" || len(c.Hours[time.Monday]) != 1 || len(c.Closures) != 1 {
		t.Errorf("created = %+v", c)
	}

	t.Run("rejects", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			in    sla.CalendarInput
			field string
		}{
			{"duplicate name", sla.CalendarInput{Name: ptr("OFFICE HOURS"), Timezone: ptr("UTC"), Hours: weekdays(0, 60)}, "name"},
			{"no name", sla.CalendarInput{Name: ptr(" "), Timezone: ptr("UTC"), Hours: weekdays(0, 60)}, "name"},
			{"bad zone", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("Mars/Olympus"), Hours: weekdays(0, 60)}, "timezone"},
			{"Local", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("Local"), Hours: weekdays(0, 60)}, "timezone"},
			{"no hours", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("UTC"), Hours: &calendar.Week{}}, "hours"},
			{"backwards hours", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("UTC"), Hours: weekdays(600, 500)}, "hours"},
			{"unknown region", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("UTC"), Hours: weekdays(0, 60), Regions: &[]calendar.Region{"wales"}}, "regions"},
			{"repeated region", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("UTC"), Hours: weekdays(0, 60), Regions: &[]calendar.Region{calendar.Scotland, calendar.Scotland}}, "regions"},
			{"unnamed closure", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("UTC"), Hours: weekdays(0, 60), Closures: &[]sla.Closure{{Date: calendar.Date{Year: 2026, Month: 6, Day: 1}}}}, "closures"},
			{"impossible closure", sla.CalendarInput{Name: ptr("x"), Timezone: ptr("UTC"), Hours: weekdays(0, 60), Closures: &[]sla.Closure{{Date: calendar.Date{Year: 2026, Month: 2, Day: 30}, Name: "x"}}}, "closures"},
		} {
			_, err := e.svc.CreateCalendar(ctx, e.actor, tc.in)
			t.Run(tc.name, func(t *testing.T) { fieldErr(t, err, tc.field) })
		}
	})

	t.Run("update", func(t *testing.T) {
		got, err := e.svc.UpdateCalendar(ctx, e.actor, c.ID, sla.CalendarInput{Hours: weekdays(480, 1080)})
		if err != nil || got.Hours[time.Friday][0] != (calendar.Interval{Start: 480, End: 1080}) || got.Name != "Office hours" {
			t.Errorf("update = %+v, %v", got, err)
		}
		if _, err := e.svc.UpdateCalendar(ctx, e.actor, uuid.Must(uuid.NewV7()), sla.CalendarInput{}); !errors.Is(err, sla.ErrNotFound) {
			t.Errorf("unknown: %v", err)
		}
	})

	t.Run("upcoming closed days", func(t *testing.T) {
		got, _ := e.svc.GetCalendar(ctx, c.ID)
		var lines []string
		for _, h := range got.Upcoming(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), 30) {
			lines = append(lines, h.Date.Format("01-02")+" "+h.Name)
		}
		want := []string{"12-24 Christmas Eve", "12-25 Christmas Day", "12-28 Boxing Day (substitute day)", "01-01 New Year’s Day"}
		if !slices.Equal(lines, want) {
			t.Errorf("upcoming = %q", lines)
		}
	})

	t.Run("departments", func(t *testing.T) {
		dept := uuid.Must(uuid.NewV7())
		e.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT')`, dept)
		cal, err := e.svc.ForDepartment(ctx, dept)
		if err != nil || !cal.Open(time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)) {
			t.Errorf("no calendar: want round the clock, got %v", err)
		}
		e.exec(`UPDATE departments SET business_calendar_id = ? WHERE id = ?`, c.ID, dept)
		cal, err = e.svc.ForDepartment(ctx, dept)
		if err != nil || cal.Open(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)) || !cal.Open(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("office calendar: Sunday open or Monday closed (%v)", err)
		}
		if _, err := e.svc.ForDepartment(ctx, uuid.Must(uuid.NewV7())); !errors.Is(err, sla.ErrNotFound) {
			t.Errorf("unknown department: %v", err)
		}
		if got, _ := e.svc.GetCalendar(ctx, c.ID); got.Departments != 1 {
			t.Errorf("departments = %d", got.Departments)
		}
		if err := e.svc.DeleteCalendar(ctx, e.actor, c.ID); !errors.Is(err, sla.ErrInUse) {
			t.Errorf("delete in use: %v", err)
		}
		e.exec(`UPDATE departments SET business_calendar_id = NULL WHERE id = ?`, dept)
		if err := e.svc.DeleteCalendar(ctx, e.actor, c.ID); err != nil {
			t.Errorf("delete: %v", err)
		}
		if _, err := e.svc.GetCalendar(ctx, c.ID); !errors.Is(err, sla.ErrNotFound) {
			t.Errorf("after delete: %v", err)
		}
	})
}
