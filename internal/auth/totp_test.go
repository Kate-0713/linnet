// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"regexp"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

const testTOTPSecret = "JBSWY3DPEHPK3PXP"

func codeAt(t *testing.T, at time.Time) string {
	t.Helper()
	c, err := totp.GenerateCodeCustom(testTOTPSecret, at, totpOpts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMatchTOTP(t *testing.T) {
	now := time.Date(2026, 12, 8, 21, 0, 15, 0, time.UTC)
	step := totpStep(now)
	ptr := func(v int64) *int64 { return &v }

	tests := []struct {
		name     string
		code     string
		last     *int64
		wantOK   bool
		wantStep int64
	}{
		{"current code", codeAt(t, now), nil, true, step},
		{"previous step allowed for drift", codeAt(t, now.Add(-30*time.Second)), nil, true, step - 1},
		{"next step allowed for drift", codeAt(t, now.Add(30*time.Second)), nil, true, step + 1},
		{"two steps old rejected", codeAt(t, now.Add(-60*time.Second)), nil, false, 0},
		{"replay of the same step rejected", codeAt(t, now), ptr(step), false, 0},
		{"older code after a newer one rejected", codeAt(t, now.Add(-30*time.Second)), ptr(step), false, 0},
		{"later code after an older one accepted", codeAt(t, now), ptr(step - 1), true, step},
		{"wrong code", "000000", nil, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := matchTOTP(testTOTPSecret, tt.code, now, tt.last)
			if ok != tt.wantOK || (ok && got != tt.wantStep) {
				t.Errorf("got (%d, %v), want (%d, %v)", got, ok, tt.wantStep, tt.wantOK)
			}
		})
	}
}

func TestIsTOTPCode(t *testing.T) {
	tests := map[string]bool{"123456": true, " 123 456 ": true, "12345": false, "1234567": false, "abcde-fghij": false, "12a456": false}
	for in, want := range tests {
		if _, got := isTOTPCode(in); got != want {
			t.Errorf("isTOTPCode(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes := newRecoveryCodes()
	if len(codes) != recoveryCodeCount {
		t.Fatalf("%d codes", len(codes))
	}
	format := regexp.MustCompile(`^[a-z2-7]{5}-[a-z2-7]{5}$`)
	seen := map[string]bool{}
	for _, c := range codes {
		if !format.MatchString(c) {
			t.Errorf("bad format %q", c)
		}
		if seen[c] {
			t.Errorf("duplicate %q", c)
		}
		seen[c] = true
		if normaliseRecoveryCode(" "+c[:5]+" "+c[6:]+" ") != normaliseRecoveryCode(c) {
			t.Error("normalisation not tolerant of spacing")
		}
	}
	if normaliseRecoveryCode("ABCDE-FGHIJ") != "abcdefghij" {
		t.Error("normalisation not case-insensitive")
	}
}
