// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package pgtest gives integration tests a fresh, empty Postgres database.
//
// By default one Postgres container per test binary is started with
// Testcontainers. Set LINNET_TEST_DATABASE_URL to an admin connection string
// (a role allowed to CREATE DATABASE) to use an existing server instead.
// Each call to New creates its own database, so tests can run in parallel
// without sharing state. Integration tests are skipped under -short.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// Image is the Postgres image used with Testcontainers.
const Image = "postgres:18-alpine"

var (
	adminOnce sync.Once
	adminURL  string
	adminErr  error
)

func admin() (string, error) {
	adminOnce.Do(func() {
		if u := os.Getenv("LINNET_TEST_DATABASE_URL"); u != "" {
			adminURL = u
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		// The container is reaped by Testcontainers' Ryuk when the test binary exits.
		c, err := tcpostgres.Run(ctx, Image,
			tcpostgres.WithDatabase("postgres"),
			tcpostgres.WithUsername("postgres"),
			tcpostgres.WithPassword("postgres"),
			tcpostgres.BasicWaitStrategies(),
		)
		if err != nil {
			adminErr = fmt.Errorf("start postgres container (set LINNET_TEST_DATABASE_URL to use an existing server): %w", err)
			return
		}
		adminURL, adminErr = c.ConnectionString(ctx, "sslmode=disable")
	})
	return adminURL, adminErr
}

// New creates an empty database and returns a pool connected to it. The
// database is dropped when the test ends.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	base, err := admin()
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	adminConn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	name := "linnet_test_" + randomSuffix(t)
	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		_ = adminConn.Close(ctx)
		t.Fatalf("create database: %v", err)
	}
	_ = adminConn.Close(ctx)

	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse admin URL: %v", err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()
		c, err := pgx.Connect(context.Background(), base)
		if err != nil {
			t.Logf("cleanup: connect admin: %v", err)
			return
		}
		defer c.Close(context.Background())
		if _, err := c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("cleanup: drop database %s: %v", name, err)
		}
	})
	return pool
}

func randomSuffix(t testing.TB) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}
