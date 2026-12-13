// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package backupjob runs scheduled backups (ADR 30): the same archive as
// `linnet backup`, written on a schedule set in the admin UI to a directory
// on the server and/or an S3-compatible bucket, keeping the newest few.
package backupjob

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// When is a schedule: daily, or weekly on a weekday, at a local time.
type When struct {
	Weekly  bool
	Weekday time.Weekday
	Hour    int
	Minute  int
}

// ParseTimeOfDay reads "HH:MM".
func ParseTimeOfDay(s string) (h, m int, err error) {
	hh, mm, ok := strings.Cut(strings.TrimSpace(s), ":")
	if ok && len(hh) == 2 && len(mm) == 2 {
		h, err1 := strconv.Atoi(hh)
		m, err2 := strconv.Atoi(mm)
		if err1 == nil && err2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60 {
			return h, m, nil
		}
	}
	return 0, 0, fmt.Errorf("%q isn't a time like 02:15", s)
}

// Next is the first scheduled time strictly after t, in loc. A local time
// that doesn't exist on a day (the spring-forward gap) runs at the
// equivalent moment Go normalises it to; one that happens twice (autumn)
// runs once, at the first.
func (w When) Next(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	for d := 0; d <= 8; d++ {
		day := local.AddDate(0, 0, d)
		c := time.Date(day.Year(), day.Month(), day.Day(), w.Hour, w.Minute, 0, 0, loc)
		if w.Weekly && c.Weekday() != w.Weekday {
			continue
		}
		if c.After(t) {
			return c
		}
	}
	return t.Add(7 * 24 * time.Hour) // unreachable
}

// Due reports whether a run is due at now, given the scheduled time the
// last run was for. It returns the latest scheduled time not after now:
// several missed times (Linnet was down) make one run, not many.
func (w When) Due(last, now time.Time, loc *time.Location) (time.Time, bool) {
	next := w.Next(last, loc)
	if next.After(now) {
		return time.Time{}, false
	}
	for {
		n := w.Next(next, loc)
		if n.After(now) {
			return next, true
		}
		next = n
	}
}
