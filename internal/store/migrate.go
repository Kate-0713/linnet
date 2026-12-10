// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var embedded embed.FS

// Migrations returns the embedded migration files.
func Migrations() fs.FS {
	sub, err := fs.Sub(embedded, "migrations")
	if err != nil {
		panic(err) // unreachable: the directory is embedded at build time
	}
	return sub
}

// NewMigrator returns a goose provider for the embedded migrations on db's
// writer. Each migration runs in its own write transaction. No migration
// lock is needed: the instance lock already means one process per database.
//
// Don't Close the provider: goose's Close closes the connection it was
// given, which is the store's writer. Close the DB instead.
func NewMigrator(db *DB) (*goose.Provider, error) {
	return newProvider(db.w, Migrations())
}

func newProvider(w *sql.DB, fsys fs.FS) (*goose.Provider, error) {
	return goose.NewProvider(goose.DialectSQLite3, w, fsys)
}

func migrate(ctx context.Context, w *sql.DB, log *slog.Logger) error {
	p, err := newProvider(w, Migrations())
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	// No p.Close(): it would close the writer (see NewMigrator).

	results, err := p.Up(ctx)
	for _, r := range results {
		log.Info("migration applied", "version", r.Source.Version, "file", r.Source.Path, "duration_ms", r.Duration.Milliseconds())
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	v, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	log.Info("schema up to date", "version", v)
	return nil
}
