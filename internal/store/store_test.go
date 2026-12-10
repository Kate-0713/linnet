// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func openTemp(t *testing.T) (*DB, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	db, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dir
}

func TestOpenSettings(t *testing.T) {
	db, _ := openTemp(t)

	pragma := func(pool *sql.DB, name string) string {
		t.Helper()
		var v string
		if err := pool.QueryRowContext(ctx, "PRAGMA "+name).Scan(&v); err != nil {
			t.Fatalf("PRAGMA %s: %v", name, err)
		}
		return v
	}
	for _, tc := range []struct {
		pool       *sql.DB
		name, want string
	}{
		{db.w, "journal_mode", "wal"},
		{db.r, "journal_mode", "wal"},
		{db.w, "foreign_keys", "1"},
		{db.r, "foreign_keys", "1"},
		{db.w, "synchronous", "1"}, // NORMAL
		{db.w, "busy_timeout", "5000"},
		{db.r, "busy_timeout", "5000"},
		{db.w, "query_only", "0"},
		{db.r, "query_only", "1"},
		{db.w, "cache_size", fmt.Sprint(-writerCacheKiB)},
		{db.r, "cache_size", fmt.Sprint(-readerCacheKiB)},
	} {
		pool := "writer"
		if tc.pool == db.r {
			pool = "reader"
		}
		if got := pragma(tc.pool, tc.name); got != tc.want {
			t.Errorf("%s %s = %s, want %s", pool, tc.name, got, tc.want)
		}
	}
	if got := db.w.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("writer allows %d connections, want 1", got)
	}
}

func TestFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	db, dir := openTemp(t)
	for path, want := range map[string]os.FileMode{
		dir:                          0o700,
		db.Path():                    0o600,
		db.Path() + "-wal":           0o600,
		filepath.Join(dir, LockFile): 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		// The umask can only narrow these.
		if got := fi.Mode().Perm(); got&^want != 0 {
			t.Errorf("%s has mode %o, want at most %o", filepath.Base(path), got, want)
		}
	}
}

func TestInstanceLock(t *testing.T) {
	db, dir := openTemp(t)

	_, err := Open(ctx, dir, Options{})
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open = %v, want ErrLocked", err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil { // idempotent
		t.Fatalf("second Close: %v", err)
	}
}

func TestReopenKeepsDataAndSchema(t *testing.T) {
	db, dir := openTemp(t)
	if _, err := db.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'Europe/London'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tz string
	if err := db.QueryRowContext(ctx, `SELECT timezone FROM instance_settings`).Scan(&tz); err != nil {
		t.Fatal(err)
	}
	if tz != "Europe/London" {
		t.Fatalf("timezone = %q after reopen", tz)
	}
}

func TestMigrateDownAndUp(t *testing.T) {
	db, _ := openTemp(t)
	p, err := NewMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	srcs := p.ListSources()
	latest := srcs[len(srcs)-1].Version
	if v, err := p.GetDBVersion(ctx); err != nil || v != latest {
		t.Fatalf("version = %d, %v; want %d", v, err, latest)
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d schema objects left after migrating down", n)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

func TestClassify(t *testing.T) {
	for _, tc := range []struct {
		query    string
		readOnly bool
	}{
		{"SELECT 1", true},
		{"-- name: GetUser :one\nSELECT id FROM users WHERE id = ?", true},
		{"  /* c */ select * from tickets", true},
		{"WITH x AS (SELECT 1) SELECT * FROM x", true},
		{"SELECT title FROM tickets WHERE title = 'delete me'", true},
		{`SELECT "update" FROM t`, true},
		{"SELECT deleted_at FROM t", true}, // a word, not DELETE
		{"VALUES (1)", true},
		{"-- name: CreateUser :one\nINSERT INTO users (id) VALUES (?) RETURNING *", false},
		{"UPDATE users SET active = 0", false},
		{"DELETE FROM sessions", false},
		{"REPLACE INTO t VALUES (1)", false},
		{"WITH gone AS (SELECT id FROM users) DELETE FROM grants WHERE user_id IN gone", false},
		{"WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x", false},
		{"PRAGMA optimize", false},
		{"SELECT 1; DELETE FROM t", false},
		{"BEGIN", false},
		{"", false},
		{"-- only a comment", false},
	} {
		if got := classify(tc.query); got != tc.readOnly {
			t.Errorf("classify(%q) = %v, want %v", tc.query, got, tc.readOnly)
		}
	}
}

func TestRouting(t *testing.T) {
	db, _ := openTemp(t)

	// The read pool refuses writes outright.
	if _, err := db.r.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'UTC'`); err == nil {
		t.Fatal("read pool accepted a write")
	}
	// A write that returns rows goes to the writer through QueryRowContext.
	var tz string
	err := db.QueryRowContext(ctx, `UPDATE instance_settings SET timezone = 'Asia/Tokyo' RETURNING timezone`).Scan(&tz)
	if err != nil || tz != "Asia/Tokyo" {
		t.Fatalf("UPDATE ... RETURNING = %q, %v", tz, err)
	}
	// And the read pool sees the committed write.
	if err := db.QueryRowContext(ctx, `SELECT timezone FROM instance_settings`).Scan(&tz); err != nil || tz != "Asia/Tokyo" {
		t.Fatalf("read after write = %q, %v", tz, err)
	}
}

func TestInTx(t *testing.T) {
	db, _ := openTemp(t)
	set := func(tx *sql.Tx, tz string) error {
		_, err := tx.ExecContext(ctx, `UPDATE instance_settings SET timezone = ?`, tz)
		return err
	}
	get := func() string {
		var tz string
		if err := db.QueryRowContext(ctx, `SELECT timezone FROM instance_settings`).Scan(&tz); err != nil {
			t.Fatal(err)
		}
		return tz
	}

	if err := db.InTx(ctx, func(tx *sql.Tx) error { return set(tx, "Europe/Paris") }); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "Europe/Paris" {
		t.Fatalf("after commit: %q", got)
	}

	boom := errors.New("boom")
	err := db.InTx(ctx, func(tx *sql.Tx) error {
		if err := set(tx, "Europe/Rome"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || get() != "Europe/Paris" {
		t.Fatalf("after error: err=%v tz=%q", err, get())
	}

	func() {
		defer func() { _ = recover() }()
		_ = db.InTx(ctx, func(tx *sql.Tx) error {
			_ = set(tx, "Europe/Oslo")
			panic("boom")
		})
	}()
	if got := get(); got != "Europe/Paris" {
		t.Fatalf("after panic: %q", got)
	}
	// The writer is free again after the panic.
	if err := db.InTx(ctx, func(tx *sql.Tx) error { return set(tx, "UTC") }); err != nil {
		t.Fatal(err)
	}
}

func TestInReadTxIsReadOnly(t *testing.T) {
	db, _ := openTemp(t)
	err := db.InReadTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'UTC'`)
		return err
	})
	if err == nil {
		t.Fatal("write inside a read transaction succeeded")
	}
}

// ADR 14, check 4: one writer plus a read pool under concurrent load gives
// no SQLITE_BUSY, and check-then-write transactions serialise. This is the
// shape of the setup race and the admin guard, which took advisory locks
// on Postgres.
func TestConcurrentWriteTransactionsSerialise(t *testing.T) {
	db, _ := openTemp(t)
	if _, err := db.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'unset'`); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var readers sync.WaitGroup
	var readErrs, reads atomic.Int64
	for range 8 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				var tz string
				if err := db.QueryRowContext(ctx, `SELECT timezone FROM instance_settings`).Scan(&tz); err != nil {
					readErrs.Add(1)
					t.Error(err)
					return
				}
				reads.Add(1)
			}
		}()
	}

	// Several rounds, so the later ones run with every connection already
	// open: opening a connection waits for the lock, which would hide a race.
	const rounds, writers = 5, 20
	start := time.Now()
	for round := range rounds {
		if _, err := db.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'unset'`); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var wins atomic.Int64
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := db.InTx(ctx, func(tx *sql.Tx) error {
					var tz string
					if err := tx.QueryRowContext(ctx, `SELECT timezone FROM instance_settings`).Scan(&tz); err != nil {
						return err
					}
					// Every transaction lingers between its read and its
					// write, so without serialisation several see "unset".
					time.Sleep(2 * time.Millisecond)
					if tz != "unset" {
						return nil // someone else won
					}
					if _, err := tx.ExecContext(ctx, `UPDATE instance_settings SET timezone = ?`, fmt.Sprintf("Etc/GMT+%d", i%12)); err != nil {
						return err
					}
					wins.Add(1)
					return nil
				})
				if err != nil {
					t.Errorf("round %d, writer %d: %v", round, i, err)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Errorf("round %d: %d transactions saw the unset value and wrote; want exactly 1", round, wins.Load())
		}
	}
	close(stop)
	readers.Wait()
	t.Logf("%d write transactions in %v alongside %d reads", rounds*writers, time.Since(start), reads.Load())
}

func TestConstraintOf(t *testing.T) {
	db, _ := openTemp(t)
	exec := func(q string, args ...any) error {
		_, err := db.ExecContext(ctx, q, args...)
		return err
	}
	uid := "0193f3b0-0000-7000-8000-000000000001"
	if err := exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'kate', 'Kate')`, uid); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		err    error
		want   Constraint
		target string
	}{
		{"unique index, same case", exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'kate', 'K')`, "0193f3b0-0000-7000-8000-000000000002"), Unique, "users_username_lower_key"},
		{"unique index, other case", exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'KATE', 'K')`, "0193f3b0-0000-7000-8000-000000000003"), Unique, "users_username_lower_key"},
		{"primary key", exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'other', 'K')`, uid), Unique, "users.id"},
		{"foreign key", exec(`INSERT INTO sessions (id, token_hash, user_id, csrf_token, last_seen_at, expires_at) VALUES (?, zeroblob(32), ?, printf('%.32d', 0), ?, ?)`,
			"0193f3b0-0000-7000-8000-000000000004", "0193f3b0-0000-7000-8000-00000000dead", time.Now(), time.Now()), ForeignKey, ""},
		{"check", exec(`UPDATE users SET username = 'no spaces allowed'`), Check, ""},
		{"not null", exec(`INSERT INTO users (id, username) VALUES (?, 'x')`, "0193f3b0-0000-7000-8000-000000000005"), NotNull, ""},
		{"trigger", exec(`INSERT INTO roles (id, name, scope, permissions) VALUES (?, 'r', 'global', '[1]')`, "0193f3b0-0000-7000-8000-000000000006"), Trigger, ""},
		{"not a constraint", errors.New("x"), NotConstraint, ""},
		{"nil", nil, NotConstraint, ""},
	} {
		if got := ConstraintOf(tc.err); got != tc.want {
			t.Errorf("%s: ConstraintOf(%v) = %d, want %d", tc.name, tc.err, got, tc.want)
		}
		if got := UniqueTarget(tc.err); got != tc.target {
			t.Errorf("%s: UniqueTarget(%v) = %q, want %q", tc.name, tc.err, got, tc.target)
		}
	}
}
