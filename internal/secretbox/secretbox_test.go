// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package secretbox

import (
	"bytes"
	"errors"
	"testing"
)

func mustNew(t *testing.T, key string) *Box {
	t.Helper()
	b, err := New([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealOpen(t *testing.T) {
	box := mustNew(t, "0123456789abcdef0123456789abcdef")
	other := mustNew(t, "another key that is at least 32 bytes")
	secret := []byte("JBSWY3DPEHPK3PXP")
	ct := box.Seal(secret, "totp:user-1")

	if bytes.Contains(ct, secret) {
		t.Fatal("plaintext visible in ciphertext")
	}
	if bytes.Equal(ct, box.Seal(secret, "totp:user-1")) {
		t.Error("two seals are identical: nonce reused")
	}

	tamper := func(b []byte) []byte { c := bytes.Clone(b); c[len(c)-1] ^= 1; return c }
	tests := []struct {
		name    string
		box     *Box
		ct      []byte
		context string
		ok      bool
	}{
		{"round trip", box, ct, "totp:user-1", true},
		{"other user's context", box, ct, "totp:user-2", false},
		{"other key", other, ct, "totp:user-1", false},
		{"tampered", box, tamper(ct), "totp:user-1", false},
		{"truncated", box, ct[:10], "totp:user-1", false},
		{"unknown version", box, append([]byte{9}, ct[1:]...), "totp:user-1", false},
		{"empty", box, nil, "totp:user-1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pt, err := tt.box.Open(tt.ct, tt.context)
			if tt.ok {
				if err != nil || !bytes.Equal(pt, secret) {
					t.Fatalf("Open = %q, %v", pt, err)
				}
				return
			}
			if !errors.Is(err, ErrDecrypt) {
				t.Fatalf("err = %v, want ErrDecrypt", err)
			}
		})
	}
}

func TestMAC(t *testing.T) {
	box := mustNew(t, "0123456789abcdef0123456789abcdef")
	a := box.MAC("recovery", []byte("abcde-fghij"))
	if !bytes.Equal(a, box.MAC("recovery", []byte("abcde-fghij"))) {
		t.Error("MAC not deterministic")
	}
	if bytes.Equal(a, box.MAC("other", []byte("abcde-fghij"))) {
		t.Error("context not bound")
	}
	if bytes.Equal(a, mustNew(t, "another key that is at least 32 bytes").MAC("recovery", []byte("abcde-fghij"))) {
		t.Error("key not bound")
	}
}
