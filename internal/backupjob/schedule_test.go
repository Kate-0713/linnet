// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backupjob

import (
	"testing"
	"time"
)

func TestParseTimeOfDay(t *testing.T) {
	for in, ok := range map[string]bool{"02:15": true, "00:00": true, "23:59": true, "24:00": false, "2:15": false, "02:60": false, "": false, "ab:cd": false} {
		if _, _, err := ParseTimeOfDay(in); (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestNextAndDue(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, london)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	daily := When{Hour: 2, Minute: 15}
	weekly := When{Weekly: true, Weekday: time.Sunday, Hour: 2, Minute: 15}
	for _, tc := range []struct {
		name  string
		w     When
		after string
		want  string
	}{
		{"later today", daily, "2026-12-13 01:00", "2026-12-13 02:15"},
		{"tomorrow", daily, "2026-12-13 02:15", "2026-12-14 02:15"},
		{"weekly, this Sunday", weekly, "2026-12-12 23:00", "2026-12-13 02:15"},
		{"weekly, next Sunday", weekly, "2026-12-13 03:00", "2026-12-20 02:15"},
		// 28 March 2027: clocks go from 01:00 to 02:00 in London; 02:15 exists.
		{"spring forward", daily, "2027-03-27 03:00", "2027-03-28 02:15"},
		// 31 October 2027: 01:30 happens twice; once is enough.
		{"autumn back", When{Hour: 1, Minute: 30}, "2027-10-30 03:00", "2027-10-31 01:30"},
	} {
		got := tc.w.Next(at(tc.after), london)
		if !got.Equal(at(tc.want)) {
			t.Errorf("%s: %s, want %s", tc.name, got.In(london), tc.want)
		}
	}
	// Due: nothing before the time; at it, that time; after three missed
	// days, one run for the latest.
	last := at("2026-12-13 02:15")
	if _, ok := daily.Due(last, at("2026-12-14 02:14"), london); ok {
		t.Error("due early")
	}
	if d, ok := daily.Due(last, at("2026-12-14 02:15"), london); !ok || !d.Equal(at("2026-12-14 02:15")) {
		t.Errorf("due %v %v", d, ok)
	}
	if d, ok := daily.Due(last, at("2026-12-17 09:00"), london); !ok || !d.Equal(at("2026-12-17 02:15")) {
		t.Errorf("catch-up %v %v", d, ok)
	}
}
