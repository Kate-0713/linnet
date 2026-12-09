// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package accounts_test

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/database"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/testutil/pgtest"
	"github.com/kate-0713/linnet/internal/validate"
)

const pw = "correct horse battery staple"

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	acc   *accounts.Service
	auth  *auth.Service
	clock *clock
	admin audit.Actor
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := pgtest.New(t)
	ctx := context.Background()
	if err := database.Migrate(ctx, pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := rbac.NewStore(pool).EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE roles SET require_mfa = false`); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
	h := auth.NewHasher(auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}, 4)
	authSvc, err := auth.NewService(pool, h, []byte("0123456789abcdef0123456789abcdef"), auth.Config{Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://help.example.org")
	e := &env{t: t, pool: pool, clock: c, auth: authSvc, acc: accounts.NewService(pool, h, base, accounts.Config{Now: c.Now})}
	e.admin = e.adminUser("root")
	return e
}

// adminUser creates an active system admin with a password and returns it as an actor.
func (e *env) adminUser(name string) audit.Actor {
	e.t.Helper()
	ctx := context.Background()
	u, link, err := e.acc.Invite(ctx, audit.Actor{}, accounts.InviteInput{Username: name, DisplayName: name})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.acc.RedeemLink(ctx, link.Value, pw, ""); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO user_global_roles (user_id, role_id) SELECT $1, id FROM roles WHERE key = 'system.admin'`, u.ID); err != nil {
		e.t.Fatal(err)
	}
	return audit.Actor{UserID: u.ID, Username: name, IP: "192.0.2.10"}
}

// member invites and activates a plain local user.
func (e *env) member(name string) uuid.UUID {
	e.t.Helper()
	u, link, err := e.acc.Invite(context.Background(), e.admin, accounts.InviteInput{Username: name, DisplayName: name})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.acc.RedeemLink(context.Background(), link.Value, pw, ""); err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

func (e *env) login(name, password string) error {
	_, err := e.auth.Login(context.Background(), name, password, auth.Meta{})
	return err
}

func (e *env) auditActions(target uuid.UUID) []string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT action FROM audit_log WHERE target_id = $1 ORDER BY created_at, id`, target)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		out = append(out, a)
	}
	return out
}

func TestInvite(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()

	t.Run("validation", func(t *testing.T) {
		_, _, err := e.acc.Invite(ctx, e.admin, accounts.InviteInput{Username: "kate@example.org", Email: "nope"})
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe["username"] == "" || fe["display_name"] == "" || fe["email"] == "" {
			t.Fatalf("err = %v", err)
		}
	})

	u, link, err := e.acc.Invite(ctx, e.admin, accounts.InviteInput{Username: "Kate", DisplayName: "Kate O", Email: "kate@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("link", func(t *testing.T) {
		if u.Status != accounts.StatusInvited || !u.Local {
			t.Errorf("user = %+v", u)
		}
		if !strings.HasPrefix(link.URL, "https://help.example.org/set-password#token=") || !strings.HasSuffix(link.URL, link.Value) {
			t.Errorf("URL = %s (token must be in the fragment)", link.URL)
		}
		if !link.ExpiresAt.Equal(e.clock.Now().Add(7 * 24 * time.Hour)) {
			t.Errorf("expires %v", link.ExpiresAt)
		}
		var n int
		_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM account_tokens WHERE token_hash = $1`, []byte(link.Value)).Scan(&n)
		if n != 0 {
			t.Error("raw token stored")
		}
	})

	t.Run("duplicate username or email", func(t *testing.T) {
		_, _, err := e.acc.Invite(ctx, e.admin, accounts.InviteInput{Username: "KATE", DisplayName: "x"})
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe["username"] != "is already taken" {
			t.Errorf("username clash: %v", err)
		}
		_, _, err = e.acc.Invite(ctx, e.admin, accounts.InviteInput{Username: "other", DisplayName: "x", Email: "KATE@example.org"})
		if !errors.As(err, &fe) || fe["email"] == "" {
			t.Errorf("email clash: %v", err)
		}
	})

	t.Run("invited user cannot sign in yet", func(t *testing.T) {
		if err := e.login("kate", ""); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("inspect", func(t *testing.T) {
		info, err := e.acc.InspectLink(ctx, link.Value)
		if err != nil || info.Kind != accounts.KindInvite || info.Username != "Kate" || info.DisplayName != "Kate O" {
			t.Fatalf("info = %+v, %v", info, err)
		}
	})

	t.Run("weak password refused and link kept", func(t *testing.T) {
		err := e.acc.RedeemLink(ctx, link.Value, "short", "")
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe["password"] == "" {
			t.Fatalf("err = %v", err)
		}
		if _, err := e.acc.InspectLink(ctx, link.Value); err != nil {
			t.Errorf("link used up by a failed attempt: %v", err)
		}
	})

	t.Run("accept", func(t *testing.T) {
		if err := e.acc.RedeemLink(ctx, link.Value, pw, "192.0.2.20"); err != nil {
			t.Fatal(err)
		}
		if err := e.login("kate", pw); err != nil {
			t.Fatalf("login after accepting: %v", err)
		}
		if got, _ := e.acc.GetUser(ctx, u.ID); got.Status != accounts.StatusActive {
			t.Errorf("status = %s", got.Status)
		}
		if err := e.acc.RedeemLink(ctx, link.Value, "another good password", ""); !errors.Is(err, accounts.ErrTokenInvalid) {
			t.Errorf("link reusable: %v", err)
		}
		if _, err := e.acc.InspectLink(ctx, link.Value); !errors.Is(err, accounts.ErrTokenInvalid) {
			t.Errorf("used link inspectable: %v", err)
		}
	})

	t.Run("audit trail", func(t *testing.T) {
		got := e.auditActions(u.ID)
		if len(got) != 2 || got[0] != "user.invited" || got[1] != "user.invite_accepted" {
			t.Errorf("audit = %v", got)
		}
		var actor string
		_ = e.pool.QueryRow(ctx, `SELECT actor_username FROM audit_log WHERE target_id = $1 AND action = 'user.invited'`, u.ID).Scan(&actor)
		if actor != "root" {
			t.Errorf("invite actor = %q", actor)
		}
	})
}

func TestReissueInvite(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	u, first, err := e.acc.Invite(ctx, e.admin, accounts.InviteInput{Username: "sam", DisplayName: "Sam"})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("expired invite", func(t *testing.T) {
		e.clock.Add(7*24*time.Hour + time.Second)
		if err := e.acc.RedeemLink(ctx, first.Value, pw, ""); !errors.Is(err, accounts.ErrTokenInvalid) {
			t.Fatalf("err = %v", err)
		}
	})

	second, err := e.acc.ReissueInvite(ctx, e.admin, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("old link revoked, new one works", func(t *testing.T) {
		if _, err := e.acc.InspectLink(ctx, first.Value); !errors.Is(err, accounts.ErrTokenInvalid) {
			t.Error("old link still valid")
		}
		if err := e.acc.RedeemLink(ctx, second.Value, pw, ""); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("refused once accepted", func(t *testing.T) {
		if _, err := e.acc.ReissueInvite(ctx, e.admin, u.ID); !errors.Is(err, accounts.ErrAlreadyAccepted) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestPasswordReset(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	sam := e.member("sam")
	res, err := e.auth.Login(ctx, "sam", pw, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	oldSession := res.Session.Token

	// Lock the account with wrong guesses.
	for range 5 {
		_ = e.login("sam", "wrong password!!")
	}
	if err := e.login("sam", pw); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatal("account not locked")
	}

	first, err := e.acc.IssuePasswordReset(ctx, e.admin, sam)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.acc.IssuePasswordReset(ctx, e.admin, sam)
	if err != nil {
		t.Fatal(err)
	}
	if !second.ExpiresAt.Equal(e.clock.Now().Add(24 * time.Hour)) {
		t.Errorf("reset expires %v, want 24h", second.ExpiresAt)
	}
	if err := e.acc.RedeemLink(ctx, first.Value, "a brand new password", ""); !errors.Is(err, accounts.ErrTokenInvalid) {
		t.Error("superseded reset link still works")
	}
	if err := e.acc.RedeemLink(ctx, second.Value, "a brand new password", ""); err != nil {
		t.Fatal(err)
	}

	if err := e.login("sam", pw); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Error("old password still works")
	}
	if err := e.login("sam", "a brand new password"); err != nil {
		t.Errorf("new password (lockout should be cleared): %v", err)
	}
	if _, err := e.auth.Authenticate(ctx, oldSession); !errors.Is(err, auth.ErrNoSession) {
		t.Error("session from before the reset survived")
	}
	if got := e.auditActions(sam); got[len(got)-1] != "user.password_reset_completed" {
		t.Errorf("audit = %v", got)
	}
}

// Every refusal rule for admin actions, in one table.
func TestAdminActionGuards(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	active := e.member("active")
	invited, _, err := e.acc.Invite(ctx, e.admin, accounts.InviteInput{Username: "invited", DisplayName: "I"})
	if err != nil {
		t.Fatal(err)
	}
	sso := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO users (id, username, display_name) VALUES ($1, 'sso', 'SSO')`, sso); err != nil {
		t.Fatal(err)
	}
	gone := e.member("gone")
	if err := e.acc.Deactivate(ctx, e.admin, gone); err != nil {
		t.Fatal(err)
	}

	reset := func(id uuid.UUID) error { _, err := e.acc.IssuePasswordReset(ctx, e.admin, id); return err }
	reissue := func(id uuid.UUID) error { _, err := e.acc.ReissueInvite(ctx, e.admin, id); return err }
	tests := []struct {
		name string
		op   func(uuid.UUID) error
		id   uuid.UUID
		want error
	}{
		{"reset own password", reset, e.admin.UserID, accounts.ErrSelf},
		{"reset own MFA", func(id uuid.UUID) error { return e.acc.ResetMFA(ctx, e.admin, id) }, e.admin.UserID, accounts.ErrSelf},
		{"deactivate yourself", func(id uuid.UUID) error { return e.acc.Deactivate(ctx, e.admin, id) }, e.admin.UserID, accounts.ErrSelf},
		{"reset for SSO user", reset, sso, accounts.ErrNotLocal},
		{"reset before invite accepted", reset, invited.ID, accounts.ErrInvitePending},
		{"reset for deactivated user", reset, gone, accounts.ErrInactive},
		{"reissue for SSO user", reissue, sso, accounts.ErrNotLocal},
		{"reissue after acceptance", reissue, active, accounts.ErrAlreadyAccepted},
		{"reissue for deactivated user", reissue, gone, accounts.ErrInactive},
		{"unknown user", reset, uuid.Must(uuid.NewV7()), accounts.ErrUserNotFound},
		{"reset for active local user", reset, active, nil},
		{"reissue for pending invite", reissue, invited.ID, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.op(tt.id); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestDeactivateAndActivate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	sam := e.member("sam")
	res, err := e.auth.Login(ctx, "sam", pw, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	link, err := e.acc.IssuePasswordReset(ctx, e.admin, sam)
	if err != nil {
		t.Fatal(err)
	}

	if err := e.acc.Deactivate(ctx, e.admin, sam); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.Authenticate(ctx, res.Session.Token); !errors.Is(err, auth.ErrNoSession) {
		t.Error("session survived deactivation")
	}
	if err := e.login("sam", pw); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Error("deactivated user signed in")
	}
	if err := e.acc.RedeemLink(ctx, link.Value, "a brand new password", ""); !errors.Is(err, accounts.ErrTokenInvalid) {
		t.Error("reset link survived deactivation")
	}
	if u, _ := e.acc.GetUser(ctx, sam); u.Status != accounts.StatusDeactivated {
		t.Errorf("status = %s", u.Status)
	}
	if err := e.acc.Deactivate(ctx, e.admin, sam); err != nil {
		t.Errorf("deactivating twice: %v", err)
	}

	if err := e.acc.Activate(ctx, e.admin, sam); err != nil {
		t.Fatal(err)
	}
	if err := e.login("sam", pw); err != nil {
		t.Errorf("reactivated user can't sign in: %v", err)
	}
	if got := e.auditActions(sam); len(got) != 5 || got[3] != "user.deactivated" || got[4] != "user.activated" {
		// invited, accepted, reset issued, deactivated, activated
		t.Errorf("audit = %v", got)
	}
}

func TestLastAdminGuard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	second := e.adminUser("second")

	// Each admin tries to deactivate the other at the same moment: only one
	// may succeed, or there would be no admin left.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Go(func() { errs[0] = e.acc.Deactivate(ctx, e.admin, second.UserID) })
	wg.Go(func() { errs[1] = e.acc.Deactivate(ctx, second, e.admin.UserID) })
	wg.Wait()
	ok, last := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, accounts.ErrLastAdmin):
			last++
		default:
			t.Errorf("unexpected: %v", err)
		}
	}
	if ok != 1 || last != 1 {
		t.Fatalf("succeeded=%d refused=%d, want 1 and 1", ok, last)
	}
	var active int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM users u JOIN user_global_roles g ON g.user_id = u.id JOIN roles r ON r.id = g.role_id WHERE r.key = 'system.admin' AND u.active`).Scan(&active)
	if active != 1 {
		t.Errorf("%d active admins left", active)
	}
}

func TestResetMFA(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	sam := e.member("sam")
	// Enrol directly: this test is about the admin reset, not enrolment.
	if _, err := e.auth.BeginTOTP(ctx, sam, pw); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE users SET mfa_enabled_at = now() WHERE id = $1`, sam); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO recovery_codes (id, user_id, code_hash) VALUES ($1, $2, $3)`, uuid.Must(uuid.NewV7()), sam, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	res, err := e.auth.Login(ctx, "sam", pw, auth.Meta{})
	if err != nil || res.Challenge == nil {
		t.Fatalf("want an MFA challenge: %+v %v", res, err)
	}

	if err := e.acc.ResetMFA(ctx, e.admin, sam); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.CompleteMFA(ctx, res.Challenge.Token, "123456", auth.Meta{}); !errors.Is(err, auth.ErrChallengeInvalid) {
		t.Errorf("pending MFA login survived the reset: %v", err)
	}
	var codes int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM recovery_codes WHERE user_id = $1`, sam).Scan(&codes)
	if codes != 0 {
		t.Errorf("%d recovery codes left", codes)
	}
	res, err = e.auth.Login(ctx, "sam", pw, auth.Meta{})
	if err != nil || res.Session == nil {
		t.Errorf("login after MFA reset: %+v %v", res, err)
	}
	if got := e.auditActions(sam); got[len(got)-1] != "user.mfa_reset" {
		t.Errorf("audit = %v", got)
	}
}

func TestListUsers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	for _, n := range []string{"a", "b", "c", "d"} {
		e.member(n)
	}
	var all []accounts.User
	var cursor *uuid.UUID
	for pages := 0; ; pages++ {
		page, next, err := e.acc.ListUsers(ctx, cursor, "", 2)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page...)
		if next == nil {
			break
		}
		if pages > 5 {
			t.Fatal("pagination does not end")
		}
		cursor = next
	}
	if len(all) != 5 { // root + 4
		t.Fatalf("%d users", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].ID.String() <= all[i-1].ID.String() {
			t.Error("not in ID order")
		}
	}
	if all[0].Username != "root" || all[0].Status != accounts.StatusActive {
		t.Errorf("first = %+v", all[0])
	}
}

func TestListUsersSearch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	for _, in := range []accounts.InviteInput{
		{Username: "alice", DisplayName: "Alice Smith", Email: "a.smith@example.org"},
		{Username: "bob_1", DisplayName: "Bob One"},
		{Username: "bobx1", DisplayName: "Bob X"},
	} {
		if _, _, err := e.acc.Invite(ctx, e.admin, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"SMITH", []string{"alice"}},        // display name, any case
		{"a.smith@", []string{"alice"}},     // email
		{"bob", []string{"bob_1", "bobx1"}}, // username
		{"b_1", []string{"bob_1"}},          // _ is literal, not "any character"
		{"%", nil},                          // % is literal too
		{`\`, nil},                          // a lone backslash is not an escape error
		{"  alice  ", []string{"alice"}},    // trimmed
		{"nobody", nil},
	} {
		got, _, err := e.acc.ListUsers(ctx, nil, tc.q, 50)
		if err != nil {
			t.Fatalf("%q: %v", tc.q, err)
		}
		var names []string
		for _, u := range got {
			names = append(names, u.Username)
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("%q: got %v, want %v", tc.q, names, tc.want)
		}
	}
}
