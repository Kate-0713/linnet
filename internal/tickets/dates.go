// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"strconv"
	"strings"
	"time"
)

// Day is a calendar day: a fixed date, or an offset from today. It stays a
// day until search time, when it's turned into an instant in the instance
// timezone, so saved views like created:today stay correct every day.
type Day struct {
	date     time.Time // midnight UTC of the date, when !relative
	offset   int       // days from today, when relative
	relative bool
}

func (d Day) add(n int) Day {
	if d.relative {
		d.offset += n
	} else {
		d.date = d.date.AddDate(0, 0, n)
	}
	return d
}

// start returns the first instant of the day in loc.
func (d Day) start(today time.Time, loc *time.Location) time.Time {
	base := d.date
	if d.relative {
		base = today.AddDate(0, 0, d.offset)
	}
	return time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, loc)
}

// DateRange is a half-open range of days, [From, To). A nil end is open.
type DateRange struct {
	From, To *Day
}

// bounds resolves the range to instants in loc, given now.
func (r DateRange) bounds(now time.Time, loc *time.Location) (from, to *time.Time) {
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
	if r.From != nil {
		t := r.From.start(today, loc)
		from = &t
	}
	if r.To != nil {
		t := r.To.start(today, loc)
		to = &t
	}
	return from, to
}

func parseDay(s string) (Day, bool) {
	switch strings.ToLower(s) {
	case "today":
		return Day{relative: true}, true
	case "yesterday":
		return Day{relative: true, offset: -1}, true
	case "tomorrow":
		return Day{relative: true, offset: 1}, true
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return Day{}, false
	}
	return Day{date: t}, true
}

// parseWindow reads "7d" or "2w" as a number of days (1 to 3650).
func parseWindow(s string) (int, bool) {
	if len(s) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n < 1 {
		return 0, false
	}
	switch strings.ToLower(s[len(s)-1:]) {
	case "d":
	case "w":
		n *= 7
	default:
		return 0, false
	}
	return n, n <= 3650
}

// parseDateRange reads a date filter value:
//
//	2026-12-01               that day
//	>2026-12-01  >=  <  <=   after / from / before / up to and including
//	2026-12-01..2026-12-07   both days inclusive
//	today yesterday tomorrow (also with the comparisons above)
//	7d 2w                    the last N days including today; for due: the
//	                         next N days including today (future = true)
func parseDateRange(s string, future bool) (DateRange, bool) {
	ptr := func(d Day) *Day { return &d }
	if n, ok := parseWindow(s); ok {
		today := Day{relative: true}
		if future {
			return DateRange{From: ptr(today), To: ptr(today.add(n))}, true
		}
		return DateRange{From: ptr(today.add(1 - n)), To: ptr(today.add(1))}, true
	}
	for _, op := range []string{">=", "<=", ">", "<"} {
		rest, found := strings.CutPrefix(s, op)
		if !found {
			continue
		}
		d, ok := parseDay(rest)
		if !ok {
			return DateRange{}, false
		}
		switch op {
		case ">":
			return DateRange{From: ptr(d.add(1))}, true
		case ">=":
			return DateRange{From: ptr(d)}, true
		case "<":
			return DateRange{To: ptr(d)}, true
		default: // <=
			return DateRange{To: ptr(d.add(1))}, true
		}
	}
	if a, b, found := strings.Cut(s, ".."); found {
		from, ok1 := parseDay(a)
		to, ok2 := parseDay(b)
		if !ok1 || !ok2 || (!from.relative && !to.relative && to.date.Before(from.date)) {
			return DateRange{}, false
		}
		return DateRange{From: ptr(from), To: ptr(to.add(1))}, true
	}
	d, ok := parseDay(s)
	if !ok {
		return DateRange{}, false
	}
	return DateRange{From: ptr(d), To: ptr(d.add(1))}, true
}
