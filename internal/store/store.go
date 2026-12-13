// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package store owns Linnet's SQLite database (ADR 14): one file in the data
// directory, opened in-process, with the instance lock and the embedded
// migrations.
//
// SQLite allows one writer at a time. Writes go through a single connection
// whose transactions start with BEGIN IMMEDIATE, so a transaction holds the
// write lock from its first statement and never fails halfway when it would
// upgrade from reading to writing. That also serialises every write
// transaction in the process, which is what the Postgres advisory locks were
// for. Reads that aren't in a transaction use a small pool of read-only
// connections; under WAL they never wait for the writer.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// File names inside the data directory.
const (
	DatabaseFile = "linnet.db"
	LockFile     = "linnet.lock"
)

// Defaults for Options.
const (
	DefaultReadConns   = 4
	DefaultBusyTimeout = 5 * time.Second
	// Page cache per connection. Writer plus four readers stay under
	// 24 MiB, inside the "under 150 MB idle" target with the app.
	writerCacheKiB = 8 << 10
	readerCacheKiB = 4 << 10
)

var errUnexpectedConn = errors.New("store: unexpected SQLite driver connection type")

// Options tune Open. The zero value uses the defaults.
type Options struct {
	// ReadConns is the size of the read-only pool.
	ReadConns int
	// BusyTimeout bounds how long a statement waits for a lock held by
	// another connection. With one writer that only happens around
	// checkpoints, so this is a safety net, not a queue.
	BusyTimeout time.Duration
	// Logger receives migration progress. Nil discards it.
	Logger *slog.Logger
}

// DB is the opened database. It implements the DBTX interface sqlc's
// database/sql code expects, routing each statement to the writer or the
// read pool.
type DB struct {
	w, r *sql.DB
	lock *instanceLock
	path string

	closeOnce sync.Once
	closeErr  error
}

// Open takes the instance lock on dataDir, creates the directory (0700) and
// database file (0600) if they don't exist, opens the connections and
// applies pending migrations. Close releases everything.
func Open(ctx context.Context, dataDir string, opts Options) (_ *DB, err error) {
	if opts.ReadConns <= 0 {
		opts.ReadConns = DefaultReadConns
	}
	if opts.BusyTimeout <= 0 {
		opts.BusyTimeout = DefaultBusyTimeout
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}

	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	// SQLite URIs and DSN parameters use '?' and the driver strips it, so a
	// directory containing one can't be opened unambiguously.
	if strings.ContainsRune(dir, '?') {
		return nil, fmt.Errorf("data directory %q must not contain '?'", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := checkLocalDisk(dir, opts.Logger); err != nil {
		return nil, err
	}

	lock, err := acquireLock(filepath.Join(dir, LockFile))
	if err != nil {
		return nil, err
	}
	db := &DB{lock: lock, path: filepath.Join(dir, DatabaseFile)}
	defer func() {
		if err != nil {
			_ = db.Close()
		}
	}()

	// SQLite would create the file 0644; create it first so it never
	// exists with wider permissions. The -wal and -shm files copy its mode.
	f, err := os.OpenFile(db.path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // the operator's data directory
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}

	if db.w, err = sql.Open(DriverName, dsn(db.path, opts, true)); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.w.SetMaxOpenConns(1)
	db.w.SetMaxIdleConns(1)
	db.w.SetConnMaxLifetime(0)
	db.w.SetConnMaxIdleTime(0)

	if db.r, err = sql.Open(DriverName, dsn(db.path, opts, false)); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.r.SetMaxOpenConns(opts.ReadConns)
	db.r.SetMaxIdleConns(opts.ReadConns)
	db.r.SetConnMaxIdleTime(5 * time.Minute)

	if err := db.checkSettings(ctx); err != nil {
		return nil, err
	}
	if err := migrate(ctx, db.w, opts.Logger); err != nil {
		return nil, err
	}
	if err := db.checkSearchIndexes(ctx, opts.Logger); err != nil {
		return nil, err
	}
	return db, nil
}

// checkSearchIndexes verifies every external-content FTS5 index against its
// table and rebuilds one that is out of step. They are keyed by rowid, and
// a VACUUM (or a restore from a VACUUM INTO copy) may renumber rowids. At
// Linnet's scale the check takes milliseconds.
func (db *DB) checkSearchIndexes(ctx context.Context, log *slog.Logger) error {
	names, err := db.searchIndexes(ctx)
	if err != nil {
		return fmt.Errorf("list search indexes: %w", err)
	}
	for _, n := range names {
		// The names come from sqlite_schema, not from a user; quoted anyway.
		q := `"` + strings.ReplaceAll(n, `"`, `""`) + `"`
		_, err := db.w.ExecContext(ctx, "INSERT INTO "+q+" ("+q+", rank) VALUES ('integrity-check', 1)") //nolint:gosec // see above
		if err == nil {
			continue
		}
		log.Warn("search index out of step with its table; rebuilding", "index", n, "err", err)
		if _, err := db.w.ExecContext(ctx, "INSERT INTO "+q+" ("+q+") VALUES ('rebuild')"); err != nil { //nolint:gosec // see above
			return fmt.Errorf("rebuild search index %s: %w", n, err)
		}
	}
	return nil
}

// searchIndexes lists the external-content FTS5 tables.
func (db *DB) searchIndexes(ctx context.Context) ([]string, error) {
	rows, err := db.r.QueryContext(ctx, `SELECT name FROM sqlite_schema
		WHERE type = 'table' AND sql LIKE 'CREATE VIRTUAL TABLE % USING fts5(%content =%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// dsn builds the connection string. Pragmas are applied by the driver on
// every new connection, in order.
func dsn(path string, opts Options, writer bool) string {
	q := url.Values{}
	pragma := func(p string) { q.Add("_pragma", p) }
	pragma(fmt.Sprintf("busy_timeout(%d)", opts.BusyTimeout.Milliseconds()))
	pragma("foreign_keys(1)")
	if writer {
		// Persistent in the file; set on the writer, which opens first.
		pragma("journal_mode(WAL)")
		// Safe with WAL: a power cut can lose at most the last commit.
		pragma("synchronous(NORMAL)")
		pragma(fmt.Sprintf("cache_size(%d)", -writerCacheKiB))
		q.Set("_txlock", "immediate")
	} else {
		pragma(fmt.Sprintf("cache_size(%d)", -readerCacheKiB))
		// A write routed here by mistake fails instead of competing with
		// the writer for the lock.
		pragma("query_only(1)")
	}
	return path + "?" + q.Encode()
}

// checkSettings confirms the pragmas took effect and the driver build has
// what the schema needs, so a misconfiguration fails at start-up rather
// than as odd behaviour later.
func (db *DB) checkSettings(ctx context.Context) error {
	var mode string
	if err := db.w.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("read journal mode: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("database is in %s journal mode, want WAL (is the data directory on a network share?)", mode)
	}
	for _, pool := range []*sql.DB{db.w, db.r} {
		var fk int
		if err := pool.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			return fmt.Errorf("read foreign_keys: %w", err)
		}
		if fk != 1 {
			return errors.New("foreign key enforcement is off")
		}
	}
	var fts int
	if err := db.r.QueryRowContext(ctx, "SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&fts); err != nil {
		return fmt.Errorf("read compile options: %w", err)
	}
	if fts != 1 {
		return errors.New("the SQLite driver was built without FTS5")
	}
	return nil
}

// Close optimises the query planner's statistics, closes the connections
// and releases the instance lock. It is safe to call more than once.
func (db *DB) Close() error {
	db.closeOnce.Do(func() {
		var errs []error
		if db.w != nil {
			// Cheap, and the documented way to keep statistics current.
			_, _ = db.w.ExecContext(context.Background(), "PRAGMA optimize")
			errs = append(errs, db.w.Close())
		}
		if db.r != nil {
			errs = append(errs, db.r.Close())
		}
		if db.lock != nil {
			errs = append(errs, db.lock.release())
		}
		db.closeErr = errors.Join(errs...)
	})
	return db.closeErr
}

// Path is the database file's absolute path.
func (db *DB) Path() string { return db.path }

// Ping checks both pools.
func (db *DB) Ping(ctx context.Context) error {
	return errors.Join(db.w.PingContext(ctx), db.r.PingContext(ctx))
}

// ExecContext runs a statement on the writer.
func (db *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.w.ExecContext(ctx, query, args...)
}

// QueryContext runs a statement on the read pool if it only reads, else on
// the writer (an INSERT ... RETURNING, say).
func (db *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.pool(query).QueryContext(ctx, query, args...)
}

// QueryRowContext is QueryContext for one row.
func (db *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.pool(query).QueryRowContext(ctx, query, args...)
}

// PrepareContext prepares on the pool the statement would run on.
func (db *DB) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return db.pool(query).PrepareContext(ctx, query)
}

func (db *DB) pool(query string) *sql.DB {
	if readOnly(query) {
		return db.r
	}
	return db.w
}

// BeginTx starts a transaction. Read-only ones use the read pool and see one
// consistent snapshot; all others are write transactions on the writer
// (BEGIN IMMEDIATE), so they hold the database's write lock until they end.
//
// While a write transaction is open, the writer is busy: code inside it
// must use the transaction, never the DB, for its writes, or it will wait
// for itself.
func (db *DB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if opts != nil && opts.ReadOnly {
		return db.r.BeginTx(ctx, &sql.TxOptions{Isolation: opts.Isolation})
	}
	return db.w.BeginTx(ctx, opts)
}

// InTx runs fn in a write transaction, committing if it returns nil and
// rolling back otherwise (or if it panics).
func (db *DB) InTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return runTx(ctx, db, nil, fn)
}

// InReadTx runs fn in a read-only transaction: every query sees the same
// snapshot.
func (db *DB) InReadTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return runTx(ctx, db, &sql.TxOptions{ReadOnly: true}, fn)
}

func runTx(ctx context.Context, db *DB, opts *sql.TxOptions, fn func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			return errors.Join(err, rbErr)
		}
		return err
	}
	return tx.Commit()
}

// readOnly reports whether a statement only reads, so it can run on the read
// pool. It errs towards the writer: anything it isn't sure of goes there,
// which is always correct, just not concurrent. Decisions are cached; the
// statements are sqlc's constants plus a few built by the search code.
func readOnly(query string) bool {
	if v, ok := routeCache.Load(query); ok {
		return v.(bool)
	}
	ro := classify(query)
	routeCache.Store(query, ro)
	return ro
}

var routeCache sync.Map // string -> bool

func classify(query string) bool {
	words := sqlWords(query)
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "SELECT", "WITH", "VALUES", "EXPLAIN":
	default:
		return false
	}
	for _, w := range words {
		switch w {
		case "INSERT", "UPDATE", "DELETE", "REPLACE", "PRAGMA", "ATTACH", "DETACH", "VACUUM", "REINDEX":
			return false
		}
	}
	return true
}

// sqlWords returns the bare words of a statement, upper-cased, skipping
// comments and string and quoted-identifier literals.
func sqlWords(s string) []string {
	var words []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return words
			}
			i += end + 4
		case c == '\'' || c == '"' || c == '`':
			// Doubled quotes inside a literal are two adjacent literals
			// here, which skips them just the same.
			end := strings.IndexByte(s[i+1:], c)
			if end < 0 {
				return words
			}
			i += end + 2
		case c == '[':
			end := strings.IndexByte(s[i+1:], ']')
			if end < 0 {
				return words
			}
			i += end + 2
		case isWordByte(c):
			j := i
			for j < len(s) && isWordByte(s[j]) {
				j++
			}
			words = append(words, strings.ToUpper(s[i:j]))
			i = j
		default:
			i++
		}
	}
	return words
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// Size is the database file's size in pages, without the WAL (metrics).
// sqlc can't parse the pragma functions, so it's written here.
func (db *DB) Size(ctx context.Context) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&n)
	return n, err
}
