// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import "testing"

// Migration 24 rebuilds attachments while kb_revision_files points at it.
// Every file, and every revision's list of files, must come through.
func TestChangesUpgradeKeepsFiles(t *testing.T) {
	db, _ := openTemp(t)
	p, err := NewMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 23); err != nil {
		t.Fatal(err)
	}
	must := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const (
		id    = "'01900000-0000-7000-8000-000000000001'"
		other = "'01900000-0000-7000-8000-000000000002'"
	)
	must(`INSERT INTO users (id, username, display_name) VALUES (` + id + `, 'sam', 'Sam')`)
	must(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (` + id + `, 'IT', 'it', 'IT')`)
	must(`INSERT INTO kb_articles (id, department_id, created_by) VALUES (` + id + `, ` + id + `, ` + id + `)`)
	must(`INSERT INTO kb_revisions (id, department_id, article_id, number, title, body_md, author_id)
		VALUES (` + id + `, ` + id + `, ` + id + `, 1, 'VPN', '', ` + id + `)`)
	must(`INSERT INTO attachments (id, department_id, kb_article_id, uploader_id, filename, content_type, size_bytes, sha256)
		VALUES (` + id + `, ` + id + `, ` + id + `, ` + id + `, 'a.txt', 'text/plain', 1, zeroblob(32))`)
	must(`INSERT INTO kb_revision_files (revision_id, attachment_id, article_id, department_id)
		VALUES (` + id + `, ` + id + `, ` + id + `, ` + id + `)`)

	check := func(when string) {
		t.Helper()
		var n int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM kb_revision_files f
			JOIN attachments a ON a.id = f.attachment_id`).Scan(&n)
		if err != nil || n != 1 {
			t.Errorf("%s: %d files listed by the revision, %v; want 1", when, n, err)
		}
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d broken foreign keys, %v", when, n, err)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("upgrade with data: %v", err)
	}
	check("after upgrade")

	must(`INSERT INTO changes (id, department_id, number, title, type, risk, raised_by)
		VALUES (` + id + `, ` + id + `, 1, 'Patch', 'normal', 'low', ` + id + `)`)
	insert := `INSERT INTO attachments (id, department_id, change_id, uploader_id, filename, content_type, size_bytes, sha256)
		VALUES (` + other + `, ` + id + `, ` + id + `, ` + id + `, 'plan.txt', 'text/plain', 1, zeroblob(32))`
	must(insert)
	if _, err := db.ExecContext(ctx, `UPDATE attachments SET kb_article_id = `+id+` WHERE id = `+other); ConstraintOf(err) != Check {
		t.Errorf("two owners: %v, want a CHECK violation", err)
	}

	// Going back drops the change's files and keeps the rest.
	if _, err := p.DownTo(ctx, 23); err != nil {
		t.Fatalf("downgrade with data: %v", err)
	}
	check("after downgrade")
}
