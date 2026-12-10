// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Snapshot writes a consistent copy of the database in dataDir to dst with
// VACUUM INTO. It is safe while Linnet runs: it opens the database
// read-only, takes no instance lock and applies no migrations, and under
// WAL it neither waits for nor blocks the server's writes. dst must not
// exist; it is created with mode 0600.
func Snapshot(ctx context.Context, dataDir, dst string) error {
	src := filepath.Join(dataDir, DatabaseFile)
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("no database in %s: %w", dataDir, err)
	}
	db, err := openReadOnly(ctx, src)
	if err != nil {
		return err
	}
	defer db.Close()
	// VACUUM INTO creates dst with the default mode; create it first, empty,
	// so it never exists with wider permissions. SQLite accepts an empty
	// file as the target.
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the operator's path
	if err != nil {
		return fmt.Errorf("create snapshot: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("create snapshot: %w", err)
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("snapshot database: %w", err)
	}
	return nil
}

// CheckFile opens a database file read-only, runs SQLite's quick integrity
// check and returns its schema version (the newest applied migration).
func CheckFile(ctx context.Context, path string) (version int64, err error) {
	db, err := openReadOnly(ctx, path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var res string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&res); err != nil {
		return 0, fmt.Errorf("check database: %w", err)
	}
	if res != "ok" {
		return 0, fmt.Errorf("database fails its integrity check: %s", res)
	}
	err = db.QueryRowContext(ctx, `SELECT max(version_id) FROM goose_db_version WHERE is_applied`).Scan(&version)
	if err != nil {
		return 0, fmt.Errorf("read schema version (is this a Linnet database?): %w", err)
	}
	return version, nil
}

// QueryFile runs fn against a database file opened read-only.
func QueryFile(ctx context.Context, path string, fn func(*sql.DB) error) error {
	db, err := openReadOnly(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

// LatestVersion is the newest migration this binary embeds: the number at
// the start of the last migration file's name.
func LatestVersion() (int64, error) {
	entries, err := fs.ReadDir(Migrations(), ".")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, e := range entries {
		num, _, ok := strings.Cut(e.Name(), "_")
		if !ok || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		v, err := strconv.ParseInt(num, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		latest = max(latest, v)
	}
	if latest == 0 {
		return 0, errors.New("no migrations embedded")
	}
	return latest, nil
}

// LockDir takes the data directory's instance lock, creating the directory
// (0700) if needed, for commands that must not run alongside Linnet, such
// as restore. It returns ErrLocked if Linnet is running.
func LockDir(dataDir string) (release func() error, err error) {
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	l, err := acquireLock(filepath.Join(dir, LockFile))
	if err != nil {
		return nil, err
	}
	return l.release, nil
}

// openReadOnly opens a database file through a file: URI with mode=ro, the
// only way to have SQLite refuse writes at the file level (query_only also
// refuses VACUUM INTO).
func openReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") { // Windows: G:/x becomes /G:/x
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open(DriverName, u.String())
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return db, nil
}
