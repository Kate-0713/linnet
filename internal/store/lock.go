// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

// ErrLocked means another process holds the data directory's lock.
var ErrLocked = errors.New("another Linnet process is using this data directory")

// instanceLock is an exclusive lock on LINNET_DATA_DIR/linnet.lock, held
// while Linnet runs, so there is never a second scheduler on one database.
// The operating system releases it when the process exits, however it
// exits, so a crash never leaves a stale lock behind.
type instanceLock struct{ f *os.File }

func acquireLock(path string) (*instanceLock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // the operator's data directory
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errWouldBlock) {
			return nil, fmt.Errorf("%w (lock file %s)", ErrLocked, path)
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// The PID is for whoever finds the file; the lock is what counts.
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return &instanceLock{f: f}, nil
}

// release unlocks by closing the file. The file stays: deleting it would
// let a process that opened it just before see a lock on a file no one
// else can find.
func (l *instanceLock) release() error {
	return l.f.Close()
}
