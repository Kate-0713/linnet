// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tokens_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tokens"
	"github.com/kate-0713/linnet/internal/validate"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func TestTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := storetest.New(t)
	c := &clock{t: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	svc := tokens.NewService(db, c.Now)
	user := uuid.Must(uuid.NewV7())
	if _, err := db.ExecContext(ctx, `INSERT INTO users (id, username, display_name) VALUES (?, 'tess', 'Tess')`, user); err != nil {
		t.Fatal(err)
	}
	actor := audit.Actor{UserID: user, Username: "tess"}
	mk := func(name string, days int, scopes ...string) (tokens.Token, string, error) {
		return svc.Create(ctx, actor, user, tokens.CreateInput{Name: name, Scopes: scopes, ExpiresInDays: days})
	}

	tok, secret, err := mk("Script", 30, "tickets:write", "tickets:read", "tickets:write")
	if err != nil {
		t.Fatal(err)
	}
	if len(tok.Scopes) != 2 || tok.Scopes[0] != rbac.ScopeTicketsRead || tok.Prefix != secret[:12] {
		t.Errorf("token %+v", tok)
	}
	var fe validate.FieldErrors
	if _, _, err := mk("script", 30, "tickets:read"); !errors.As(err, &fe) || fe["name"] == "" {
		t.Errorf("duplicate name: %v", err)
	}
	if _, _, err := mk("Other", 30); !errors.As(err, &fe) || fe["scopes"] == "" {
		t.Errorf("no scopes: %v", err)
	}

	p, err := svc.Authenticate(ctx, secret, "203.0.113.9")
	if err != nil || p.UserID != user || !p.Allowed.Has(rbac.TicketNote) || p.Allowed.Has(rbac.DeptAdmin) {
		t.Fatalf("authenticate: %+v %v", p, err)
	}
	ts, _ := svc.List(ctx, user)
	if ts[0].LastUsedAt == nil || ts[0].LastUsedIP != "203.0.113.9" {
		t.Errorf("not touched: %+v", ts[0])
	}
	for _, bad := range []string{"", "lnt_", secret + "x", secret[4:], "lnt_" + secret} {
		if _, err := svc.Authenticate(ctx, bad, ""); !errors.Is(err, tokens.ErrInvalid) {
			t.Errorf("Authenticate(%q) = %v", bad, err)
		}
	}

	// Expired at the boundary, and pruned a week after.
	c.Add(30 * 24 * time.Hour)
	if _, err := svc.Authenticate(ctx, secret, ""); !errors.Is(err, tokens.ErrInvalid) {
		t.Errorf("expired token: %v", err)
	}
	if n, _ := svc.PruneExpired(ctx); n != 0 {
		t.Errorf("pruned %d too early", n)
	}
	c.Add(8 * 24 * time.Hour)
	if n, _ := svc.PruneExpired(ctx); n != 1 {
		t.Errorf("pruned %d", n)
	}

	// At most MaxPerUser.
	for i := range tokens.MaxPerUser {
		if _, _, err := mk(fmt.Sprintf("t%d", i), 0, "tickets:read"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := mk("one more", 0, "tickets:read"); !errors.As(err, &fe) {
		t.Errorf("over the limit: %v", err)
	}
	if err := svc.Revoke(ctx, actor, uuid.Must(uuid.NewV7()), tok.ID); !errors.Is(err, tokens.ErrNotFound) {
		t.Errorf("revoke for the wrong user: %v", err)
	}
}
