// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
)

// Files in a bucket are encrypted by Linnet (ADR 31), so the provider
// only ever holds ciphertext. The format is chunked AES-256-GCM, which
// lets a download start anywhere (HTTP range requests) without reading
// what comes before:
//
//	header:  "LNA1" | salt (16) | nonce prefix (7)
//	chunks:  AES-GCM(plaintext[i*64 KiB : (i+1)*64 KiB]), 64 KiB + 16 each,
//	         the last one shorter (possibly empty)
//
// The key is HKDF-SHA256(LINNET_SECRET_KEY, salt, "linnet attachment v1
// <id>"): new for every upload, and bound to the attachment's ID, so a
// file moved to another key decrypts to an error, not to another file.
// Each chunk's nonce is the prefix, the chunk's index and a last-chunk
// flag, so chunks can't be reordered, dropped or the file cut short.

const (
	chunkSize   = 64 << 10
	tagSize     = 16
	sealedChunk = chunkSize + tagSize
	headerSize  = 4 + 16 + 7
)

var magic = []byte("LNA1")

// ErrCorrupt means a stored file failed to decrypt: changed, truncated or
// made with another key.
var ErrCorrupt = errors.New("attachments: stored file can't be decrypted")

func fileAEAD(secret []byte, salt []byte, id uuid.UUID) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, secret, salt, "linnet attachment v1 "+id.String(), 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonce(prefix []byte, index uint32, last bool) []byte {
	n := make([]byte, 12)
	copy(n, prefix)
	binary.BigEndian.PutUint32(n[7:11], index)
	if last {
		n[11] = 1
	}
	return n
}

// sealer encrypts what's written to it into w.
type sealer struct {
	w      io.Writer
	aead   cipher.AEAD
	prefix []byte
	buf    []byte
	index  uint32
	closed bool
}

func newSealer(w io.Writer, secret []byte, id uuid.UUID) (*sealer, error) {
	head := make([]byte, headerSize)
	copy(head, magic)
	if _, err := rand.Read(head[4:]); err != nil {
		return nil, err
	}
	aead, err := fileAEAD(secret, head[4:20], id)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(head); err != nil {
		return nil, err
	}
	return &sealer{w: w, aead: aead, prefix: head[20:27], buf: make([]byte, 0, chunkSize)}, nil
}

func (s *sealer) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		// A full chunk is written only once more data arrives: until then
		// it might be the last.
		if len(s.buf) == chunkSize {
			if err := s.flush(false); err != nil {
				return n, err
			}
		}
		k := min(chunkSize-len(s.buf), len(p))
		s.buf = append(s.buf, p[:k]...)
		p, n = p[k:], n+k
	}
	return n, nil
}

func (s *sealer) flush(last bool) error {
	if s.index == ^uint32(0) {
		return errors.New("attachments: file too large to encrypt")
	}
	out := s.aead.Seal(nil, nonce(s.prefix, s.index, last), s.buf, nil)
	s.index++
	s.buf = s.buf[:0]
	_, err := s.w.Write(out)
	return err
}

// Close writes the last chunk.
func (s *sealer) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.flush(true)
}

// sealedSize and plainSize convert between a file's sizes.
func sealedSize(plain int64) int64 {
	chunks := plain/chunkSize + 1
	if plain > 0 && plain%chunkSize == 0 {
		chunks--
	}
	return headerSize + plain + chunks*tagSize
}

func plainSize(sealed int64) (int64, error) {
	body := sealed - headerSize
	if body < tagSize {
		return 0, ErrCorrupt
	}
	full, rem := body/sealedChunk, body%sealedChunk
	switch {
	case rem == 0:
		return full * chunkSize, nil
	case rem < tagSize:
		return 0, ErrCorrupt
	}
	return full*chunkSize + rem - tagSize, nil
}

// opener decrypts chunks read from r, starting at chunk first; last is the
// index of the file's final chunk.
type opener struct {
	r      io.Reader
	aead   cipher.AEAD
	prefix []byte
	index  uint32
	last   uint32
	buf    []byte // decrypted, not yet read
	in     []byte
	done   bool
}

func (o *opener) Read(p []byte) (int, error) {
	for len(o.buf) == 0 {
		if o.done {
			return 0, io.EOF
		}
		n, err := io.ReadFull(o.r, o.in[:sealedChunk])
		switch {
		case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
			if o.index != o.last {
				return 0, fmt.Errorf("%w: cut short", ErrCorrupt)
			}
		case err != nil:
			return 0, err
		}
		plain, err := o.aead.Open(o.in[:0:0], nonce(o.prefix, o.index, o.index == o.last), o.in[:n], nil)
		if err != nil {
			return 0, ErrCorrupt
		}
		if o.index == o.last {
			o.done = true
		}
		o.index++
		o.buf = plain
	}
	n := copy(p, o.buf)
	o.buf = o.buf[n:]
	return n, nil
}
