// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
)

// code returns the TOTP code for secret at the env clock's current time.
func (e env) code(t *testing.T, secret string) string {
	t.Helper()
	c, err := totp.GenerateCodeCustom(secret, e.clock.Now(), totpOpts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// enrol sets up TOTP for user and returns the secret and recovery codes.
// It leaves the clock on a fresh step so the next code isn't a replay.
func (e env) enrol(t *testing.T, user uuid.UUID) (string, []string) {
	t.Helper()
	ctx := context.Background()
	en, err := e.svc.BeginTOTP(ctx, user, pw)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := e.svc.ConfirmTOTP(ctx, user, e.code(t, en.Secret))
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Add(totpPeriod * time.Second)
	return en.Secret, codes
}

func (e env) challenge(t *testing.T, username string) string {
	t.Helper()
	res, err := e.svc.Login(context.Background(), username, pw, Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Challenge == nil || res.Session != nil {
		t.Fatalf("login result %+v, want a challenge", res)
	}
	return res.Challenge.Token
}

func TestTOTPEnrolment(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	kate := e.addUser(t, "kate", pw, nil)

	t.Run("wrong password is refused and counted", func(t *testing.T) {
		if _, err := e.svc.BeginTOTP(ctx, kate, "not my password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("err = %v", err)
		}
		if n, _ := e.failures(t, kate); n != 1 {
			t.Errorf("failed_attempts = %d, want 1", n)
		}
		if _, err := e.pool.ExecContext(ctx, `UPDATE identities SET failed_attempts = 0 WHERE user_id = ?1`, kate); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("confirm before begin", func(t *testing.T) {
		if _, err := e.svc.ConfirmTOTP(ctx, kate, "123456"); !errors.Is(err, ErrNoPendingEnrolment) {
			t.Fatalf("err = %v", err)
		}
	})

	en, err := e.svc.BeginTOTP(ctx, kate, pw)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("enrolment details", func(t *testing.T) {
		if !strings.HasPrefix(en.URL, "otpauth://totp/") || !strings.Contains(en.URL, "issuer=Linnet") || !strings.Contains(en.URL, "kate") {
			t.Errorf("URL = %s", en.URL)
		}
		var stored []byte
		var enabled *time.Time
		if err := e.pool.QueryRowContext(ctx, `SELECT mfa_secret, mfa_enabled_at FROM users WHERE id = ?1`, kate).Scan(&stored, &enabled); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(stored, []byte(en.Secret)) {
			t.Error("TOTP secret stored in plaintext")
		}
		if enabled != nil {
			t.Error("MFA enabled before confirmation")
		}
	})

	t.Run("pending enrolment does not affect login", func(t *testing.T) {
		res, err := e.svc.Login(ctx, "kate", pw, Meta{})
		if err != nil || res.Session == nil {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("wrong code does not enable", func(t *testing.T) {
		if _, err := e.svc.ConfirmTOTP(ctx, kate, "000000"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("err = %v", err)
		}
	})

	var codes []string
	t.Run("confirm enables and issues recovery codes", func(t *testing.T) {
		codes, err = e.svc.ConfirmTOTP(ctx, kate, e.code(t, en.Secret))
		if err != nil {
			t.Fatal(err)
		}
		if len(codes) != recoveryCodeCount {
			t.Fatalf("%d codes", len(codes))
		}
		var n int
		if err := e.pool.QueryRowContext(ctx, `SELECT count(*) FROM recovery_codes WHERE user_id = ?1 AND used_at IS NULL`, kate).Scan(&n); err != nil || n != recoveryCodeCount {
			t.Errorf("stored codes = %d (%v)", n, err)
		}
	})

	t.Run("enabling is audited", func(t *testing.T) {
		var n int
		_ = e.pool.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.mfa_enabled' AND target_id = ?1 AND actor_id = ?1`, kate).Scan(&n)
		if n != 1 {
			t.Errorf("%d user.mfa_enabled entries", n)
		}
	})

	t.Run("cannot begin again while enabled", func(t *testing.T) {
		if _, err := e.svc.BeginTOTP(ctx, kate, pw); !errors.Is(err, ErrMFAAlreadyEnabled) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("non-local accounts are refused", func(t *testing.T) {
		sso := uuid.Must(uuid.NewV7())
		if _, err := e.pool.ExecContext(ctx, `INSERT INTO users (id, username, display_name) VALUES (?1, 'sso', 'SSO')`, sso); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.BeginTOTP(ctx, sso, pw); !errors.Is(err, ErrLocalAccountsOnly) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMFALogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	kate := e.addUser(t, "kate", pw, nil)
	secret, recovery := e.enrol(t, kate)

	t.Run("correct password alone does not reset the counter", func(t *testing.T) {
		if _, err := e.svc.Login(ctx, "kate", "wrong password!!", Meta{}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
		e.challenge(t, "kate")
		if n, _ := e.failures(t, kate); n != 1 {
			t.Errorf("failed_attempts = %d, want 1", n)
		}
	})

	t.Run("wrong code is counted", func(t *testing.T) {
		tok := e.challenge(t, "kate")
		if _, err := e.svc.CompleteMFA(ctx, tok, "000000", Meta{}); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("err = %v", err)
		}
		if n, _ := e.failures(t, kate); n != 2 {
			t.Errorf("failed_attempts = %d, want 2", n)
		}
	})

	var used string
	t.Run("correct code gives a session and resets the counter", func(t *testing.T) {
		tok := e.challenge(t, "kate")
		used = e.code(t, secret)
		s, err := e.svc.CompleteMFA(ctx, tok, used, Meta{})
		if err != nil {
			t.Fatal(err)
		}
		if s.UserID != kate || !s.MFAEnabled || s.Token == "" {
			t.Errorf("session = %+v", s)
		}
		if n, _ := e.failures(t, kate); n != 0 {
			t.Errorf("failed_attempts = %d, want 0", n)
		}
		if _, err := e.svc.CompleteMFA(ctx, tok, used, Meta{}); !errors.Is(err, ErrChallengeInvalid) {
			t.Errorf("challenge reusable: %v", err)
		}
	})

	t.Run("a code works only once", func(t *testing.T) {
		tok := e.challenge(t, "kate")
		if _, err := e.svc.CompleteMFA(ctx, tok, used, Meta{}); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("replayed code accepted: %v", err)
		}
		e.clock.Add(totpPeriod * time.Second)
		if _, err := e.svc.CompleteMFA(ctx, tok, e.code(t, secret), Meta{}); err != nil {
			t.Fatalf("next step's code: %v", err)
		}
	})

	t.Run("recovery code works once", func(t *testing.T) {
		code := strings.ToUpper(recovery[0])
		if _, err := e.svc.CompleteMFA(ctx, e.challenge(t, "kate"), code, Meta{}); err != nil {
			t.Fatalf("recovery code: %v", err)
		}
		if _, err := e.svc.CompleteMFA(ctx, e.challenge(t, "kate"), code, Meta{}); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("recovery code reused: %v", err)
		}
		_, _ = e.pool.ExecContext(ctx, `UPDATE identities SET failed_attempts = 0 WHERE user_id = ?1`, kate)
	})

	t.Run("expired challenge", func(t *testing.T) {
		tok := e.challenge(t, "kate")
		e.clock.Add(challengeTTL)
		if _, err := e.svc.CompleteMFA(ctx, tok, e.code(t, secret), Meta{}); !errors.Is(err, ErrChallengeInvalid) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("unknown challenge", func(t *testing.T) {
		for _, tok := range []string{"", "forged", strings.Repeat("x", 300)} {
			if _, err := e.svc.CompleteMFA(ctx, tok, "123456", Meta{}); !errors.Is(err, ErrChallengeInvalid) {
				t.Errorf("token %.8q: err = %v", tok, err)
			}
		}
	})

	t.Run("code guessing locks the account and burns the challenge", func(t *testing.T) {
		e.clock.Add(totpPeriod * time.Second)
		tok := e.challenge(t, "kate")
		for range challengeMaxAttempts {
			if _, err := e.svc.CompleteMFA(ctx, tok, "000000", Meta{}); !errors.Is(err, ErrInvalidCode) {
				t.Fatalf("err = %v", err)
			}
		}
		if _, err := e.svc.CompleteMFA(ctx, tok, e.code(t, secret), Meta{}); !errors.Is(err, ErrChallengeInvalid) {
			t.Errorf("challenge survived %d wrong codes: %v", challengeMaxAttempts, err)
		}
		if _, err := e.svc.Login(ctx, "kate", pw, Meta{}); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("password step still open after %d wrong codes: %v", challengeMaxAttempts, err)
		}
	})
}

func TestDisableAndRegenerate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	kate := e.addUser(t, "kate", pw, nil)
	secret, oldCodes := e.enrol(t, kate)

	t.Run("regenerate replaces recovery codes", func(t *testing.T) {
		newCodes, err := e.svc.RegenerateRecoveryCodes(ctx, kate, e.code(t, secret))
		if err != nil {
			t.Fatal(err)
		}
		e.clock.Add(totpPeriod * time.Second)
		if _, err := e.svc.CompleteMFA(ctx, e.challenge(t, "kate"), oldCodes[0], Meta{}); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("old recovery code still works: %v", err)
		}
		if _, err := e.svc.CompleteMFA(ctx, e.challenge(t, "kate"), newCodes[0], Meta{}); err != nil {
			t.Errorf("new recovery code: %v", err)
		}
	})

	t.Run("a role requiring MFA blocks disabling", func(t *testing.T) {
		if _, err := e.pool.ExecContext(ctx, `INSERT INTO user_global_roles (user_id, role_id) SELECT ?1, id FROM roles WHERE key = 'system.admin'`, kate); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.DisableTOTP(ctx, kate, e.code(t, secret)); !errors.Is(err, ErrMFARequired) {
			t.Fatalf("err = %v", err)
		}
		e.clock.Add(totpPeriod * time.Second)
		if _, err := e.pool.ExecContext(ctx, `DELETE FROM user_global_roles WHERE user_id = ?1`, kate); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("wrong code refused", func(t *testing.T) {
		if err := e.svc.DisableTOTP(ctx, kate, "000000"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("disable with a valid code", func(t *testing.T) {
		if err := e.svc.DisableTOTP(ctx, kate, e.code(t, secret)); err != nil {
			t.Fatal(err)
		}
		var n int
		_ = e.pool.QueryRowContext(ctx, `SELECT count(*) FROM recovery_codes WHERE user_id = ?1`, kate).Scan(&n)
		if n != 0 {
			t.Errorf("%d recovery codes left", n)
		}
		res, err := e.svc.Login(ctx, "kate", pw, Meta{})
		if err != nil || res.Session == nil {
			t.Errorf("login after disable: %+v %v", res, err)
		}
		if err := e.svc.DisableTOTP(ctx, kate, "123456"); !errors.Is(err, ErrMFANotEnabled) {
			t.Errorf("second disable: %v", err)
		}
	})
}

func TestMFAEnrolmentRequired(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	store := rbac.NewStore(e.pool)
	kate := e.addUser(t, "kate", pw, nil)
	required := func() bool {
		t.Helper()
		res, err := e.svc.Login(ctx, "kate", pw, Meta{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Session == nil {
			return false
		}
		s, err := e.svc.Authenticate(ctx, res.Session.Token)
		if err != nil {
			t.Fatal(err)
		}
		return s.MFAEnrolmentRequired
	}

	if required() {
		t.Fatal("required with no roles")
	}
	var adminRole uuid.UUID
	if err := e.pool.QueryRowContext(ctx, `SELECT id FROM roles WHERE key = 'system.admin'`).Scan(&adminRole); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.ExecContext(ctx, `INSERT INTO user_global_roles (user_id, role_id) VALUES (?1, ?2)`, kate, adminRole); err != nil {
		t.Fatal(err)
	}
	if !required() {
		t.Error("system admin without MFA is not restricted")
	}
	if err := store.SetRequireMFA(ctx, audit.Actor{}, adminRole, false); err != nil {
		t.Fatal(err)
	}
	if required() {
		t.Error("still restricted after the role stopped requiring MFA")
	}
	if err := store.SetRequireMFA(ctx, audit.Actor{}, adminRole, true); err != nil {
		t.Fatal(err)
	}
	// Department roles count too.
	if _, err := e.pool.ExecContext(ctx, `DELETE FROM user_global_roles WHERE user_id = ?1`, kate); err != nil {
		t.Fatal(err)
	}
	dept := uuid.Must(uuid.NewV7())
	if _, err := e.pool.ExecContext(ctx, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?1, 'IT', 'it', 'IT')`, dept); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.ExecContext(ctx, `UPDATE roles SET require_mfa = true WHERE key = 'technician'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.ExecContext(ctx, `INSERT INTO memberships (user_id, department_id, role_id) SELECT ?1, ?2, id FROM roles WHERE key = 'technician'`, kate, dept); err != nil {
		t.Fatal(err)
	}
	if !required() {
		t.Error("department role requiring MFA is ignored")
	}
	e.enrol(t, kate)
	tok := e.challenge(t, "kate")
	s, err := e.svc.CompleteMFA(ctx, tok, recoveryFor(t, e, kate), Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if s.MFAEnrolmentRequired {
		t.Error("still restricted after enrolling")
	}
}

// recoveryFor issues fresh recovery codes for an enrolled user and returns one.
func recoveryFor(t *testing.T, e env, user uuid.UUID) string {
	t.Helper()
	codes, err := e.svc.replaceRecoveryCodes(context.Background(), e.svc.q, user)
	if err != nil {
		t.Fatal(err)
	}
	return codes[0]
}
