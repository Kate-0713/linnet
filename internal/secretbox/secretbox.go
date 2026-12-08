// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package secretbox encrypts small secrets at rest (TOTP seeds, identity
// provider secrets) with AES-256-GCM under a key derived from
// LINNET_SECRET_KEY.
//
// Each ciphertext is bound to a context string (for example "totp:<user id>")
// as additional data, so a ciphertext copied to another row or purpose fails
// to decrypt instead of being accepted.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

// version prefixes every ciphertext so the format or key can be rotated.
const version byte = 1

// ErrDecrypt means a ciphertext is corrupt, was made under another key, or
// belongs to a different context.
var ErrDecrypt = errors.New("secretbox: cannot decrypt")

// Box seals and opens secrets.
type Box struct {
	aead   cipher.AEAD
	macKey []byte
}

// New derives the encryption and MAC keys from the instance secret key.
func New(secretKey []byte) (*Box, error) {
	encKey, err := hkdf.Key(sha256.New, secretKey, nil, "linnet/secretbox/aes-gcm/v1", 32)
	if err != nil {
		return nil, err
	}
	macKey, err := hkdf.Key(sha256.New, secretKey, nil, "linnet/secretbox/hmac/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead, macKey: macKey}, nil
}

// Seal encrypts plaintext bound to context.
func (b *Box) Seal(plaintext []byte, context string) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(nonce)
	out := append([]byte{version}, nonce...)
	return b.aead.Seal(out, nonce, plaintext, []byte(context))
}

// Open decrypts a ciphertext made by Seal with the same context.
func (b *Box) Open(ciphertext []byte, context string) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(ciphertext) < 1+ns+b.aead.Overhead() || ciphertext[0] != version {
		return nil, ErrDecrypt
	}
	pt, err := b.aead.Open(nil, ciphertext[1:1+ns], ciphertext[1+ns:], []byte(context))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	return pt, nil
}

// MAC returns a keyed hash of data for lookups of high-entropy values
// (recovery codes) without storing them.
func (b *Box) MAC(context string, data []byte) []byte {
	m := hmac.New(sha256.New, b.macKey)
	m.Write([]byte(context))
	m.Write([]byte{0})
	m.Write(data)
	return m.Sum(nil)
}
