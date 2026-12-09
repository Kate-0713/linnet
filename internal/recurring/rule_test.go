// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package recurring

import (
	"strings"
	"testing"
	"time"
)

var london, _ = time.LoadLocation("Europe/London")

func local(s string) time.Time {
	t, err := time.ParseInLocation(LocalLayout, s, london)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseRule(t *testing.T) {
	start := local("2026-01-01T09:00")
	tests := []struct {
		rule string
		err  string // substring; "" for valid
	}{
		{"FREQ=MONTHLY;BYDAY=2WE", ""},
		{"RRULE:FREQ=WEEKLY;BYDAY=MO,FR", ""},
		{"FREQ=DAILY;COUNT=3", ""},
		{"FREQ=HOURLY;INTERVAL=4", ""},
		{"FREQ=YEARLY;UNTIL=20300101T000000Z", ""},
		{"", "at most 500"},
		{strings.Repeat("x", 501), "at most 500"},
		{"FREQ=MINUTELY", "at most hourly"},
		{"FREQ=SECONDLY", "at most hourly"},
		{"DTSTART:20260101T090000Z\nRRULE:FREQ=DAILY", "without DTSTART"},
		{"FREQ=DAILY;DTSTART=20260101T090000Z", "without DTSTART"},
		{"FREQ=FORTNIGHTLY", "not a valid RRULE"},
		{"BYDAY=MO", "not a valid RRULE"},
	}
	for _, tt := range tests {
		_, err := ParseRule(tt.rule, london, start)
		switch {
		case tt.err == "" && err != nil:
			t.Errorf("%q: %v", tt.rule, err)
		case tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)):
			t.Errorf("%q: err = %v, want %q", tt.rule, err, tt.err)
		}
	}
}

func TestRuleOccurrences(t *testing.T) {
	// Second Wednesday at 09:00 London, through the October DST change.
	r, err := ParseRule("FREQ=MONTHLY;BYDAY=2WE", london, local("2026-01-01T09:00"))
	if err != nil {
		t.Fatal(err)
	}
	got := r.Upcoming(local("2026-09-30T00:00"), 3)
	want := []string{"2026-10-14T09:00", "2026-11-11T09:00", "2026-12-09T09:00"}
	for i, w := range want {
		if i >= len(got) || !got[i].Equal(local(w)) {
			t.Fatalf("upcoming = %v, want %v", got, want)
		}
	}
	if got[0].UTC().Hour() != 8 || got[1].UTC().Hour() != 9 {
		t.Errorf("DST not applied: %v", got)
	}

	// Strictly after.
	if next, _ := r.After(local("2026-10-14T09:00")); !next.Equal(local("2026-11-11T09:00")) {
		t.Errorf("After = %v", next)
	}

	// A rule that has run out.
	done, _ := ParseRule("FREQ=DAILY;COUNT=2", london, local("2026-01-01T09:00"))
	if _, ok := done.After(local("2026-01-02T09:00")); ok {
		t.Error("COUNT=2 rule had a third occurrence")
	}
}

func TestRuleMissed(t *testing.T) {
	daily, _ := ParseRule("FREQ=DAILY", london, local("2026-01-01T09:00"))
	tests := []struct {
		name     string
		from, to string
		limit    int
		n        int
		latest   string
	}{
		{"none missed", "2026-03-10T09:00", "2026-03-11T08:59", 100, 0, ""},
		{"one missed, on the dot", "2026-03-10T09:00", "2026-03-11T09:00", 100, 1, "2026-03-11T09:00"},
		{"a week down", "2026-03-10T09:00", "2026-03-17T12:00", 100, 7, "2026-03-17T09:00"},
		{"capped, latest still right", "2026-03-10T09:00", "2026-06-01T12:00", 5, 5, "2026-06-01T09:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, latest := daily.Missed(local(tt.from), local(tt.to), tt.limit)
			if n != tt.n || (tt.latest != "" && !latest.Equal(local(tt.latest))) {
				t.Errorf("Missed = %d, %v; want %d, %s", n, latest, tt.n, tt.latest)
			}
		})
	}
}

// The schedule editor's picker (web/src/lib/recurrence.ts) makes these
// shapes; each must parse and recur.
func TestPickerRules(t *testing.T) {
	t.Parallel()
	loc, _ := time.LoadLocation("Europe/London")
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, loc)
	for _, rule := range []string{
		"FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR",
		"FREQ=WEEKLY",
		"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,FR",
		"FREQ=DAILY",
		"FREQ=DAILY;INTERVAL=3",
		"FREQ=MONTHLY;BYMONTHDAY=15",
		"FREQ=MONTHLY;BYMONTHDAY=31",
		"FREQ=MONTHLY;INTERVAL=3;BYDAY=2TU",
		"FREQ=MONTHLY;BYDAY=-1FR",
		"FREQ=YEARLY",
	} {
		r, err := ParseRule(rule, loc, start)
		if err != nil {
			t.Errorf("%s: %v", rule, err)
			continue
		}
		if got := r.Upcoming(start, 3); len(got) != 3 {
			t.Errorf("%s: upcoming = %v", rule, got)
		}
	}
}
