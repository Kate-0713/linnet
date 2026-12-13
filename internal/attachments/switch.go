// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments

import (
	"errors"
	"io"
	"io/fs"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Switch is the store tickets use. It holds the current store and, while
// files are moving to another (ADR 31), the next one too:
//
//   - uploads go to both, so stopping the move half-way loses nothing and
//     finishing it misses nothing;
//   - downloads come from the current store, which has every file;
//   - deletes go to both.
//
// When every file has been copied, Commit makes the next store current.
type Switch struct {
	mu   sync.RWMutex
	cur  Store
	next Store
}

// NewSwitch returns a Switch over s.
func NewSwitch(s Store) *Switch { return &Switch{cur: s} }

// Current returns the current store.
func (w *Switch) Current() Store {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cur
}

// Begin starts writing to next as well.
func (w *Switch) Begin(next Store) {
	w.mu.Lock()
	w.next = next
	w.mu.Unlock()
}

// Commit makes next the current store.
func (w *Switch) Commit() {
	w.mu.Lock()
	if w.next != nil {
		w.cur, w.next = w.next, nil
	}
	w.mu.Unlock()
}

// Abort stops writing to next.
func (w *Switch) Abort() {
	w.mu.Lock()
	w.next = nil
	w.mu.Unlock()
}

func (w *Switch) both() (Store, Store) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cur, w.next
}

// Put writes to the current store, then the next one.
func (w *Switch) Put(key uuid.UUID, r io.Reader, maxBytes int64) (int64, []byte, error) {
	cur, next := w.both()
	if next == nil {
		return cur.Put(key, r, maxBytes)
	}
	n, sum, err := cur.Put(key, r, maxBytes)
	if err != nil {
		return 0, nil, err
	}
	// Copy what was stored, not the request body (it's been read).
	f, err := cur.Open(key)
	if err != nil {
		_ = cur.Delete(key)
		return 0, nil, err
	}
	defer f.Close()
	if _, _, err := next.Put(key, f, maxBytes); err != nil {
		_ = cur.Delete(key)
		return 0, nil, err
	}
	return n, sum, nil
}

// Open reads from the current store.
func (w *Switch) Open(key uuid.UUID) (io.ReadSeekCloser, error) {
	return w.Current().Open(key)
}

// Delete removes from both.
func (w *Switch) Delete(key uuid.UUID) error {
	cur, next := w.both()
	err := cur.Delete(key)
	if next != nil {
		if e := next.Delete(key); e != nil && !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// Walk visits the current store's files.
func (w *Switch) Walk(fn func(key uuid.UUID, mod time.Time) error) error {
	return w.Current().Walk(fn)
}

// PurgeTemp purges both.
func (w *Switch) PurgeTemp(age time.Duration) (int, error) {
	cur, next := w.both()
	n, err := cur.PurgeTemp(age)
	if next != nil {
		m, e := next.PurgeTemp(age)
		n, err = n+m, errors.Join(err, e)
	}
	return n, err
}

// Has reports whether the current store has the file.
func (w *Switch) Has(key uuid.UUID) (bool, error) { return w.Current().Has(key) }
