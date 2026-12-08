// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"testing"
)

func TestOptional(t *testing.T) {
	type body struct {
		Due optional[string] `json:"due"`
	}
	tests := []struct {
		in        string
		set, null bool
		value     string
	}{
		{`{}`, false, false, ""},
		{`{"due":null}`, true, true, ""},
		{`{"due":"2026-12-25"}`, true, false, "2026-12-25"},
	}
	for _, tt := range tests {
		var b body
		if err := json.Unmarshal([]byte(tt.in), &b); err != nil {
			t.Fatal(err)
		}
		if b.Due.Set != tt.set || b.Due.Null != tt.null || b.Due.Value != tt.value {
			t.Errorf("%s: got %+v", tt.in, b.Due)
		}
		if tt.null && b.Due.ptr() != nil {
			t.Errorf("%s: ptr not nil", tt.in)
		}
	}
	var b body
	if err := json.Unmarshal([]byte(`{"due":5}`), &b); err == nil {
		t.Error("wrong type accepted")
	}
}
