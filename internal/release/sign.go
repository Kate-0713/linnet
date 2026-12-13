// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package release

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Releases are signed by signing their SHA256SUMS file with Ed25519 (the
// key is a GitHub Actions secret). SHA256SUMS.sig is the base64 signature
// on one line. The public keys Linnet trusts are built in.

// ErrBadSignature means SHA256SUMS wasn't signed by a trusted key.
var ErrBadSignature = errors.New("release: signature doesn't match a trusted key")

// ErrNoKeys means this build trusts no release key.
var ErrNoKeys = errors.New("release: this build has no release key")

// Sign signs a SHA256SUMS file, giving the .sig file's contents.
func Sign(priv ed25519.PrivateKey, sums []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, sums)) + "\n")
}

// Verify checks a .sig file against SHA256SUMS with the given keys.
func Verify(keys []string, sums, sig []byte) error {
	if len(keys) == 0 {
		return ErrNoKeys
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(s) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	for _, k := range keys {
		pub, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			continue
		}
		if ed25519.Verify(pub, sums, s) {
			return nil
		}
	}
	return ErrBadSignature
}

// Sums reads a SHA256SUMS file (sha256sum's format: "<hex>  <name>").
func Sums(b []byte) (map[string][]byte, error) {
	out := map[string][]byte{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		sum, name, ok := strings.Cut(line, " ")
		name = strings.TrimPrefix(strings.TrimLeft(name, " "), "*")
		h, err := hex.DecodeString(sum)
		if !ok || err != nil || len(h) != 32 || name == "" || strings.ContainsAny(name, "/\\") {
			return nil, fmt.Errorf("release: bad SHA256SUMS line %q", line)
		}
		out[name] = h
	}
	return out, sc.Err()
}

// GenerateKey makes a signing key pair, both base64.
func GenerateKey() (pub, priv string, err error) {
	p, k, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(p), base64.StdEncoding.EncodeToString(k.Seed()), nil
}

// PrivateKey reads a key written by GenerateKey.
func PrivateKey(s string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("release: the signing key must be base64 of a 32-byte Ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
