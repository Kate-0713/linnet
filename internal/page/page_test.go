// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package page

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCursor(t *testing.T) {
	t.Parallel()
	type key struct {
		Name string `json:"n"`
		ID   int    `json:"i"`
	}
	c := Encode("members", key{"tess", 7})
	var got key
	if err := Decode(c, "members", &got); err != nil || got != (key{"tess", 7}) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	for name, s := range map[string]string{
		"other list": Encode("messages", key{"tess", 7}),
		"not base64": "%%%",
		"not json":   "bm90IGpzb24",
		"too long":   Encode("members", strings.Repeat("x", 600)),
		"empty":      "",
	} {
		if err := Decode(s, "members", &got); !errors.Is(err, ErrCursor) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTrim(t *testing.T) {
	t.Parallel()
	rows, next := Trim([]int{1, 2, 3}, 3, "n", func(i int) any { return i })
	if next != "" || len(rows) != 3 {
		t.Errorf("exact page: %v %q", rows, next)
	}
	rows, next = Trim([]int{1, 2, 3, 4}, 3, "n", func(i int) any { return i })
	var last int
	if !slices.Equal(rows, []int{1, 2, 3}) || Decode(next, "n", &last) != nil || last != 3 {
		t.Errorf("more: %v %q", rows, next)
	}
}
