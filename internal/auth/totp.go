// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// TOTP parameters: RFC 6238 defaults, which every authenticator app supports.
const (
	totpPeriod = 30
	totpDigits = otp.DigitsSix
	// totpSkew accepts the previous and next step, for clock drift.
	totpSkew = 1
)

var totpOpts = totp.ValidateOpts{Period: totpPeriod, Digits: totpDigits, Algorithm: otp.AlgorithmSHA1}

func totpStep(t time.Time) int64 { return t.Unix() / totpPeriod }

// isTOTPCode reports whether input looks like a TOTP code (6 digits, spaces
// allowed) rather than a recovery code.
func isTOTPCode(input string) (string, bool) {
	code := strings.ReplaceAll(strings.TrimSpace(input), " ", "")
	if len(code) != 6 {
		return "", false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return code, true
}

// matchTOTP checks code against secret around now. It only accepts a step
// later than lastStep, so each code (and any earlier one) works once.
// It returns the matched step.
func matchTOTP(secret, code string, now time.Time, lastStep *int64) (int64, bool) {
	cur := totpStep(now)
	for _, step := range []int64{cur - totpSkew, cur, cur + totpSkew} {
		if lastStep != nil && step <= *lastStep {
			continue
		}
		want, err := totp.GenerateCodeCustom(secret, time.Unix(step*totpPeriod, 0), totpOpts)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// Recovery codes: 10 codes of 10 base32 characters (50 bits each), shown as
// xxxxx-xxxxx.
const recoveryCodeCount = 10

var recoveryEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func newRecoveryCodes() []string {
	codes := make([]string, recoveryCodeCount)
	for i := range codes {
		b := make([]byte, 7)
		_, _ = rand.Read(b)
		raw := strings.ToLower(recoveryEncoding.EncodeToString(b))[:10]
		codes[i] = raw[:5] + "-" + raw[5:]
	}
	return codes
}

// normaliseRecoveryCode accepts any case, spaces and dashes.
func normaliseRecoveryCode(input string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(input)))
}
