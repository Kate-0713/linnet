// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"testing"
	"time"
)

func TestDateRanges(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	// 14:00 UTC on Wed 9 Dec 2026 (GMT, so the same in London).
	now := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
	day := func(y int, m time.Month, d int) *time.Time {
		t := time.Date(y, m, d, 0, 0, 0, 0, london)
		return &t
	}
	tests := []struct {
		in       string
		future   bool
		from, to *time.Time
	}{
		{"2026-12-01", false, day(2026, 12, 1), day(2026, 12, 2)},
		{">2026-12-01", false, day(2026, 12, 2), nil},
		{">=2026-12-01", false, day(2026, 12, 1), nil},
		{"<2026-12-01", false, nil, day(2026, 12, 1)},
		{"<=2026-12-01", false, nil, day(2026, 12, 2)},
		{"2026-12-01..2026-12-07", false, day(2026, 12, 1), day(2026, 12, 8)},
		{"today", false, day(2026, 12, 9), day(2026, 12, 10)},
		{"yesterday", false, day(2026, 12, 8), day(2026, 12, 9)},
		{"tomorrow", false, day(2026, 12, 10), day(2026, 12, 11)},
		{">=yesterday", false, day(2026, 12, 8), nil},
		{"yesterday..today", false, day(2026, 12, 8), day(2026, 12, 10)},
		{"7d", false, day(2026, 12, 3), day(2026, 12, 10)}, // last 7 days including today
		{"1w", false, day(2026, 12, 3), day(2026, 12, 10)},
		{"7d", true, day(2026, 12, 9), day(2026, 12, 16)}, // due: the next 7 days including today
		{"1d", false, day(2026, 12, 9), day(2026, 12, 10)},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			r, ok := parseDateRange(tt.in, tt.future)
			if !ok {
				t.Fatal("did not parse")
			}
			from, to := r.bounds(now, london)
			if !sameInstant(from, tt.from) || !sameInstant(to, tt.to) {
				t.Errorf("got [%v, %v), want [%v, %v)", from, to, tt.from, tt.to)
			}
		})
	}
	for _, bad := range []string{"", "2026-1-1", "2026-12-32", "12/01/2026", "0d", "3x", "-7d", ">", "a..b", "2026-12-07..2026-12-01", "99999d"} {
		if _, ok := parseDateRange(bad, false); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// Day boundaries follow the instance timezone, DST included.
func TestDateRangesAcrossDST(t *testing.T) {
	london, _ := time.LoadLocation("Europe/London")
	r, _ := parseDateRange("2026-03-29", false) // clocks go forward at 01:00 GMT
	from, to := r.bounds(time.Now(), london)
	if got := to.Sub(*from); got != 23*time.Hour {
		t.Errorf("29 March 2026 in London lasts %v, want 23h", got)
	}
	r, _ = parseDateRange("2026-10-25", false) // clocks go back
	from, to = r.bounds(time.Now(), london)
	if got := to.Sub(*from); got != 25*time.Hour {
		t.Errorf("25 October 2026 in London lasts %v, want 25h", got)
	}
	// "today" at 00:30 BST on 2 July is still 1 July in UTC.
	now := time.Date(2026, 7, 1, 23, 30, 0, 0, time.UTC)
	today, _ := parseDateRange("today", false)
	from, _ = today.bounds(now, london)
	if want := time.Date(2026, 7, 2, 0, 0, 0, 0, london); !from.Equal(want) {
		t.Errorf("today in London starts %v, want %v", from, want)
	}
	from, _ = today.bounds(now, time.UTC)
	if want := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC); !from.Equal(want) {
		t.Errorf("today in UTC starts %v, want %v", from, want)
	}
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
