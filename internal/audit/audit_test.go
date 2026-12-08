// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/database"
	"github.com/kate-0713/linnet/internal/testutil/pgtest"
)

func migrated(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.New(t)
	if err := database.Migrate(context.Background(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestRecord(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	actor, target := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())

	err := audit.Record(ctx, pool, audit.Entry{
		Actor:  audit.Actor{UserID: actor, Username: "kate", IP: "192.0.2.1"},
		Action: "user.deactivated", TargetType: "user", TargetID: target,
		Details: map[string]any{"reason": "left"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(ctx, pool, audit.Entry{Action: "system.setup_completed"}); err != nil {
		t.Fatalf("system actor: %v", err)
	}

	var gotActor, gotTarget *uuid.UUID
	var username, action, ip string
	var details []byte
	if err := pool.QueryRow(ctx, `SELECT actor_id, actor_username, action, target_id, details, ip FROM audit_log WHERE action = 'user.deactivated'`).
		Scan(&gotActor, &username, &action, &gotTarget, &details, &ip); err != nil {
		t.Fatal(err)
	}
	var d map[string]string
	_ = json.Unmarshal(details, &d)
	if gotActor == nil || *gotActor != actor || gotTarget == nil || *gotTarget != target || username != "kate" || ip != "192.0.2.1" || d["reason"] != "left" {
		t.Errorf("row = %v %q %q %v %s %q", gotActor, username, action, gotTarget, details, ip)
	}
	var nullActor *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT actor_id FROM audit_log WHERE action = 'system.setup_completed'`).Scan(&nullActor); err != nil || nullActor != nil {
		t.Errorf("system actor stored as %v (%v)", nullActor, err)
	}

	t.Run("malformed action rejected", func(t *testing.T) {
		if err := audit.Record(ctx, pool, audit.Entry{Action: "Deactivated User"}); err == nil {
			t.Error("accepted")
		}
	})
}

func TestRolledBackWithTheAction(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	boom := errors.New("action failed")
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, audit.Entry{Action: "user.deactivated"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&n)
	if n != 0 {
		t.Errorf("%d entries survived a rolled-back action", n)
	}
}

func TestAppendOnly(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	ctx := context.Background()
	if err := audit.Record(ctx, pool, audit.Entry{Action: "user.invited"}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`UPDATE audit_log SET action = 'user.nothing_to_see'`,
		`DELETE FROM audit_log`,
		`TRUNCATE audit_log`,
	} {
		t.Run(sql, func(t *testing.T) {
			_, err := pool.Exec(ctx, sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("err = %v, want insufficient_privilege", err)
			}
		})
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.invited'`).Scan(&n)
	if n != 1 {
		t.Errorf("entry altered: count = %d", n)
	}
}
