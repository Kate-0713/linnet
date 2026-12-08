// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kate-0713/linnet/internal/database"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/testutil/pgtest"
	"github.com/kate-0713/linnet/internal/validate"
)

var testSecret = []byte("0123456789abcdef0123456789abcdef")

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
	pool  *pgxpool.Pool
	svc   *Service
	clock *clock
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := pgtest.New(t)
	ctx := context.Background()
	if err := database.Migrate(ctx, pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := rbac.NewStore(pool).EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
	svc, err := NewService(pool, NewHasher(testArgon2, 4), testSecret, Config{Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	return env{pool: pool, clock: c, svc: svc}
}

// addUser creates an active user with a local identity and returns its ID.
func (e env) addUser(t *testing.T, username, password string, h *Hasher) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	if h == nil {
		h = e.svc.hasher
	}
	hash, err := h.Hash(ctx, password)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO users (id, username, display_name) VALUES ($1, $2, 'Test')`, id, username); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO identities (id, user_id, provider, subject, password_hash) VALUES ($1, $2, 'local', $2::uuid::text, $3)`,
		uuid.Must(uuid.NewV7()), id, hash); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e env) failures(t *testing.T, user uuid.UUID) (int, *time.Time) {
	t.Helper()
	var n int
	var until *time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT failed_attempts, locked_until FROM identities WHERE user_id = $1`, user).Scan(&n, &until); err != nil {
		t.Fatal(err)
	}
	return n, until
}

const pw = "correct horse battery staple"

func TestLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	kate := e.addUser(t, "Kate", pw, nil)
	inactive := e.addUser(t, "gone", pw, nil)
	if _, err := e.pool.Exec(ctx, `UPDATE users SET active = false WHERE id = $1`, inactive); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE users SET email = 'kate@example.org' WHERE id = $1`, kate); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		username string
		password string
		wantUser uuid.UUID
	}{
		{"exact username", "Kate", pw, kate},
		{"username is case-insensitive and trimmed", "  kATE ", pw, kate},
		{"email is not a login name", "kate@example.org", pw, uuid.Nil},
		{"local identity subject (user ID) is not a login name", kate.String(), pw, uuid.Nil},
		{"wrong password", "kate", pw + "!", uuid.Nil},
		{"unknown account", "nobody", pw, uuid.Nil},
		{"empty username", "", pw, uuid.Nil},
		{"inactive user with right password", "gone", pw, uuid.Nil},
		{"oversized password", "kate", strings.Repeat("x", MaxPasswordLen+1), uuid.Nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := e.svc.Login(ctx, tt.username, tt.password, Meta{UserAgent: "test", IP: "192.0.2.1"})
			if tt.wantUser == uuid.Nil {
				if !errors.Is(err, ErrInvalidCredentials) {
					t.Fatalf("err = %v, want ErrInvalidCredentials", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Session == nil || res.Challenge != nil {
				t.Fatalf("result = %+v, want a session", res)
			}
			s := *res.Session
			if s.UserID != tt.wantUser || s.Token == "" || len(s.CSRFToken) < 32 || s.Username != "Kate" || s.Email != "kate@example.org" {
				t.Errorf("session = %+v", s)
			}
			// The token itself is never stored.
			var n int
			if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(s.Token)).Scan(&n); err != nil || n != 0 {
				t.Errorf("raw token found in sessions table (n=%d, err=%v)", n, err)
			}
		})
	}

	t.Run("success resets the failure counter", func(t *testing.T) {
		if _, err := e.svc.Login(ctx, "kate", "wrong-password!", Meta{}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
		if n, _ := e.failures(t, kate); n == 0 {
			t.Fatal("failure was not counted")
		}
		if _, err := e.svc.Login(ctx, "kate", pw, Meta{}); err != nil {
			t.Fatal(err)
		}
		if n, until := e.failures(t, kate); n != 0 || until != nil {
			t.Errorf("after success: failed=%d locked_until=%v", n, until)
		}
	})
}

func TestLoginLockout(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	user := e.addUser(t, "kate", pw, nil)
	wrong := func() {
		t.Helper()
		if _, err := e.svc.Login(ctx, "kate", "wrong password!!", Meta{}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("err = %v", err)
		}
	}

	for range 4 {
		wrong()
	}
	if n, until := e.failures(t, user); n != 4 || until != nil {
		t.Fatalf("after 4 failures: n=%d until=%v, want 4 and unlocked", n, until)
	}
	wrong() // 5th failure locks for 1 minute
	n, until := e.failures(t, user)
	if n != 5 || until == nil || !until.Equal(e.clock.Now().Add(time.Minute)) {
		t.Fatalf("after 5 failures: n=%d until=%v", n, until)
	}

	if _, err := e.svc.Login(ctx, "kate", pw, Meta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("correct password accepted while locked")
	}
	if n, _ := e.failures(t, user); n != 5 {
		t.Errorf("attempts while locked were counted: n=%d", n)
	}

	e.clock.Add(61 * time.Second)
	wrong() // 6th failure: lock doubles to 2 minutes
	if _, until := e.failures(t, user); until == nil || !until.Equal(e.clock.Now().Add(2*time.Minute)) {
		t.Fatalf("6th failure lock until %v, want +2m", until)
	}

	e.clock.Add(121 * time.Second)
	if _, err := e.svc.Login(ctx, "kate", pw, Meta{}); err != nil {
		t.Fatalf("login after lock expired: %v", err)
	}
}

// Parallel guesses must not slip past the counter.
func TestLoginLockoutUnderConcurrency(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	user := e.addUser(t, "kate", pw, nil)
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for range 12 {
		wg.Go(func() {
			if _, err := e.svc.Login(context.Background(), "kate", "wrong password!!", Meta{}); err == nil {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if n, until := e.failures(t, user); n != 5 || until == nil || accepted.Load() != 0 {
		t.Errorf("failed=%d until=%v accepted=%d, want 5, locked, 0", n, until, accepted.Load())
	}
}

func TestLockFor(t *testing.T) {
	s := &Service{cfg: Config{}}
	s.cfg.defaults()
	tests := []struct {
		failures int
		want     time.Duration
	}{
		{1, 0}, {4, 0}, {5, time.Minute}, {6, 2 * time.Minute}, {7, 4 * time.Minute},
		{8, 8 * time.Minute}, {9, 15 * time.Minute}, {50, 15 * time.Minute},
	}
	for _, tt := range tests {
		if got := s.lockFor(tt.failures); got != tt.want {
			t.Errorf("lockFor(%d) = %v, want %v", tt.failures, got, tt.want)
		}
	}
}

func TestLoginUpgradesWeakHash(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	weak := NewHasher(Argon2Params{MemoryKiB: 32, Time: 1, Threads: 1}, 1)
	user := e.addUser(t, "kate", pw, weak)
	if _, err := e.svc.Login(ctx, "kate", pw, Meta{}); err != nil {
		t.Fatal(err)
	}
	var hash string
	if err := e.pool.QueryRow(ctx, `SELECT password_hash FROM identities WHERE user_id = $1`, user).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hash, "m=64,t=1,p=1") {
		t.Errorf("hash not upgraded: %s", hash)
	}
	if _, err := e.svc.Login(ctx, "kate", pw, Meta{}); err != nil {
		t.Fatalf("login with upgraded hash: %v", err)
	}
}

func TestSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	user := e.addUser(t, "kate", pw, nil)
	login := func() Session {
		t.Helper()
		res, err := e.svc.Login(ctx, "kate", pw, Meta{})
		if err != nil {
			t.Fatal(err)
		}
		return *res.Session
	}
	lastSeen := func(id uuid.UUID) time.Time {
		t.Helper()
		var ts time.Time
		if err := e.pool.QueryRow(ctx, `SELECT last_seen_at FROM sessions WHERE id = $1`, id).Scan(&ts); err != nil {
			t.Fatal(err)
		}
		return ts
	}

	t.Run("valid token", func(t *testing.T) {
		s := login()
		got, err := e.svc.Authenticate(ctx, s.Token)
		if err != nil {
			t.Fatal(err)
		}
		if got.UserID != user || got.CSRFToken != s.CSRFToken || got.Token != "" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("unknown and malformed tokens", func(t *testing.T) {
		for _, tok := range []string{"", "nope", strings.Repeat("a", 500)} {
			if _, err := e.svc.Authenticate(ctx, tok); !errors.Is(err, ErrNoSession) {
				t.Errorf("Authenticate(%.10q) err = %v", tok, err)
			}
		}
	})

	t.Run("last_seen is written at most once a minute", func(t *testing.T) {
		s := login()
		first := lastSeen(s.ID)
		e.clock.Add(30 * time.Second)
		if _, err := e.svc.Authenticate(ctx, s.Token); err != nil {
			t.Fatal(err)
		}
		if !lastSeen(s.ID).Equal(first) {
			t.Error("touched within the interval")
		}
		e.clock.Add(31 * time.Second)
		if _, err := e.svc.Authenticate(ctx, s.Token); err != nil {
			t.Fatal(err)
		}
		if !lastSeen(s.ID).Equal(e.clock.Now()) {
			t.Error("not touched after the interval")
		}
	})

	t.Run("idle timeout ends the session", func(t *testing.T) {
		s := login()
		e.clock.Add(8*time.Hour + time.Second)
		if _, err := e.svc.Authenticate(ctx, s.Token); !errors.Is(err, ErrNoSession) {
			t.Fatalf("err = %v", err)
		}
		var n int
		_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE id = $1`, s.ID).Scan(&n)
		if n != 0 {
			t.Error("dead session row not deleted")
		}
	})

	t.Run("absolute timeout ends an active session", func(t *testing.T) {
		s := login()
		for range 7 * 24 {
			e.clock.Add(time.Hour)
			if _, err := e.svc.Authenticate(ctx, s.Token); err != nil {
				if !e.clock.Now().Before(s.ExpiresAt) {
					return // expired exactly at the absolute limit
				}
				t.Fatalf("session ended early at %v: %v", e.clock.Now(), err)
			}
		}
		t.Fatal("session outlived the absolute timeout")
	})

	t.Run("deactivating the user ends sessions", func(t *testing.T) {
		s := login()
		if _, err := e.pool.Exec(ctx, `UPDATE users SET active = false WHERE id = $1`, user); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `UPDATE users SET active = true WHERE id = $1`, user) })
		if _, err := e.svc.Authenticate(ctx, s.Token); !errors.Is(err, ErrNoSession) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("logout", func(t *testing.T) {
		s := login()
		if err := e.svc.Logout(ctx, s.Token); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, s.Token); !errors.Is(err, ErrNoSession) {
			t.Fatalf("err = %v", err)
		}
		if err := e.svc.Logout(ctx, s.Token); err != nil {
			t.Errorf("second logout: %v", err)
		}
	})

	t.Run("purge removes only dead sessions", func(t *testing.T) {
		if _, err := e.pool.Exec(ctx, `DELETE FROM sessions`); err != nil {
			t.Fatal(err)
		}
		old := login()
		e.clock.Add(9 * time.Hour)
		live := login()
		n, err := e.svc.PurgeSessions(ctx)
		if err != nil || n != 1 {
			t.Fatalf("purged %d (err %v), want 1", n, err)
		}
		if _, err := e.svc.Authenticate(ctx, live.Token); err != nil {
			t.Errorf("live session purged: %v", err)
		}
		_ = old
	})
}

func validSetup(token string) SetupInput {
	return SetupInput{
		SetupToken:  token,
		Username:    "kate",
		Email:       "kate@example.org",
		DisplayName: "Kate",
		Password:    pw,
		Department:  DepartmentInput{Name: "IT", Slug: "it", TicketPrefix: "IT"},
	}
}

func TestSetup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	token := e.svc.SetupToken()

	needed, err := e.svc.SetupNeeded(ctx)
	if err != nil || !needed {
		t.Fatalf("SetupNeeded = %v, %v", needed, err)
	}

	t.Run("wrong token rejected before anything else", func(t *testing.T) {
		in := validSetup("aaaaa-bbbbb-ccccc-ddddd")
		in.Email = "not an email"
		if _, err := e.svc.Setup(ctx, in, Meta{}); !errors.Is(err, ErrBadSetupToken) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("validation lists every bad field", func(t *testing.T) {
		in := SetupInput{SetupToken: token, Username: "kate@example.org", Email: "Kate <kate@example.org>", Password: "short",
			Department: DepartmentInput{Slug: "IT Dept", TicketPrefix: "it"}}
		_, err := e.svc.Setup(ctx, in, Meta{})
		var fe validate.FieldErrors
		if !errors.As(err, &fe) {
			t.Fatalf("err = %v, want FieldErrors", err)
		}
		var fields []string
		for k := range fe {
			fields = append(fields, k)
		}
		slices.Sort(fields)
		want := []string{"department.name", "department.slug", "department.ticket_prefix", "display_name", "email", "password", "username"}
		if !slices.Equal(fields, want) {
			t.Errorf("fields = %v, want %v", fields, want)
		}
	})

	t.Run("token accepted regardless of case, dashes and spaces", func(t *testing.T) {
		if got := normaliseSetupToken(" " + strings.ToUpper(strings.ReplaceAll(token, "-", " ")) + " "); got != normaliseSetupToken(token) {
			t.Errorf("normalised %q", got)
		}
	})

	var admin Session
	t.Run("first setup succeeds", func(t *testing.T) {
		s, err := e.svc.Setup(ctx, validSetup(strings.ToUpper(token)), Meta{})
		if err != nil {
			t.Fatal(err)
		}
		admin = s
		if s.Token == "" || s.Username != "kate" || s.Email != "kate@example.org" {
			t.Errorf("session = %+v", s)
		}
	})

	t.Run("admin holds every permission in the new department", func(t *testing.T) {
		var dept uuid.UUID
		if err := e.pool.QueryRow(ctx, `SELECT id FROM departments WHERE slug = 'it'`).Scan(&dept); err != nil {
			t.Fatal(err)
		}
		perms, err := rbac.NewStore(e.pool).PermissionsFor(ctx, admin.UserID, dept)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(perms.List(), rbac.All()) {
			t.Errorf("perms = %v", perms.List())
		}
	})

	t.Run("setup is audited", func(t *testing.T) {
		var actor string
		if err := e.pool.QueryRow(ctx, `SELECT actor_username FROM audit_log WHERE action = 'system.setup_completed'`).Scan(&actor); err != nil || actor != "kate" {
			t.Errorf("audit actor = %q (%v)", actor, err)
		}
	})

	t.Run("admin can log in", func(t *testing.T) {
		if _, err := e.svc.Login(ctx, "KATE", pw, Meta{}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("second setup refused", func(t *testing.T) {
		in := validSetup(token)
		in.Username, in.Email = "mallory", ""
		if _, err := e.svc.Setup(ctx, in, Meta{}); !errors.Is(err, ErrSetupDone) {
			t.Fatalf("err = %v", err)
		}
		if needed, _ := e.svc.SetupNeeded(ctx); needed {
			t.Error("SetupNeeded still true")
		}
	})
}

func TestSetupConcurrent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var wg sync.WaitGroup
	var ok, done atomic.Int32
	for i := range 6 {
		wg.Go(func() {
			in := validSetup(e.svc.SetupToken())
			in.Username, in.Email = "admin"+string(rune('a'+i)), ""
			in.Department.Slug, in.Department.TicketPrefix = "d"+string(rune('a'+i)), "D"+string(rune('A'+i))
			_, err := e.svc.Setup(context.Background(), in, Meta{})
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrSetupDone):
				done.Add(1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 || done.Load() != 5 {
		t.Errorf("succeeded=%d refused=%d, want 1 and 5", ok.Load(), done.Load())
	}
}

func TestSetupTokenDerivation(t *testing.T) {
	a, b := deriveSetupToken(testSecret), deriveSetupToken(testSecret)
	c := deriveSetupToken([]byte("another secret key of at least 32 bytes"))
	if a != b {
		t.Error("derivation not deterministic: replicas would disagree")
	}
	if a == c {
		t.Error("different keys gave the same token")
	}
	if len(a) != 23 || strings.Count(a, "-") != 3 {
		t.Errorf("format %q, want xxxxx-xxxxx-xxxxx-xxxxx", a)
	}
}

func TestSetupWithoutEmail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := validSetup(e.svc.SetupToken())
	in.Email = ""
	s, err := e.svc.Setup(context.Background(), in, Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Email != "" || s.Username != "kate" {
		t.Errorf("session = %+v", s)
	}
}
