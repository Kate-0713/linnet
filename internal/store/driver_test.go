// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var ctx = context.Background()

// rawDB opens a bare connection through the wrapped driver, without the
// schema, for testing the driver on its own tables.
func rawDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open(DriverName, filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, `CREATE TABLE ev (
		id TEXT PRIMARY KEY, title TEXT NOT NULL, happened_at TEXT NOT NULL,
		maybe_at TEXT, locked_until TEXT) STRICT`); err != nil {
		t.Fatal(err)
	}
	return db
}

// ADR 14, check 3: time.Time round-trips as UTC with microseconds, with no
// string handling outside the driver.
func TestTimeRoundTrip(t *testing.T) {
	db := rawDB(t)
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	in := time.Date(2026, 7, 1, 13, 4, 5, 123456789, london) // BST, sub-microsecond
	until := in.Add(time.Hour)
	null := sql.NullTime{} // a Valuer returning nil

	if _, err := db.ExecContext(ctx, `INSERT INTO ev VALUES (?, ?, ?, ?, ?)`,
		uuid.Must(uuid.NewV7()), "t", in, null, &until); err != nil {
		t.Fatal(err)
	}

	var raw string
	var got time.Time
	var maybe *time.Time
	var gotUntil time.Time
	if err := db.QueryRowContext(ctx, `SELECT happened_at, happened_at AS raw, maybe_at, locked_until FROM ev`).
		Scan(&got, &raw, &maybe, &gotUntil); err != nil {
		t.Fatal(err)
	}
	if raw != "2026-07-01T12:04:05.123457Z" {
		t.Errorf("stored %q", raw)
	}
	want := time.Date(2026, 7, 1, 12, 4, 5, 123457000, time.UTC)
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("happened_at = %v, want %v in UTC", got, want)
	}
	if maybe != nil {
		t.Errorf("maybe_at = %v, want nil", maybe)
	}
	if !gotUntil.Equal(until.Round(time.Microsecond)) {
		t.Errorf("locked_until = %v, want %v", gotUntil, until)
	}

	// sql.NullTime with a value, and scanning into one.
	var nt sql.NullTime
	if _, err := db.ExecContext(ctx, `UPDATE ev SET maybe_at = ?`, sql.NullTime{Time: in, Valid: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT maybe_at FROM ev`).Scan(&nt); err != nil || !nt.Valid || !nt.Time.Equal(want) {
		t.Errorf("NullTime round trip = %v, %v", nt, err)
	}
}

func TestTimeTextOrderIsTimeOrder(t *testing.T) {
	db := rawDB(t)
	base := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	steps := []time.Duration{time.Second, 0, 999 * time.Millisecond, time.Microsecond, -time.Hour, 500 * time.Microsecond}
	for _, d := range steps {
		if _, err := db.ExecContext(ctx, `INSERT INTO ev (id, title, happened_at) VALUES (?, 'x', ?)`, uuid.Must(uuid.NewV7()), base.Add(d)); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT happened_at FROM ev ORDER BY happened_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var prev time.Time
	n := 0
	for rows.Next() {
		var at time.Time
		if err := rows.Scan(&at); err != nil {
			t.Fatal(err)
		}
		if at.Before(prev) {
			t.Fatalf("%v sorted after %v", at, prev)
		}
		prev = at
		n++
	}
	if err := rows.Err(); err != nil || n != len(steps) {
		t.Fatalf("read %d rows, err %v", n, err)
	}
}

// Only columns named as timestamps are converted: user text that looks like
// one stays exactly as typed.
func TestTimestampShapedTextIsLeftAlone(t *testing.T) {
	db := rawDB(t)
	title := "2026-01-01T00:00:00.000000Z"
	if _, err := db.ExecContext(ctx, `INSERT INTO ev (id, title, happened_at) VALUES (?, ?, ?)`, uuid.Must(uuid.NewV7()), title, time.Now()); err != nil {
		t.Fatal(err)
	}
	var got string
	var anyVal any
	if err := db.QueryRowContext(ctx, `SELECT title, title FROM ev`).Scan(&got, &anyVal); err != nil {
		t.Fatal(err)
	}
	if got != title || anyVal != title {
		t.Fatalf("title came back as %q / %#v", got, anyVal)
	}
	// A timestamp column holding something else is delivered unchanged,
	// so Scan into time.Time fails loudly rather than guessing.
	if _, err := db.ExecContext(ctx, `UPDATE ev SET happened_at = 'not a time'`); err != nil {
		t.Fatal(err)
	}
	var at time.Time
	if err := db.QueryRowContext(ctx, `SELECT happened_at FROM ev`).Scan(&at); err == nil {
		t.Fatal("scanned a malformed timestamp into time.Time")
	}
}

func TestUUIDArguments(t *testing.T) {
	db := rawDB(t)
	id := uuid.Must(uuid.NewV7())
	if _, err := db.ExecContext(ctx, `INSERT INTO ev (id, title, happened_at) VALUES (?, 'x', ?)`, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	var got uuid.UUID
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT id, id FROM ev WHERE id = ?`, id).Scan(&got, &raw); err != nil {
		t.Fatal(err)
	}
	if got != id || raw != strings.ToLower(id.String()) || len(raw) != 36 {
		t.Fatalf("id = %v, raw %q", got, raw)
	}
	var nu uuid.NullUUID
	if err := db.QueryRowContext(ctx, `SELECT maybe_at FROM ev`).Scan(&nu); err != nil || nu.Valid {
		t.Fatalf("NULL into NullUUID = %v, %v", nu, err)
	}
}

func TestCasefold(t *testing.T) {
	db := rawDB(t)
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"KATE", "kate", true},
		{"Straße", "STRASSE", true},
		{"ÉCOLE", "école", true},
		{"ДЕЛО", "дело", true},
		{"ΣΊΣΥΦΟΣ", "σίσυφος", true},
		{"kate", "kâte", false},
	} {
		var same bool
		if err := db.QueryRowContext(ctx, `SELECT casefold(?) = casefold(?)`, tc.a, tc.b).Scan(&same); err != nil {
			t.Fatal(err)
		}
		if same != tc.same {
			t.Errorf("casefold(%q) = casefold(%q): %v, want %v", tc.a, tc.b, same, tc.same)
		}
	}
	var lowerSame, isNull bool
	if err := db.QueryRowContext(ctx, `SELECT lower('ДЕЛО') = lower('дело'), casefold(NULL) IS NULL`).Scan(&lowerSame, &isNull); err != nil {
		t.Fatal(err)
	}
	if lowerSame {
		t.Error("lower() now folds Cyrillic; casefold may no longer be needed")
	}
	if !isNull {
		t.Error("casefold(NULL) is not NULL")
	}
}

// ADR 14, check 1: the driver build has FTS5 with the tokenizers the search
// slice needs. Kept as a test so a driver upgrade can't drop them unnoticed.
func TestFTS5Tokenizers(t *testing.T) {
	db := rawDB(t)
	for _, stmt := range []string{
		`CREATE TABLE doc (rid INTEGER PRIMARY KEY, title TEXT NOT NULL, body TEXT NOT NULL) STRICT`,
		`CREATE VIRTUAL TABLE doc_fts USING fts5(title, body, content='doc', content_rowid='rid', tokenize='porter unicode61 remove_diacritics 2')`,
		`CREATE VIRTUAL TABLE doc_tri USING fts5(title, content='doc', content_rowid='rid', tokenize='trigram remove_diacritics 1')`,
		`INSERT INTO doc (title, body) VALUES ('Printers jammed', 'Café on floor 2'), ('Password reset', 'Ünïcödé test')`,
		`INSERT INTO doc_fts (doc_fts) VALUES ('rebuild')`,
		`INSERT INTO doc_tri (doc_tri) VALUES ('rebuild')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	match := func(query, arg string) []string {
		t.Helper()
		rows, err := db.QueryContext(ctx, query, arg)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		defer rows.Close()
		var titles []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			titles = append(titles, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return titles
	}
	const fts = `SELECT d.title FROM doc_fts f JOIN doc d ON d.rid = f.rowid WHERE doc_fts MATCH ? ORDER BY bm25(doc_fts, 10.0, 1.0)`
	const tri = `SELECT d.title FROM doc_tri f JOIN doc d ON d.rid = f.rowid WHERE f.title LIKE ?`
	for _, tc := range []struct{ query, arg, want string }{
		{fts, `"printer"`, "Printers jammed"}, // stemming
		{fts, `"cafe"`, "Printers jammed"},    // diacritics folded
		{fts, `"UNICODE"`, "Password reset"},  // case and diacritics
		{tri, `%SSWOR%`, "Password reset"},    // substring, any case
	} {
		got := match(tc.query, tc.arg)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s with %q = %v, want [%s]", tc.query, tc.arg, got, tc.want)
		}
	}
}
