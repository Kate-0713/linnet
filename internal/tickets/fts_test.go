// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import "testing"

func TestParseFTS(t *testing.T) {
	for _, tc := range []struct {
		text    string
		match   string
		exclude string
	}{
		{"printer", `("printer")`, ""},
		{"printer jam", `("printer" AND "jam")`, ""},
		{`"paper jam"`, `("paper jam")`, ""},
		{"jam -toner", `(("jam") NOT "toner")`, ""},
		{`jam -"toner smudges" -ink`, `(("jam") NOT "toner smudges" NOT "ink")`, ""},
		{"vpn OR laptop", `("vpn") OR ("laptop")`, ""},
		{"vpn or laptop", `("vpn") OR ("laptop")`, ""},
		{"a b OR c", `("b") OR ("c")`, ""}, // "a" is a stop word
		{"printer broken OR vpn", `("printer" AND "broken") OR ("vpn")`, ""},
		{"OR printer OR", `("printer")`, ""},
		{"printer OR OR vpn", `("printer") OR ("vpn")`, ""},
		{"-toner", "", `"toner"`},
		{"-toner -ink", "", `"toner" OR "ink"`},
		{"printer OR -toner", `("printer")`, ""},
		{"the printer is broken", `("printer" AND "broken")`, ""},
		{`"the printer"`, `("the printer")`, ""}, // phrases keep stop words
		{"the and of", "", ""},
		{"- -- ! ...", "", ""},
		{"", "", ""},
		// FTS5 syntax is quoted, never interpreted.
		{"title:secret", `("title:secret")`, ""},
		{"NEAR(a b)", `("NEAR(a" AND "b)")`, ""},
		{"print*", `("print*")`, ""},
		{`say "hi`, `("say" AND "hi")`, ""},
		{`x"y`, `("x" AND "y")`, ""},
		{"AND NOT", "", ""}, // both stop words
		{"Café Straße", `("Café" AND "Straße")`, ""},
	} {
		got := parseFTS(tc.text)
		if got.Match != tc.match || got.Exclude != tc.exclude {
			t.Errorf("parseFTS(%q) = %q / %q, want %q / %q", tc.text, got.Match, got.Exclude, tc.match, tc.exclude)
		}
	}
}
