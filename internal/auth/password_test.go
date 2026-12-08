// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Cheap parameters keep the suite fast; production uses DefaultArgon2.
var testArgon2 = Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}

func TestHashAndVerify(t *testing.T) {
	ctx := context.Background()
	h := NewHasher(testArgon2, 2)
	enc, err := h.Hash(ctx, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("unexpected encoding %q", enc)
	}
	other, _ := h.Hash(ctx, "correct horse battery staple")
	if other == enc {
		t.Error("two hashes of the same password are identical: salt not random")
	}

	stronger := NewHasher(Argon2Params{MemoryKiB: 128, Time: 1, Threads: 1}, 1)
	tests := []struct {
		name       string
		h          *Hasher
		pw         string
		hash       string
		wantOK     bool
		wantRehash bool
		wantErr    bool
	}{
		{"correct", h, "correct horse battery staple", enc, true, false, false},
		{"wrong", h, "correct horse battery stapler", enc, false, false, false},
		{"empty", h, "", enc, false, false, false},
		{"correct but params changed", stronger, "correct horse battery staple", enc, true, true, false},
		{"wrong never asks for rehash", stronger, "nope", enc, false, false, false},
		{"not argon2id", h, "x", "$2a$10$abcdefghijklmnopqrstuv", false, false, true},
		{"absurd memory cost rejected", h, "x", "$argon2id$v=19$m=99999999,t=1,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA", false, false, true},
		{"wrong version", h, "x", strings.Replace(enc, "v=19", "v=16", 1), false, false, true},
		{"truncated", h, "x", enc[:20], false, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, rehash, err := tt.h.Verify(ctx, tt.pw, tt.hash)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if ok != tt.wantOK || rehash != tt.wantRehash {
				t.Errorf("ok=%v rehash=%v, want ok=%v rehash=%v", ok, rehash, tt.wantOK, tt.wantRehash)
			}
		})
	}
}

func TestHasherBoundsConcurrency(t *testing.T) {
	h := NewHasher(testArgon2, 1)
	h.slots <- struct{}{} // occupy the only slot
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(ctx, "whatever-long-enough"); err == nil {
		t.Fatal("Hash ran while every slot was taken")
	}
	h.release()
	if _, err := h.Hash(context.Background(), "whatever-long-enough"); err != nil {
		t.Fatal(err)
	}
}

func TestCheckPasswordPolicy(t *testing.T) {
	tests := []struct {
		name string
		pw   string
		ok   bool
	}{
		{"too short", "elevenchars", false},
		{"minimum", "twelve chars", true},
		{"multibyte counts characters", "ééééééééééé", false},
		{"multibyte at minimum", "éééééééééééé", true},
		{"no composition rules", "aaaaaaaaaaaaaaaa", true},
		{"too long", strings.Repeat("a", MaxPasswordLen+1), false},
		{"maximum", strings.Repeat("a", MaxPasswordLen), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckPasswordPolicy(tt.pw); (err == nil) != tt.ok {
				t.Errorf("err = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}
