// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import "testing"

func TestV3GroundworkUpgrade(t *testing.T) {
	db, _ := openTemp(t)
	p, err := NewMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) error {
		_, err := db.ExecContext(ctx, q)
		return err
	}
	must := func(q string) {
		t.Helper()
		if err := exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const custom, builtin = "01900000-0000-7000-8000-000000000001", "01900000-0000-7000-8000-000000000002"
	must(`INSERT INTO roles (id, name, scope) VALUES ('` + custom + `', 'Triage', 'department')`)
	must(`INSERT INTO roles (id, key, name, scope, built_in) VALUES ('` + builtin + `', 'x', 'X', 'department', 1)`)
	must(`INSERT INTO users (id, username, display_name) VALUES ('` + custom + `', 'sam', 'Sam')`)
	must(`INSERT INTO users (id, username, display_name) VALUES ('` + builtin + `', 'kim', 'Kim')`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("upgrade with data: %v", err)
	}

	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM roles WHERE reviewed_permissions IS NOT NULL`).Scan(&n); err != nil || n != 1 {
		t.Errorf("reviewed roles = %d, %v; want only the custom one", n, err)
	}

	must(`UPDATE users SET external_source = 'glpi', external_id = '7' WHERE username = 'sam'`)
	for name, q := range map[string]string{
		"duplicate reference": `UPDATE users SET external_source = 'glpi', external_id = '7' WHERE username = 'kim'`,
		"source without id":   `UPDATE users SET external_source = 'glpi' WHERE username = 'kim'`,
		"id without source":   `UPDATE users SET external_id = '8' WHERE username = 'kim'`,
		"empty id":            `UPDATE users SET external_source = 'glpi', external_id = '' WHERE username = 'kim'`,
	} {
		if exec(q) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// The same ID from another system is a different record.
	must(`UPDATE users SET external_source = 'zammad', external_id = '7' WHERE username = 'kim'`)
}
