// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"errors"
	"math/rand/v2"
	"testing"
	"time"
)

var london = mustLoad("Europe/London")

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

func hm(s string) int {
	t, err := time.Parse("15:04", s)
	if err != nil {
		panic(err)
	}
	return t.Hour()*60 + t.Minute()
}

func iv(from, to string) Interval {
	end := MinutesPerDay
	if to != "24:00" {
		end = hm(to)
	}
	return Interval{hm(from), end}
}

// officeWeek is Monday to Friday 09:00-17:30 with a lunch hour, and
// Saturday morning.
func officeWeek() Week {
	var w Week
	for d := time.Monday; d <= time.Friday; d++ {
		w[d] = []Interval{iv("09:00", "12:30"), iv("13:30", "17:30")}
	}
	w[time.Saturday] = []Interval{iv("09:00", "12:00")}
	return w
}

func office(t *testing.T) *Calendar {
	t.Helper()
	c, err := New(london, officeWeek(), HolidaySet{Regions: []Region{EnglandWales}, Dates: []Date{{0, time.December, 24}}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// at is a London wall-clock time.
func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, london)
	if err != nil {
		panic(err)
	}
	return t
}

func TestValidate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		w    Week
		want error
	}{
		"empty":         {Week{}, ErrNoHours},
		"backwards":     {Week{1: {{600, 540}}}, ErrBadInterval},
		"zero length":   {Week{1: {{540, 540}}}, ErrBadInterval},
		"past midnight": {Week{1: {{540, 1441}}}, ErrBadInterval},
		"negative":      {Week{1: {{-1, 60}}}, ErrBadInterval},
		"overlapping":   {Week{1: {{540, 720}, {700, 800}}}, ErrBadInterval},
		"touching":      {Week{1: {{540, 720}, {720, 800}}}, ErrBadInterval},
		"out of order":  {Week{1: {{800, 900}, {540, 720}}}, ErrBadInterval},
		"fine":          {officeWeek(), nil},
		"to midnight":   {Week{6: {{0, 1440}}}, nil},
	} {
		if err := tc.w.Validate(); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if _, err := New(nil, officeWeek(), nil); err == nil {
		t.Error("New without a time zone")
	}
}

func TestOpen(t *testing.T) {
	t.Parallel()
	c := office(t)
	for _, tc := range []struct {
		at   string
		want bool
	}{
		{"2026-12-14 08:59", false}, // Monday
		{"2026-12-14 09:00", true},
		{"2026-12-14 12:29", true},
		{"2026-12-14 12:30", false}, // lunch: ends are exclusive
		{"2026-12-14 13:30", true},
		{"2026-12-14 17:30", false},
		{"2026-12-19 11:59", true},  // Saturday morning
		{"2026-12-19 12:00", false}, // Saturday afternoon
		{"2026-12-20 10:00", false}, // Sunday
		{"2026-12-24 10:00", false}, // yearly closure (Thursday)
		{"2026-12-28 10:00", false}, // Boxing Day substitute
		{"2026-12-29 10:00", true},
	} {
		if got := c.Open(at(tc.at)); got != tc.want {
			t.Errorf("Open(%s) = %v, want %v", tc.at, got, tc.want)
		}
	}
}

func TestElapsed(t *testing.T) {
	t.Parallel()
	c := office(t)
	always := Always(london)
	for _, tc := range []struct {
		name     string
		cal      *Calendar
		from, to string
		want     time.Duration
	}{
		{"within a morning", c, "2026-12-14 09:15", "2026-12-14 10:45", 90 * time.Minute},
		{"over lunch", c, "2026-12-14 12:00", "2026-12-14 14:00", time.Hour},
		{"overnight", c, "2026-12-14 17:00", "2026-12-15 09:30", time.Hour},
		{"a whole day", c, "2026-12-14 00:00", "2026-12-15 00:00", 7*time.Hour + 30*time.Minute},
		{"over a weekend", c, "2026-12-18 17:00", "2026-12-21 09:30", 30*time.Minute + 3*time.Hour + 30*time.Minute},
		{"over Christmas", c, "2026-12-23 17:00", "2026-12-29 09:30", 30*time.Minute + 3*time.Hour + 30*time.Minute},
		{"backwards", c, "2026-12-14 12:00", "2026-12-14 10:00", 0},
		{"all closed", c, "2026-12-20 00:00", "2026-12-20 23:59", 0},
		// DST: a 24/7 calendar counts real time, so the spring-forward day
		// is 23 hours and the fall-back day 25.
		{"spring forward, 24/7", always, "2026-03-29 00:00", "2026-03-30 00:00", 23 * time.Hour},
		{"fall back, 24/7", always, "2026-10-25 00:00", "2026-10-26 00:00", 25 * time.Hour},
		// Office hours are wall-clock: a Monday after the change is still
		// 7½ hours.
		{"after spring forward", c, "2026-03-30 00:00", "2026-03-31 00:00", 7*time.Hour + 30*time.Minute},
	} {
		if got := tc.cal.Elapsed(at(tc.from), at(tc.to)); got != tc.want {
			t.Errorf("%s: Elapsed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Hours that cross the hour the clocks skip are an hour shorter.
func TestNightShiftAcrossDST(t *testing.T) {
	t.Parallel()
	var w Week
	for d := range w {
		w[d] = []Interval{iv("00:00", "06:00")}
	}
	c, err := New(london, w, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Elapsed(at("2026-03-29 00:00"), at("2026-03-29 12:00")); got != 5*time.Hour {
		t.Errorf("spring forward: %v, want 5h", got)
	}
	if got := c.Elapsed(at("2026-10-25 00:00"), at("2026-10-25 12:00")); got != 7*time.Hour {
		t.Errorf("fall back: %v, want 7h", got)
	}
}

func TestAdd(t *testing.T) {
	t.Parallel()
	c := office(t)
	for _, tc := range []struct {
		name  string
		start string
		d     time.Duration
		want  string
	}{
		{"same morning", "2026-12-14 09:00", 2 * time.Hour, "2026-12-14 11:00"},
		{"skips lunch", "2026-12-14 12:00", time.Hour, "2026-12-14 14:00"},
		{"ends exactly at close", "2026-12-14 16:30", time.Hour, "2026-12-14 17:30"},
		{"rolls to the next day", "2026-12-14 17:00", time.Hour, "2026-12-15 09:30"},
		{"raised at night", "2026-12-14 22:00", 30 * time.Minute, "2026-12-15 09:30"},
		{"raised Sunday", "2026-12-20 10:00", 4 * time.Hour, "2026-12-21 14:00"},
		{"over Christmas: Saturday 26th is open; its holiday moved to the 28th", "2026-12-23 17:00", 2 * time.Hour, "2026-12-26 10:30"},
		{"over the substitute day", "2026-12-26 11:00", 2 * time.Hour, "2026-12-29 10:00"},
		{"zero", "2026-12-20 10:00", 0, "2026-12-20 10:00"},
		{"a working week and Saturday", "2026-12-07 09:00", 5*(7*time.Hour+30*time.Minute) + 3*time.Hour, "2026-12-12 12:00"},
	} {
		got, ok := c.Add(at(tc.start), tc.d)
		if !ok || !got.Equal(at(tc.want)) {
			t.Errorf("%s: Add = %v (%v), want %s", tc.name, got.In(london), ok, tc.want)
		}
	}
}

func TestNextOpen(t *testing.T) {
	t.Parallel()
	c := office(t)
	for start, want := range map[string]string{
		"2026-12-14 10:00": "2026-12-14 10:00",
		"2026-12-14 12:45": "2026-12-14 13:30",
		"2026-12-19 12:00": "2026-12-21 09:00",
		"2026-12-23 18:00": "2026-12-26 09:00", // Boxing Day is a Saturday; the substitute is the 28th
	} {
		got, ok := c.NextOpen(at(start))
		if !ok || !got.Equal(at(want)) {
			t.Errorf("NextOpen(%s) = %v, want %s", start, got.In(london), want)
		}
	}
}

type allClosed struct{}

func (allClosed) Closed(int, time.Month, int) bool { return true }

func TestNoBusinessHoursEver(t *testing.T) {
	t.Parallel()
	c, err := New(london, officeWeek(), allClosed{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Add(at("2026-12-14 09:00"), time.Hour); ok {
		t.Error("Add found business hours")
	}
	if _, ok := c.NextOpen(at("2026-12-14 09:00")); ok {
		t.Error("NextOpen found business hours")
	}
}

// Add and Elapsed agree, across DST changes, holidays and odd hours.
func TestAddElapsedAgree(t *testing.T) {
	t.Parallel()
	cals := map[string]*Calendar{"office": office(t), "always": Always(london)}
	var night Week
	for d := range night {
		night[d] = []Interval{iv("00:30", "02:30"), iv("22:00", "24:00")}
	}
	nc, err := New(london, night, HolidaySet{Regions: []Region{Scotland}})
	if err != nil {
		t.Fatal(err)
	}
	cals["nights"] = nc
	r := rand.New(rand.NewPCG(1, 2))
	base := at("2026-01-01 00:00")
	for name, c := range cals {
		for i := 0; i < 2000; i++ {
			start := base.Add(time.Duration(r.Int64N(int64(730 * 24 * time.Hour))))
			d := time.Duration(r.Int64N(int64(300 * time.Hour))).Truncate(time.Second)
			end, ok := c.Add(start, d)
			if !ok {
				t.Fatalf("%s: Add(%v, %v) found no hours", name, start, d)
			}
			if got := c.Elapsed(start, end); got != d {
				t.Fatalf("%s: Elapsed(%v, Add(.., %v) = %v) = %v", name, start.In(london), d, end.In(london), got)
			}
		}
	}
}
