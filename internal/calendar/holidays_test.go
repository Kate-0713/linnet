// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package calendar

import (
	"slices"
	"testing"
	"time"
)

func TestEaster(t *testing.T) {
	t.Parallel()
	for y, want := range map[int]string{
		2019: "2019-04-21", 2020: "2020-04-12", 2022: "2022-04-17", 2024: "2024-03-31",
		2025: "2025-04-20", 2026: "2026-04-05", 2027: "2027-03-28", 2038: "2038-04-25",
	} {
		if got := Easter(y).Format(time.DateOnly); got != want {
			t.Errorf("Easter(%d) = %s, want %s", y, got, want)
		}
	}
}

// The dates gov.uk publishes (https://www.gov.uk/bank-holidays).
func TestRegionHolidays(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		r    Region
		year int
		want []string
	}{
		{EnglandWales, 2020, []string{"01-01", "04-10", "04-13", "05-08", "05-25", "08-31", "12-25", "12-28"}},
		{EnglandWales, 2022, []string{"01-03", "04-15", "04-18", "05-02", "06-02", "06-03", "08-29", "09-19", "12-26", "12-27"}},
		{EnglandWales, 2023, []string{"01-02", "04-07", "04-10", "05-01", "05-08", "05-29", "08-28", "12-25", "12-26"}},
		{EnglandWales, 2025, []string{"01-01", "04-18", "04-21", "05-05", "05-26", "08-25", "12-25", "12-26"}},
		{EnglandWales, 2026, []string{"01-01", "04-03", "04-06", "05-04", "05-25", "08-31", "12-25", "12-28"}},
		{EnglandWales, 2027, []string{"01-01", "03-26", "03-29", "05-03", "05-31", "08-30", "12-27", "12-28"}},
		{Scotland, 2022, []string{"01-03", "01-04", "04-15", "05-02", "06-02", "06-03", "08-01", "09-19", "11-30", "12-26", "12-27"}},
		{Scotland, 2025, []string{"01-01", "01-02", "04-18", "05-05", "05-26", "08-04", "12-01", "12-25", "12-26"}},
		{Scotland, 2026, []string{"01-01", "01-02", "04-03", "05-04", "05-25", "08-03", "11-30", "12-25", "12-28"}},
		{NorthernIreland, 2025, []string{"01-01", "03-17", "04-18", "04-21", "05-05", "05-26", "07-14", "08-25", "12-25", "12-26"}},
		{NorthernIreland, 2026, []string{"01-01", "03-17", "04-03", "04-06", "05-04", "05-25", "07-13", "08-31", "12-25", "12-28"}},
	} {
		var got []string
		for _, h := range RegionHolidays(tc.r, tc.year) {
			got = append(got, h.Date.Format("01-02"))
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s %d:\n got %v\nwant %v", tc.r, tc.year, got, tc.want)
		}
	}
}

func TestSubstituteNames(t *testing.T) {
	t.Parallel()
	hs := RegionHolidays(EnglandWales, 2022)
	last := hs[len(hs)-1]
	if last.Name != "Christmas Day (substitute day)" {
		t.Errorf("27 Dec 2022 = %q", last.Name)
	}
}

func TestHolidaySet(t *testing.T) {
	t.Parallel()
	h := HolidaySet{
		Regions: []Region{EnglandWales},
		Dates:   []Date{{0, time.December, 24}, {2026, time.June, 12}},
	}
	for _, tc := range []struct {
		y    int
		m    time.Month
		d    int
		want bool
	}{
		{2026, time.December, 28, true},  // Boxing Day substitute
		{2026, time.December, 24, true},  // yearly closure
		{2031, time.December, 24, true},  // every year
		{2026, time.June, 12, true},      // one-off
		{2027, time.June, 12, false},     // only that year
		{2026, time.December, 23, false}, // a normal day
		{2026, time.April, 6, true},      // Easter Monday
	} {
		if got := h.Closed(tc.y, tc.m, tc.d); got != tc.want {
			t.Errorf("Closed(%d-%02d-%02d) = %v, want %v", tc.y, tc.m, tc.d, got, tc.want)
		}
	}
	if (HolidaySet{Regions: []Region{Scotland}}).Closed(2026, time.April, 6) {
		t.Error("Easter Monday isn't a Scottish bank holiday")
	}
}

func TestDateValid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		d    Date
		want bool
	}{
		{Date{2026, 2, 28}, true},
		{Date{2026, 2, 29}, false},
		{Date{2028, 2, 29}, true},
		{Date{0, 2, 29}, true}, // yearly: leap years only
		{Date{2026, 4, 31}, false},
		{Date{2026, 13, 1}, false},
		{Date{2026, 1, 0}, false},
		{Date{-1, 1, 1}, false},
	} {
		if got := tc.d.Valid(); got != tc.want {
			t.Errorf("%v.Valid() = %v, want %v", tc.d, got, tc.want)
		}
	}
}

func TestParseDate(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Date{
		"2026-06-12": {2026, time.June, 12},
		"--12-24":    {0, time.December, 24},
		"--02-29":    {0, time.February, 29},
	} {
		got, err := ParseDate(in)
		if err != nil || got != want || got.String() != in {
			t.Errorf("ParseDate(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "2026-6-12", "2026-02-30", "0000-01-01", "--13-01", "12-24", "2026-06-12T00:00", "--1-1x"} {
		if _, err := ParseDate(bad); err == nil {
			t.Errorf("ParseDate(%q) accepted", bad)
		}
	}
}
