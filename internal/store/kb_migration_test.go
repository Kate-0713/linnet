// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import "testing"

// Migration 22 rebuilds the attachments table, so existing files must come
// through both ways.
func TestKBUpgradeKeepsAttachments(t *testing.T) {
	db, _ := openTemp(t)
	p, err := NewMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 21); err != nil {
		t.Fatal(err)
	}
	must := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const id = "'01900000-0000-7000-8000-000000000001'"
	must(`INSERT INTO users (id, username, display_name) VALUES (` + id + `, 'sam', 'Sam')`)
	must(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (` + id + `, 'IT', 'it', 'IT')`)
	must(`INSERT INTO tickets (id, department_id, number, title, requester_id, priority) VALUES (` + id + `, ` + id + `, 1, 'Printer', ` + id + `, 3)`)
	must(`INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES (` + id + `, ` + id + `, ` + id + `, ` + id + `, 'hi', 'internal')`)
	must(`INSERT INTO attachments (id, department_id, ticket_id, message_id, uploader_id, filename, content_type, size_bytes, sha256)
		VALUES (` + id + `, ` + id + `, ` + id + `, ` + id + `, ` + id + `, 'a.txt', 'text/plain', 1, zeroblob(32))`)

	check := func(when string) {
		t.Helper()
		var name string
		err := db.QueryRowContext(ctx, `SELECT a.filename FROM attachments a
			JOIN messages m ON m.id = a.message_id AND m.ticket_id = a.ticket_id AND m.visibility = 'internal'`).Scan(&name)
		if err != nil || name != "a.txt" {
			t.Errorf("%s: attachment = %q, %v", when, name, err)
		}
		var broken int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&broken); err != nil || broken != 0 {
			t.Errorf("%s: %d broken foreign keys, %v", when, broken, err)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("upgrade with data: %v", err)
	}
	check("after upgrade")

	// A file has exactly one owner.
	for name, q := range map[string]string{
		"no owner": `INSERT INTO attachments (id, department_id, uploader_id, filename, content_type, size_bytes, sha256)
			VALUES ('01900000-0000-7000-8000-000000000002', ` + id + `, ` + id + `, 'b.txt', 'text/plain', 1, zeroblob(32))`,
		"two owners": `UPDATE attachments SET kb_article_id = ` + id,
	} {
		if _, err := db.ExecContext(ctx, q); ConstraintOf(err) != Check {
			t.Errorf("%s: %v, want a CHECK violation", name, err)
		}
	}
	// Deleting the message still takes its files with it.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var left int
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages`); err != nil {
		t.Error(err)
	} else if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM attachments`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d attachments after deleting the message, %v", left, err)
	}
	_ = tx.Rollback()

	if _, err := p.DownTo(ctx, 21); err != nil {
		t.Fatalf("downgrade with data: %v", err)
	}
	check("after downgrade")
}
