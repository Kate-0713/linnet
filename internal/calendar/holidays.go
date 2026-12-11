// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// Region is a built-in set of public holidays, worked out from the rules,
// so it needs no yearly upkeep and no network.
type Region string

// Built-in regions: UK bank holidays as gov.uk lists them.
const (
	EnglandWales    Region = "england-and-wales"
	Scotland        Region = "scotland"
	NorthernIreland Region = "northern-ireland"
)

// Regions lists the built-in regions.
var Regions = []Region{EnglandWales, Scotland, NorthernIreland}

// Valid reports whether r is a built-in region.
func (r Region) Valid() bool {
	for _, x := range Regions {
		if r == x {
			return true
		}
	}
	return false
}

// Date is a calendar date. Year 0 means every year (a yearly closure such
// as a Christmas Eve shutdown); 29 February with year 0 counts only in leap
// years.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

func (d Date) String() string {
	if d.Year == 0 {
		return fmt.Sprintf("--%02d-%02d", int(d.Month), d.Day)
	}
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day)
}

// Valid reports whether the date exists (in a leap year, for a yearly 29
// February).
func (d Date) Valid() bool {
	if d.Year < 0 || d.Year > 9999 || d.Month < 1 || d.Month > 12 || d.Day < 1 {
		return false
	}
	y := d.Year
	if y == 0 {
		y = 2000 // a leap year: allows a yearly 29 February
	}
	t := time.Date(y, d.Month, d.Day, 12, 0, 0, 0, time.UTC)
	return t.Day() == d.Day
}

// HolidaySet is the holidays of a business calendar: built-in regions
// plus the organisation's own dates.
type HolidaySet struct {
	Regions []Region
	Dates   []Date
}

// Closed implements Holidays.
func (h HolidaySet) Closed(y int, m time.Month, d int) bool {
	for _, x := range h.Dates {
		if x.Month == m && x.Day == d && (x.Year == 0 || x.Year == y) {
			return true
		}
	}
	for _, r := range h.Regions {
		if regionClosed(r, y, m, d) {
			return true
		}
	}
	return false
}

// RegionHolidays lists a region's holidays in a year, in date order.
func RegionHolidays(r Region, year int) []Holiday {
	hs := regionYear(r, year)
	out := make([]Holiday, len(hs))
	copy(out, hs)
	return out
}

// Holiday is one public holiday.
type Holiday struct {
	Date time.Time // midnight UTC of the date
	Name string
}

var (
	cacheMu sync.Mutex
	cache   = map[regionKey][]Holiday{}
)

type regionKey struct {
	r    Region
	year int
}

func regionClosed(r Region, y int, m time.Month, d int) bool {
	for _, h := range regionYear(r, y) {
		hy, hm, hd := h.Date.Date()
		if hy == y && hm == m && hd == d {
			return true
		}
	}
	return false
}

func regionYear(r Region, year int) []Holiday {
	k := regionKey{r, year}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if hs, ok := cache[k]; ok {
		return hs
	}
	hs := computeRegion(r, year)
	if len(cache) > 256 {
		clear(cache) // years in use are few; keep the cache bounded
	}
	cache[k] = hs
	return hs
}

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func weekend(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }

// firstMonday is the first Monday of a month; lastMonday the last.
func firstMonday(y int, m time.Month) time.Time {
	t := date(y, m, 1)
	return t.AddDate(0, 0, (int(time.Monday)-int(t.Weekday())+7)%7)
}

func lastMonday(y int, m time.Month) time.Time {
	t := date(y, m+1, 0) // last day of m
	return t.AddDate(0, 0, -((int(t.Weekday()) - int(time.Monday) + 7) % 7))
}

// Easter is Easter Sunday (Gregorian), by the anonymous Gregorian
// algorithm.
func Easter(y int) time.Time {
	a := y % 19
	b, c := y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return date(y, time.Month(month), day)
}

// fixed is a holiday on a set date that, if it falls at a weekend, is
// observed on the next weekday not already a holiday ("substitute day").
type fixed struct {
	m    time.Month
	d    int
	name string
}

// substitute places fixed-date holidays: those on weekdays stay put, and
// weekend ones move, in order, to the next weekday that isn't taken. So
// Christmas on a Sunday is observed on Tuesday 27th, after Boxing Day on
// Monday 26th.
func substitute(y int, fs []fixed, taken map[time.Time]bool) []Holiday {
	var out []Holiday
	var moved []fixed
	for _, f := range fs {
		t := date(y, f.m, f.d)
		if weekend(t) {
			moved = append(moved, f)
			continue
		}
		taken[t] = true
		out = append(out, Holiday{t, f.name})
	}
	for _, f := range moved {
		t := date(y, f.m, f.d)
		for weekend(t) || taken[t] {
			t = t.AddDate(0, 0, 1)
		}
		taken[t] = true
		out = append(out, Holiday{t, f.name + " (substitute day)"})
	}
	return out
}

// oneOff are announced changes to the usual pattern since 2020: extra
// holidays and moved ones. Future ones can't be worked out; organisations
// add them as their own dates until a release lists them.
type oneOff struct {
	add    []Holiday
	remove []time.Time // the usual date that moved
}

func oneOffs(r Region, y int) oneOff {
	switch y {
	case 2020:
		return oneOff{add: []Holiday{{date(2020, 5, 8), "Early May bank holiday (VE day)"}}, remove: []time.Time{date(2020, 5, 4)}}
	case 2022:
		return oneOff{
			add: []Holiday{
				{date(2022, 6, 2), "Spring bank holiday"}, {date(2022, 6, 3), "Platinum Jubilee bank holiday"},
				{date(2022, 9, 19), "Bank holiday for the State Funeral of Queen Elizabeth II"},
			},
			remove: []time.Time{date(2022, 5, 30)},
		}
	case 2023:
		return oneOff{add: []Holiday{{date(2023, 5, 8), "Bank holiday for the coronation of King Charles III"}}}
	}
	return oneOff{}
}

func computeRegion(r Region, y int) []Holiday {
	taken := map[time.Time]bool{}
	var hs []Holiday
	add := func(t time.Time, name string) {
		taken[t] = true
		hs = append(hs, Holiday{t, name})
	}
	easter := Easter(y)
	switch r {
	case EnglandWales, NorthernIreland:
		hs = append(hs, substitute(y, []fixed{{time.January, 1, "New Year’s Day"}}, taken)...)
		if r == NorthernIreland {
			hs = append(hs, substitute(y, []fixed{{time.March, 17, "St Patrick’s Day"}}, taken)...)
		}
		add(easter.AddDate(0, 0, -2), "Good Friday")
		add(easter.AddDate(0, 0, 1), "Easter Monday")
		add(firstMonday(y, time.May), "Early May bank holiday")
		add(lastMonday(y, time.May), "Spring bank holiday")
		if r == NorthernIreland {
			hs = append(hs, substitute(y, []fixed{{time.July, 12, "Battle of the Boyne (Orangemen’s Day)"}}, taken)...)
		}
		add(lastMonday(y, time.August), "Summer bank holiday")
	case Scotland:
		hs = append(hs, substitute(y, []fixed{{time.January, 1, "New Year’s Day"}, {time.January, 2, "2nd January"}}, taken)...)
		add(easter.AddDate(0, 0, -2), "Good Friday")
		add(firstMonday(y, time.May), "Early May bank holiday")
		add(lastMonday(y, time.May), "Spring bank holiday")
		add(firstMonday(y, time.August), "Summer bank holiday")
		hs = append(hs, substitute(y, []fixed{{time.November, 30, "St Andrew’s Day"}}, taken)...)
	default:
		return nil
	}
	hs = append(hs, substitute(y, []fixed{{time.December, 25, "Christmas Day"}, {time.December, 26, "Boxing Day"}}, taken)...)

	o := oneOffs(r, y)
	for _, rm := range o.remove {
		for i, h := range hs {
			if h.Date.Equal(rm) {
				hs = append(hs[:i], hs[i+1:]...)
				break
			}
		}
	}
	hs = append(hs, o.add...)
	sort.Slice(hs, func(i, j int) bool { return hs[i].Date.Before(hs[j].Date) })
	return hs
}

// ParseDate reads a date as Date.String writes it: "2026-06-12", or
// "--12-24" for every year.
func ParseDate(s string) (Date, error) {
	var d Date
	var m int
	var err error
	if len(s) == 7 && s[:2] == "--" {
		_, err = fmt.Sscanf(s, "--%2d-%2d", &m, &d.Day)
	} else if len(s) == 10 {
		_, err = fmt.Sscanf(s, "%4d-%2d-%2d", &d.Year, &m, &d.Day)
		if err == nil && d.Year == 0 {
			err = fmt.Errorf("year 0")
		}
	} else {
		err = fmt.Errorf("wrong length")
	}
	d.Month = time.Month(m)
	if err != nil || !d.Valid() || d.String() != s {
		return Date{}, fmt.Errorf("calendar: %q is not a date like 2026-06-12 or --12-24", s)
	}
	return d, nil
}
