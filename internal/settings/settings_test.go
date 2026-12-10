// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package settings_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/validate"
)

func TestTimezone(t *testing.T) {
	t.Parallel()
	pool := storetest.New(t)
	ctx := context.Background()
	svc := settings.NewService(pool)
	actor := audit.Actor{Username: "admin"}

	st, err := svc.Get(ctx)
	if err != nil || st.Timezone != "UTC" {
		t.Fatalf("default = %+v, %v", st, err)
	}
	for _, bad := range []string{"", "Local", "local", "Mars/Olympus_Mons", "Europe/London; DROP TABLE"} {
		_, err := svc.SetTimezone(ctx, actor, bad)
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe["timezone"] == "" {
			t.Errorf("SetTimezone(%q) err = %v", bad, err)
		}
	}
	st, err = svc.SetTimezone(ctx, actor, " Europe/London ")
	if err != nil || st.Timezone != "Europe/London" {
		t.Fatalf("set = %+v, %v", st, err)
	}
	if _, err := svc.SetTimezone(ctx, actor, "Europe/London"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'settings.updated'`).Scan(&n)
	if n != 1 {
		t.Errorf("audited %d times, want 1 (no-op not audited)", n)
	}
	loc, err := svc.Location(ctx)
	if err != nil || loc.String() != "Europe/London" {
		t.Errorf("Location = %v, %v", loc, err)
	}

	// A stored name that no longer loads falls back to UTC rather than
	// breaking search.
	if _, err := pool.ExecContext(ctx, `UPDATE instance_settings SET timezone = 'Gone/Away'`); err != nil {
		t.Fatal(err)
	}
	if loc, err := svc.Location(ctx); err != nil || loc.String() != "UTC" {
		t.Errorf("fallback = %v, %v", loc, err)
	}
}
