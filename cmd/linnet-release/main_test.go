// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kate-0713/linnet/internal/release"
)

func TestSignAndVerify(t *testing.T) {
	pub, priv, err := release.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sums := filepath.Join(t.TempDir(), "SHA256SUMS")
	if err := os.WriteFile(sums, []byte(strings.Repeat("ab", 32)+"  linnet-linux-amd64\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", priv)

	release.PublicKeys = nil
	if err := run([]string{"sign", sums}); err == nil || !strings.Contains(err.Error(), "isn't one of release.PublicKeys") {
		t.Errorf("signing with an untrusted key: %v", err)
	}
	release.PublicKeys = []string{pub}
	t.Cleanup(func() { release.PublicKeys = nil })
	if err := run([]string{"sign", sums}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", sums}); err != nil {
		t.Errorf("verify: %v", err)
	}
	if err := os.WriteFile(sums, []byte(strings.Repeat("cd", 32)+"  linnet-linux-amd64\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", sums}); err == nil {
		t.Error("a changed SHA256SUMS verified")
	}
	t.Setenv("RELEASE_SIGNING_KEY", "")
	if err := run([]string{"sign", sums}); err == nil {
		t.Error("signed without a key")
	}
}
