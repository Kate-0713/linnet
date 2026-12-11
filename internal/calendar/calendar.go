// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package calendar is business-hours arithmetic for SLAs: is a moment
// within business hours, how much business time lies between two
// moments, and when a given amount of business time from now runs out.
//
// Hours are wall-clock times in the calendar's IANA time zone, so "09:00"
// is 09:00 on both sides of a DST change, and a business day that spans a
// change is as long as it really is (an hour shorter or longer). Days that
// are holidays have no business hours.
package calendar

import (
	"errors"
	"fmt"
	"time"
)

// MinutesPerDay is the end of the day: an Interval may end at 1440
// (midnight at the end of the day).
const MinutesPerDay = 24 * 60

// Interval is a stretch of business hours within one day, in minutes from
// local midnight: Start inclusive, End exclusive, 0 <= Start < End <= 1440.
type Interval struct {
	Start, End int
}

func (iv Interval) String() string {
	return fmt.Sprintf("%02d:%02d-%02d:%02d", iv.Start/60, iv.Start%60, iv.End/60, iv.End%60)
}

// Week is the business hours of each day, indexed by time.Weekday
// (Sunday = 0). A day's intervals are in order and don't overlap or
// touch.
type Week [7][]Interval

// Holidays says which dates have no business hours.
type Holidays interface {
	// Closed reports whether the date is a holiday.
	Closed(year int, month time.Month, day int) bool
}

// Calendar is a set of business hours. It is safe for concurrent use
// (when its Holidays are).
type Calendar struct {
	loc      *time.Location
	week     Week
	holidays Holidays
}

// Validation errors.
var (
	ErrNoHours     = errors.New("calendar: no business hours in the week")
	ErrBadInterval = errors.New("calendar: business hours must run forwards within a day, in order, without overlapping")
)

// New returns a calendar. holidays may be nil for none.
func New(loc *time.Location, week Week, holidays Holidays) (*Calendar, error) {
	if loc == nil {
		return nil, errors.New("calendar: no time zone")
	}
	if err := week.Validate(); err != nil {
		return nil, err
	}
	var w Week
	for d := range week {
		w[d] = append([]Interval(nil), week[d]...)
	}
	return &Calendar{loc: loc, week: w, holidays: holidays}, nil
}

// Always is round-the-clock: every hour of every day, no holidays.
func Always(loc *time.Location) *Calendar {
	var w Week
	for d := range w {
		w[d] = []Interval{{0, MinutesPerDay}}
	}
	return &Calendar{loc: loc, week: w}
}

// Validate checks the intervals and that the week has some business hours.
func (w Week) Validate() error {
	hasHours := false
	for _, day := range w {
		prev := -1
		for _, iv := range day {
			if iv.Start < 0 || iv.End > MinutesPerDay || iv.Start >= iv.End || iv.Start <= prev {
				return ErrBadInterval
			}
			prev = iv.End
			hasHours = true
		}
	}
	if !hasHours {
		return ErrNoHours
	}
	return nil
}

// Location is the calendar's time zone.
func (c *Calendar) Location() *time.Location { return c.loc }

// maxDays bounds every scan: a calendar whose holidays leave no business
// hours for this long is treated as having none.
const maxDays = 5 * 366

// span is one stretch of business time as absolute instants.
type span struct{ from, to time.Time }

// spans calls fn with each stretch of business time from the local day
// containing t onwards, in order, until fn returns false or maxDays have
// been scanned. It reports whether fn stopped it.
func (c *Calendar) spans(t time.Time, fn func(span) bool) bool {
	lt := t.In(c.loc)
	y, m, d := lt.Date()
	for i := 0; i < maxDays; i++ {
		day := time.Date(y, m, d+i, 12, 0, 0, 0, c.loc) // noon: never in a DST gap
		dy, dm, dd := day.Date()
		if c.holidays != nil && c.holidays.Closed(dy, dm, dd) {
			continue
		}
		for _, iv := range c.week[day.Weekday()] {
			from, to := c.at(dy, dm, dd, iv.Start), c.at(dy, dm, dd, iv.End)
			if !to.After(from) {
				continue // swallowed by a DST gap
			}
			if !fn(span{from, to}) {
				return true
			}
		}
	}
	return false
}

// at is the instant of minute-of-day min on a local date. 1440 is the
// next midnight. A wall-clock time in a DST gap moves forward by the gap
// (Go's normalisation), so 01:30 on a spring-forward night is 02:30.
func (c *Calendar) at(y int, m time.Month, d, min int) time.Time {
	if min == MinutesPerDay {
		return time.Date(y, m, d+1, 0, 0, 0, 0, c.loc)
	}
	return time.Date(y, m, d, min/60, min%60, 0, 0, c.loc)
}

// Open reports whether t is within business hours.
func (c *Calendar) Open(t time.Time) bool {
	open := false
	// Spans never cross local midnight, so t's own day is the place to
	// start, which is where spans() starts.
	c.spans(t, func(s span) bool {
		if s.from.After(t) {
			return false
		}
		if t.Before(s.to) {
			open = true
			return false
		}
		return true
	})
	return open
}

// Elapsed is the business time between from and to (zero if to is not
// after from).
func (c *Calendar) Elapsed(from, to time.Time) time.Duration {
	if !to.After(from) {
		return 0
	}
	var total time.Duration
	c.spans(from, func(s span) bool {
		if !s.from.Before(to) {
			return false
		}
		a, b := later(s.from, from), earlier(s.to, to)
		if b.After(a) {
			total += b.Sub(a)
		}
		return true
	})
	return total
}

// Add returns the moment when d of business time after start has passed.
// d <= 0 returns start. ok is false if the calendar has no business hours
// within about five years (every day a holiday, say).
func (c *Calendar) Add(start time.Time, d time.Duration) (t time.Time, ok bool) {
	if d <= 0 {
		return start, true
	}
	left := d
	found := c.spans(start, func(s span) bool {
		if !s.to.After(start) {
			return true
		}
		from := later(s.from, start)
		avail := s.to.Sub(from)
		if left <= avail {
			t = from.Add(left)
			return false
		}
		left -= avail
		return true
	})
	return t, found
}

// NextOpen returns the start of the next business hours at or after t (t
// itself if it's within business hours).
func (c *Calendar) NextOpen(t time.Time) (time.Time, bool) {
	var out time.Time
	found := c.spans(t, func(s span) bool {
		if !s.to.After(t) {
			return true
		}
		out = later(s.from, t)
		return false
	})
	return out, found
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
