// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
)

// sqlc takes the first column override that matches and ignores
// `nullable` on column overrides, so the globs in sqlc.yaml would give a
// nullable ID or timestamp a non-pointer type, and scanning a NULL into it
// fails at run time. Booleans and JSON have no glob at all. This checks
// sqlc.yaml lists every such column by name with a suitable type.
func TestSQLCOverrides(t *testing.T) {
	raw, err := os.ReadFile("../../sqlc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// One override per line: - {column: table.col, go_type: ...}
	re := regexp.MustCompile(`(?m)^\s*- \{column: (\w+\.\w+), go_type: (.*)\}\s*$`)
	overrides := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
		overrides[m[1]] = m[2]
	}
	if len(overrides) < 20 {
		t.Fatalf("found %d column overrides; has sqlc.yaml's layout changed?", len(overrides))
	}

	db := storetest.New(t)
	rows, err := db.QueryContext(ctx, `
		SELECT m.name, c.name, c."notnull" OR c.pk > 0, m.sql
		FROM sqlite_schema m
		JOIN pragma_table_list l ON l.name = m.name AND l.schema = 'main' AND l.type = 'table',
		     pragma_table_info(m.name) c
		WHERE m.name NOT LIKE 'sqlite_%' AND m.name <> 'goose_db_version'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, col, sql string
		var notNull bool
		if err := rows.Scan(&table, &col, &notNull, &sql); err != nil {
			t.Fatal(err)
		}
		name := table + "." + col
		got := overrides[name]
		isID := col == "id" || strings.HasSuffix(col, "_id") || col == "created_by"
		switch {
		case (table == "instance_settings" || table == "backup_schedule" || table == "attachment_storage") && col == "id": // singletons
		case col == "external_id": // another system's ID: text, not a UUID
			if !strings.Contains(got, "type: string, pointer: true") {
				t.Errorf("%s is nullable text: sqlc.yaml needs a *string override, has %q", name, got)
			}
		case !notNull && isID:
			if !strings.Contains(got, "NullUUID") {
				t.Errorf("%s is a nullable ID: sqlc.yaml needs a uuid.NullUUID override, has %q", name, got)
			}
		case !notNull && store.IsTimeColumn(col):
			if !strings.Contains(got, "pointer: true") {
				t.Errorf("%s is a nullable timestamp: sqlc.yaml needs a *time.Time override, has %q", name, got)
			}
		case strings.Contains(sql, "CHECK ("+col+" IN (0, 1))"):
			if got != "bool" {
				t.Errorf("%s is a boolean: sqlc.yaml needs a bool override, has %q", name, got)
			}
		case strings.Contains(sql, "json_valid("+col+")"):
			if !strings.Contains(got, "store.JSON") && !strings.Contains(got, "store.StringList") {
				t.Errorf("%s holds JSON: sqlc.yaml needs a store.JSON or store.StringList override, has %q", name, got)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
