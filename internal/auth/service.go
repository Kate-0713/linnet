// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/auth/authdb"
	"github.com/kate-0713/linnet/internal/secretbox"
)

var (
	// ErrInvalidCredentials covers every failed login: unknown account,
	// wrong password, locked or inactive. Callers must not tell them apart.
	ErrInvalidCredentials = errors.New("auth: invalid username or password")
	// ErrNoSession means the session token is missing, unknown or expired.
	ErrNoSession = errors.New("auth: no valid session")
)

// DB is what the auth service needs: queries plus transactions.
type DB interface {
	authdb.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Config holds session and lockout policy. Zero fields take defaults.
type Config struct {
	// IdleTimeout ends a session after this long without requests.
	IdleTimeout time.Duration
	// AbsoluteTimeout ends a session this long after login, however active.
	AbsoluteTimeout time.Duration
	// MaxFailures consecutive wrong passwords lock the account, first for
	// LockBase, doubling with each further failure up to LockMax.
	MaxFailures int
	LockBase    time.Duration
	LockMax     time.Duration
	// Issuer names this instance in authenticator apps.
	Issuer string
	// Now is the clock; tests replace it.
	Now func() time.Time
}

func (c *Config) defaults() {
	if c.IdleTimeout == 0 {
		c.IdleTimeout = 8 * time.Hour
	}
	if c.AbsoluteTimeout == 0 {
		c.AbsoluteTimeout = 7 * 24 * time.Hour
	}
	if c.MaxFailures == 0 {
		c.MaxFailures = 5
	}
	if c.LockBase == 0 {
		c.LockBase = time.Minute
	}
	if c.LockMax == 0 {
		c.LockMax = 15 * time.Minute
	}
	if c.Issuer == "" {
		c.Issuer = "Linnet"
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// touchInterval bounds how often a session's last_seen_at is written.
const touchInterval = time.Minute

// Service authenticates users and manages their sessions.
type Service struct {
	db         DB
	q          *authdb.Queries
	hasher     *Hasher
	box        *secretbox.Box
	cfg        Config
	setupToken string
	dir        PasswordDirectory // nil: no directory sign-in
}

// NewService returns a Service. secretKey is LINNET_SECRET_KEY.
func NewService(db DB, hasher *Hasher, secretKey []byte, cfg Config) (*Service, error) {
	cfg.defaults()
	box, err := secretbox.New(secretKey)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:         db,
		q:          authdb.New(db),
		hasher:     hasher,
		box:        box,
		cfg:        cfg,
		setupToken: deriveSetupToken(secretKey),
	}, nil
}

// Meta describes the client a session was created from (shown to the user
// in a future "active sessions" list; never used for access decisions).
type Meta struct {
	UserAgent string
	IP        string
}

// Session is an authenticated session.
type Session struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	Username    string
	Email       string
	DisplayName string
	CSRFToken   string
	ExpiresAt   time.Time
	MFAEnabled  bool
	// MFAEnrolmentRequired is set when the user holds a role that requires
	// MFA but has not enrolled. The session then only reaches the auth
	// endpoints, so the user can enrol and nothing else.
	MFAEnrolmentRequired bool
	// Preferences are the user's appearance settings.
	Preferences Preferences
	// Token is the cookie value. Set only when the session is created.
	Token string
}

// Challenge is the second login step for a user with MFA. Its token is
// exchanged, with a TOTP or recovery code, for a session by CompleteMFA.
type Challenge struct {
	Token     string
	ExpiresAt time.Time
}

// LoginResult holds exactly one of Session or Challenge.
type LoginResult struct {
	Session   *Session
	Challenge *Challenge
}

// Challenge limits.
const (
	challengeTTL         = 5 * time.Minute
	challengeMaxAttempts = 5
)

// Login checks a username and password: a local account's, or failing
// that, a directory's (LDAP; see loginDirectory). Usernames are
// case-insensitive. Users without MFA get a session; users with MFA get a
// challenge for CompleteMFA.
//
// For MFA users a correct password does not reset the failure counter:
// only a completed second factor does, so alternating password and code
// guesses can't escape the lockout.
func (s *Service) Login(ctx context.Context, username, password string, meta Meta) (LoginResult, error) {
	username = strings.TrimSpace(username)
	if username == "" || len(username) > 64 || len(password) > MaxPasswordLen {
		s.hasher.VerifyDummy(ctx, password)
		return LoginResult{}, ErrInvalidCredentials
	}
	now := s.cfg.Now()

	var (
		userID    uuid.UUID
		wrongPass bool
		challenge *Challenge
		directory bool
	)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		row, err := q.LockLocalLogin(ctx, username)
		if errors.Is(err, pgx.ErrNoRows) {
			// Not a local account: perhaps a directory one.
			directory = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("load identity: %w", err)
		}
		if row.PasswordHash == nil && row.Active {
			// No local password (moved to a directory, or an invite not
			// yet taken up): the directory decides.
			directory = true
			return nil
		}
		if row.PasswordHash == nil || !row.Active || isLocked(row.LockedUntil, now) {
			// Same work as a real check, and no counting: a locked account
			// is not pushed further into lockout by the attacker.
			s.hasher.VerifyDummy(ctx, password)
			return ErrInvalidCredentials
		}
		ok, rehash, err := s.hasher.Verify(ctx, password, *row.PasswordHash)
		if err != nil {
			return fmt.Errorf("verify password: %w", err)
		}
		if !ok {
			if err := s.recordFailure(ctx, q, row.IdentityID, row.FailedAttempts, now); err != nil {
				return err
			}
			// Return nil so the counter commits; report the failure after.
			wrongPass = true
			userID = row.UserID
			return nil
		}
		var newHash *string
		if rehash {
			h, err := s.hasher.Hash(ctx, password)
			if err != nil {
				return err
			}
			newHash = &h
		}
		if row.MfaEnabled {
			if newHash != nil {
				if err := q.SetPasswordHash(ctx, authdb.SetPasswordHashParams{ID: row.IdentityID, PasswordHash: newHash}); err != nil {
					return fmt.Errorf("upgrade hash: %w", err)
				}
			}
			c := Challenge{Token: randomToken(), ExpiresAt: now.Add(challengeTTL)}
			if err := q.CreateMFAChallenge(ctx, authdb.CreateMFAChallengeParams{
				ID: uuid.Must(uuid.NewV7()), TokenHash: hashToken(c.Token), UserID: row.UserID,
				IdentityID: row.IdentityID, ExpiresAt: c.ExpiresAt,
			}); err != nil {
				return fmt.Errorf("create MFA challenge: %w", err)
			}
			challenge = &c
			return nil
		}
		if err := q.RecordLoginSuccess(ctx, authdb.RecordLoginSuccessParams{ID: row.IdentityID, Now: now, NewHash: newHash}); err != nil {
			return fmt.Errorf("record success: %w", err)
		}
		userID = row.UserID
		return nil
	})
	switch {
	case err != nil:
		return LoginResult{}, err
	case directory:
		return s.loginDirectory(ctx, username, password, meta)
	case wrongPass:
		return s.linkFallback(ctx, userID, username, password, meta)
	case challenge != nil:
		return LoginResult{Challenge: challenge}, nil
	}
	sess, err := s.createSession(ctx, s.q, userID, meta, false)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Session: &sess}, nil
}

func isLocked(until *time.Time, now time.Time) bool {
	return until != nil && now.Before(*until)
}

// recordFailure counts a failed password or second-factor attempt and locks
// the identity once the policy says so.
func (s *Service) recordFailure(ctx context.Context, q *authdb.Queries, identityID uuid.UUID, previous int32, now time.Time) error {
	failed := previous + 1
	var until *time.Time
	if lock := s.lockFor(int(failed)); lock > 0 {
		t := now.Add(lock)
		until = &t
	}
	if err := q.RecordLoginFailure(ctx, authdb.RecordLoginFailureParams{ID: identityID, FailedAttempts: failed, LockedUntil: until}); err != nil {
		return fmt.Errorf("record failure: %w", err)
	}
	return nil
}

// lockFor returns how long to lock after the given number of consecutive
// failures: nothing below MaxFailures, then LockBase doubling to LockMax.
func (s *Service) lockFor(failures int) time.Duration {
	if failures < s.cfg.MaxFailures {
		return 0
	}
	d := s.cfg.LockBase
	for i := s.cfg.MaxFailures; i < failures && d < s.cfg.LockMax; i++ {
		d *= 2
	}
	return min(d, s.cfg.LockMax)
}

// createSession starts a session. mfaViaIdP records that an identity
// provider did MFA, which satisfies roles that require it.
func (s *Service) createSession(ctx context.Context, q *authdb.Queries, userID uuid.UUID, meta Meta, mfaViaIdP bool) (Session, error) {
	now := s.cfg.Now()
	token, csrf := randomToken(), randomToken()
	sess := Session{
		ID:        uuid.Must(uuid.NewV7()),
		UserID:    userID,
		CSRFToken: csrf,
		ExpiresAt: now.Add(s.cfg.AbsoluteTimeout),
		Token:     token,
	}
	err := q.CreateSession(ctx, authdb.CreateSessionParams{
		ID:        sess.ID,
		TokenHash: hashToken(token),
		UserID:    userID,
		CsrfToken: csrf,
		Now:       now,
		ExpiresAt: sess.ExpiresAt,
		UserAgent: truncate(meta.UserAgent, 512),
		Ip:        truncate(meta.IP, 64),
		MfaViaIdp: mfaViaIdP,
	})
	if err != nil {
		return Session{}, fmt.Errorf("create session: %w", err)
	}
	row, err := q.GetSession(ctx, hashToken(token))
	if err != nil {
		return Session{}, fmt.Errorf("load new session: %w", err)
	}
	sess.Username, sess.Email, sess.DisplayName = row.Username, deref(row.Email), row.DisplayName
	sess.MFAEnabled, sess.MFAEnrolmentRequired = row.MfaEnabled, row.MfaEnrolmentRequired
	sess.Preferences = prefsFrom(row.UiTheme, row.UiMode)
	return sess, nil
}

// Authenticate resolves a session cookie value to a live session.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	if token == "" || len(token) > 128 {
		return Session{}, ErrNoSession
	}
	row, err := s.q.GetSession(ctx, hashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, fmt.Errorf("load session: %w", err)
	}
	now := s.cfg.Now()
	if !row.Active || !now.Before(row.ExpiresAt) || !now.Before(row.LastSeenAt.Add(s.cfg.IdleTimeout)) {
		if err := s.q.DeleteSession(ctx, row.ID); err != nil {
			return Session{}, fmt.Errorf("delete dead session: %w", err)
		}
		return Session{}, ErrNoSession
	}
	if err := s.q.TouchSession(ctx, authdb.TouchSessionParams{ID: row.ID, Now: now, StaleBefore: now.Add(-touchInterval)}); err != nil {
		return Session{}, fmt.Errorf("touch session: %w", err)
	}
	return Session{
		ID:          row.ID,
		UserID:      row.UserID,
		Username:    row.Username,
		Email:       deref(row.Email),
		DisplayName: row.DisplayName,
		CSRFToken:   row.CsrfToken,
		ExpiresAt:   row.ExpiresAt,

		MFAEnabled:           row.MfaEnabled,
		MFAEnrolmentRequired: row.MfaEnrolmentRequired,
		Preferences:          prefsFrom(row.UiTheme, row.UiMode),
	}, nil
}

// Logout ends the session with this token. Unknown tokens are not an error.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.q.DeleteSessionByToken(ctx, hashToken(token))
}

// PurgeSessions deletes expired and idle sessions and expired MFA
// challenges. Safe on every replica.
func (s *Service) PurgeSessions(ctx context.Context) (int64, error) {
	now := s.cfg.Now()
	n, err := s.q.DeleteExpiredSessions(ctx, authdb.DeleteExpiredSessionsParams{Now: now, IdleCutoff: now.Add(-s.cfg.IdleTimeout)})
	if err != nil {
		return n, err
	}
	if _, err := s.q.DeleteExpiredChallenges(ctx, now); err != nil {
		return n, err
	}
	return n, nil
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
