// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
)

// Signing (ADR 17): X-Signature is "sha256=" and the hex HMAC-SHA256,
// keyed with the webhook's secret, of the X-Linnet-Timestamp value, a dot
// and the raw body. Receivers should check it with a constant-time
// comparison and reject timestamps more than a few minutes old.

// Sign returns the X-Signature value for a body sent at unix time ts.
func Sign(secret []byte, ts int64, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(strconv.FormatInt(ts, 10)))
	m.Write([]byte{'.'})
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// Verify checks a signature as a receiver would (for tests and docs).
func Verify(secret []byte, ts int64, body []byte, sig string) bool {
	return hmac.Equal([]byte(Sign(secret, ts, body)), []byte(sig))
}

// newSecret is 32 random bytes, prefixed so it's recognisable in a config.
func newSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b)
}
