// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrTooLarge means a file exceeded the size limit.
var ErrTooLarge = errors.New("attachments: file too large")

// Store keeps attachment bytes, keyed by attachment ID: FS on the local
// disk, S3 in a bucket (ADR 31), Switch while moving between them.
type Store interface {
	// Put writes r under key, refusing more than maxBytes. It returns the
	// size and SHA-256. A failed Put leaves nothing behind.
	Put(key uuid.UUID, r io.Reader, maxBytes int64) (int64, []byte, error)
	// Open returns the file for reading.
	Open(key uuid.UUID) (io.ReadSeekCloser, error)
	// Delete removes a file; a missing file is not an error.
	Delete(key uuid.UUID) error
	// Walk calls fn for every stored file with its modification time.
	Walk(fn func(key uuid.UUID, mod time.Time) error) error
	// PurgeTemp removes abandoned partial uploads older than age.
	PurgeTemp(age time.Duration) (int, error)
	// Has reports whether a file is stored.
	Has(key uuid.UUID) (bool, error)
}

// FS stores files under a directory as <root>/<k[0:2]>/<k[2:4]>/<key>,
// keeping any one directory small.
type FS struct {
	root string
}

// NewFS returns a store rooted at dir, creating it if needed.
func NewFS(dir string) (*FS, error) {
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o750); err != nil {
		return nil, fmt.Errorf("attachments directory: %w", err)
	}
	return &FS{root: dir}, nil
}

func (f *FS) path(key uuid.UUID) string {
	k := key.String()
	return filepath.Join(f.root, k[0:2], k[2:4], k)
}

// Put streams to a temporary file, then renames it into place, so a
// reader never sees a partial file and a crash leaves only a temp file.
func (f *FS) Put(key uuid.UUID, r io.Reader, maxBytes int64) (int64, []byte, error) {
	tmp, err := os.CreateTemp(filepath.Join(f.root, "tmp"), "upload-*")
	if err != nil {
		return 0, nil, fmt.Errorf("create temp file: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, maxBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("write file: %w", err)
	}
	if n > maxBytes {
		return 0, nil, ErrTooLarge
	}
	if err := tmp.Sync(); err != nil {
		return 0, nil, fmt.Errorf("sync file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, nil, fmt.Errorf("close file: %w", err)
	}
	dst := f.path(key)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return 0, nil, fmt.Errorf("create directory: %w", err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return 0, nil, fmt.Errorf("move file into place: %w", err)
	}
	ok = true
	return n, h.Sum(nil), nil
}

// Open opens a stored file.
func (f *FS) Open(key uuid.UUID) (io.ReadSeekCloser, error) {
	return os.Open(f.path(key))
}

// Delete removes a stored file.
func (f *FS) Delete(key uuid.UUID) error {
	if err := os.Remove(f.path(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Walk visits stored files (not temp files).
func (f *FS) Walk(fn func(key uuid.UUID, mod time.Time) error) error {
	return filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == filepath.Join(f.root, "tmp") {
				return filepath.SkipDir
			}
			return nil
		}
		key, err := uuid.Parse(d.Name())
		if err != nil {
			return nil // not ours; leave it alone
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return fn(key, info.ModTime())
	})
}

// PurgeTemp removes temp files older than age, left by a crash mid-upload.
func (f *FS) PurgeTemp(age time.Duration) (int, error) {
	return purgeDir(filepath.Join(f.root, "tmp"), age)
}

// Has reports whether the file is stored.
func (f *FS) Has(key uuid.UUID) (bool, error) {
	_, err := os.Stat(f.path(key))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func purgeDir(dir string, age time.Duration) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !strings.HasPrefix(e.Name(), "upload-") || time.Since(info.ModTime()) < age {
			continue
		}
		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			n++
		}
	}
	return n, nil
}
