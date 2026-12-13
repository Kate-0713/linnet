// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backup

import (
	"bufio"
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"filippo.io/age"
)

// Encrypted backups (ADR 30) are age files (age-encryption.org) with a
// passphrase derived from LINNET_SECRET_KEY, so there's no second secret
// to keep: whoever can restore a backup already needs the key. The
// passphrase works with the age command too (linnet backup-key prints it).

// EncryptedExt is the extension of an encrypted archive.
const EncryptedExt = ".age"

// ageHeader starts every age file.
var ageHeader = []byte("age-encryption.org/v1\n")

// ErrNeedKey means an archive is encrypted and no secret key was given.
var ErrNeedKey = errors.New("backup: the archive is encrypted: set LINNET_SECRET_KEY to the key it was made with")

// Passphrase is the age passphrase for backups made with this secret key.
func Passphrase(secretKey []byte) (string, error) {
	k, err := hkdf.Key(sha256.New, secretKey, nil, "linnet backup passphrase v1", 32)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k), nil
}

// Encrypt wraps w: what's written is encrypted, and Close finishes the
// file (it doesn't close w).
func Encrypt(w io.Writer, secretKey []byte) (io.WriteCloser, error) {
	pass, err := Passphrase(secretKey)
	if err != nil {
		return nil, err
	}
	r, err := age.NewScryptRecipient(pass)
	if err != nil {
		return nil, err
	}
	// The passphrase is 256 random-looking bits: scrypt's cost buys
	// nothing, so keep its memory use small (2^15: 32 MB).
	r.SetWorkFactor(15)
	return age.Encrypt(w, r)
}

// Decrypt returns a reader of the plain archive: r itself if it isn't
// encrypted, or r decrypted with the key's passphrase. key is asked for
// only when needed; nil means none is available.
func Decrypt(r io.Reader, key func() []byte) (io.Reader, error) {
	br := bufio.NewReader(r)
	head, err := br.Peek(len(ageHeader))
	if err != nil || !bytes.Equal(head, ageHeader) {
		return br, nil //nolint:nilerr // too short to be age: the tar reader will say what's wrong
	}
	k := key()
	if len(k) == 0 {
		return nil, ErrNeedKey
	}
	pass, err := Passphrase(k)
	if err != nil {
		return nil, err
	}
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, err
	}
	out, err := age.Decrypt(br, id)
	if err != nil {
		return nil, fmt.Errorf("backup: can't decrypt the archive (made with a different LINNET_SECRET_KEY?): %w", err)
	}
	return out, nil
}
