// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package recurring

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/teambition/rrule-go"
)

// LocalLayout is how starts_at is written: a wall-clock time in the
// schedule's time zone, without an offset (the zone decides it, DST
// included).
const LocalLayout = "2006-01-02T15:04"

const maxRuleLen = 500

// Rule is a parsed schedule: an RRULE anchored at a local start time.
// Occurrences keep their wall-clock time across DST changes ("9am" stays
// 9am). A wall-clock time that doesn't exist on a spring-forward day
// moves forward by the gap.
type Rule struct {
	r   *rrule.RRule
	loc *time.Location
}

// ParseRule checks and parses a schedule. rule is the RRULE value
// without DTSTART, e.g. "FREQ=MONTHLY;BYDAY=2WE"; an optional "RRULE:"
// prefix is accepted. Only HOURLY and coarser are allowed: the scheduler
// runs once a minute and a ticket every few seconds is a mistake.
func ParseRule(rule string, loc *time.Location, start time.Time) (*Rule, error) {
	rule = strings.TrimSpace(rule)
	rule = strings.TrimPrefix(strings.TrimPrefix(rule, "RRULE:"), "rrule:")
	if rule == "" || len(rule) > maxRuleLen {
		return nil, fmt.Errorf("must be an RRULE of at most %d characters", maxRuleLen)
	}
	if strings.ContainsAny(rule, "\r\n") || strings.Contains(strings.ToUpper(rule), "DTSTART") {
		return nil, errors.New("must be a single RRULE line without DTSTART (use starts_at)")
	}
	opt, err := rrule.StrToROption(rule)
	if err != nil {
		return nil, fmt.Errorf("is not a valid RRULE: %w", err)
	}
	if opt.Freq == rrule.MINUTELY || opt.Freq == rrule.SECONDLY {
		return nil, errors.New("may repeat at most hourly")
	}
	opt.Dtstart = start.In(loc)
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return nil, fmt.Errorf("is not a valid RRULE: %w", err)
	}
	return &Rule{r: r, loc: loc}, nil
}

// hourly reports whether the rule repeats by the hour.
func (r *Rule) hourly() bool { return r.r.OrigOptions.Freq == rrule.HOURLY }

// After returns the first occurrence strictly after t.
func (r *Rule) After(t time.Time) (time.Time, bool) {
	next := r.r.After(t, false)
	return next, !next.IsZero()
}

// Upcoming returns up to n occurrences strictly after t.
func (r *Rule) Upcoming(t time.Time, n int) []time.Time {
	var out []time.Time
	for len(out) < n {
		next, ok := r.After(t)
		if !ok {
			break
		}
		out = append(out, next)
		t = next
	}
	return out
}

// Missed counts occurrences in (from, to], up to limit, and returns the
// latest one. A long outage on an hourly rule doesn't walk years of
// occurrences: past the limit the count is just "at least limit".
func (r *Rule) Missed(from, to time.Time, limit int) (int, time.Time) {
	n, latest := 0, time.Time{}
	it := r.r.Iterator()
	for {
		t, ok := it()
		if !ok || t.After(to) {
			break
		}
		if !t.After(from) {
			continue
		}
		n++
		latest = t
		if n == limit {
			if last := r.r.Before(to, true); !last.IsZero() {
				latest = last
			}
			break
		}
	}
	return n, latest
}
