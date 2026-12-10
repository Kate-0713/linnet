// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"testing"

	"github.com/google/uuid"
)

func matches(t *testing.T, db *DB, table, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE "+table+" MATCH ?", query).Scan(&n); err != nil {
		t.Fatalf("%s MATCH %s: %v", table, query, err)
	}
	return n
}

func seedTicket(t *testing.T, db *DB, title, desc string) (ticket, dept uuid.UUID) {
	t.Helper()
	user, dept, ticket := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO users (id, username, display_name) VALUES (?, 'u', 'U')`, []any{user}},
		{`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT')`, []any{dept}},
		{`INSERT INTO tickets (id, department_id, number, title, description_md, requester_id, priority) VALUES (?, ?, 1, ?, ?, ?, 3)`, []any{ticket, dept, title, desc, user}},
		{`INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES (?, ?, ?, ?, 'The firmware again', 'internal')`, []any{uuid.Must(uuid.NewV7()), ticket, dept, user}},
	} {
		if _, err := db.ExecContext(ctx, s.q, s.args...); err != nil {
			t.Fatalf("%s: %v", s.q, err)
		}
	}
	return ticket, dept
}

// The triggers keep the search indexes in step with tickets and messages.
func TestSearchIndexesFollowWrites(t *testing.T) {
	db, _ := openTemp(t)
	ticket, _ := seedTicket(t, db, "Printer jammed", "Tray two")
	if matches(t, db, "tickets_fts", "printer") != 1 || matches(t, db, "tickets_fts", "tray") != 1 || matches(t, db, "messages_fts", "firmware") != 1 {
		t.Fatal("new ticket or message not indexed")
	}
	if matches(t, db, "tickets_title_trgm", `"rin"`) != 1 {
		t.Fatal("new title not in the trigram index")
	}
	if _, err := db.ExecContext(ctx, `UPDATE tickets SET title = 'Scanner offline', description_md = 'Floor three' WHERE id = ?`, ticket); err != nil {
		t.Fatal(err)
	}
	if matches(t, db, "tickets_fts", "printer") != 0 || matches(t, db, "tickets_fts", "scanner") != 1 || matches(t, db, "tickets_fts", "tray") != 0 {
		t.Fatal("edited ticket not reindexed")
	}
	if matches(t, db, "tickets_title_trgm", `"rin"`) != 0 || matches(t, db, "tickets_title_trgm", `"can"`) != 1 {
		t.Fatal("edited title not reindexed in the trigram index")
	}
	// An update that doesn't touch the text (status, the updated_at
	// trigger) leaves the index alone and correct.
	if _, err := db.ExecContext(ctx, `UPDATE tickets SET priority = 1 WHERE id = ?`, ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO tickets_fts (tickets_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Fatalf("index out of step after updates: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM tickets WHERE id = ?`, ticket); err != nil {
		t.Fatal(err)
	}
	if matches(t, db, "tickets_fts", "scanner") != 0 || matches(t, db, "messages_fts", "firmware") != 0 || matches(t, db, "tickets_title_trgm", `"can"`) != 0 {
		t.Fatal("deleted ticket or its messages still indexed")
	}
}

// An index that has drifted from its table (as after a VACUUM renumbers
// rowids) is rebuilt when the database is next opened.
func TestOpenRebuildsDriftedSearchIndex(t *testing.T) {
	db, dir := openTemp(t)
	if _, err := db.ExecContext(ctx, `DROP TRIGGER tickets_fts_insert`); err != nil {
		t.Fatal(err)
	}
	seedTicket(t, db, "Printer jammed", "")
	if matches(t, db, "tickets_fts", "printer") != 0 {
		t.Fatal("setup: the ticket was indexed anyway")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if matches(t, db, "tickets_fts", "printer") != 1 {
		t.Fatal("drifted index not rebuilt on open")
	}
}
