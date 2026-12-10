// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A snapshot taken while Linnet holds the database open, mid-write,
// contains every committed change and none of the open transaction's.
func TestSnapshotWhileRunning(t *testing.T) {
	db, dir := openTemp(t)
	if _, err := db.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'Europe/London'`); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "snap.db")
	release := make(chan struct{})
	done := make(chan error)
	go func() {
		// An open write transaction holds the write lock throughout.
		done <- db.InTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'Asia/Tokyo'`); err != nil {
				return err
			}
			<-release
			return nil
		})
	}()
	time.Sleep(50 * time.Millisecond)
	if err := Snapshot(ctx, dir, dst); err != nil {
		t.Fatalf("snapshot alongside a write transaction: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	v, err := CheckFile(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := LatestVersion()
	if err != nil || v != latest {
		t.Fatalf("snapshot schema version %d, latest %d (%v)", v, latest, err)
	}
	var tz string
	err = QueryFile(ctx, dst, func(s *sql.DB) error {
		return s.QueryRowContext(ctx, `SELECT timezone FROM instance_settings`).Scan(&tz)
	})
	if err != nil || tz != "Europe/London" {
		t.Fatalf("snapshot timezone = %q, %v; want the committed value", tz, err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm()&^0o600 != 0 {
			t.Fatalf("snapshot mode %v, %v", fi.Mode(), err)
		}
	}
	// Never overwrites.
	if err := Snapshot(ctx, dir, dst); err == nil {
		t.Fatal("snapshot overwrote an existing file")
	}
}

func TestSnapshotWithoutDatabase(t *testing.T) {
	if err := Snapshot(ctx, t.TempDir(), filepath.Join(t.TempDir(), "x.db")); err == nil {
		t.Fatal("snapshot of an empty directory succeeded")
	}
}

func TestCheckFileRejectsGarbage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(p, []byte("not a database at all, just some text that is long enough"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckFile(ctx, p); err == nil {
		t.Fatal("garbage passed the check")
	}
}

func TestLatestVersionMatchesMigrator(t *testing.T) {
	db, _ := openTemp(t)
	p, err := NewMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	srcs := p.ListSources()
	got, err := LatestVersion()
	if err != nil || got != srcs[len(srcs)-1].Version {
		t.Fatalf("LatestVersion = %d, %v; migrator says %d", got, err, srcs[len(srcs)-1].Version)
	}
}

func TestLockDirExcludesOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	release, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, dir, Options{}); !errors.Is(err, ErrLocked) {
		t.Fatalf("Open while locked = %v, want ErrLocked", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := LockDir(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("LockDir while open = %v, want ErrLocked", err)
	}
}
