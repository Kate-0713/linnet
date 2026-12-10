// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package storetest gives integration tests a fresh, migrated SQLite
// database of their own: a real database file in a temporary directory,
// opened exactly as production opens it. Tests can run in parallel; nothing
// is shared between them.
package storetest

import (
	"context"
	"testing"

	"github.com/kate-0713/linnet/internal/store"
)

// New opens an empty, fully migrated database in t.TempDir(). It is closed,
// and the directory removed, when the test ends.
func New(t testing.TB) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), t.TempDir(), store.Options{})
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	// Registered after TempDir's cleanup, so it runs first: the files are
	// closed before the directory is removed (which matters on Windows).
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return db
}
