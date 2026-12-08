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
)

var (
	// ErrInvalidCredentials covers every failed login: unknown account,
	// wrong password, locked or inactive. Callers must not tell them apart.
	ErrInvalidCredentials = errors.New("auth: invalid email or password")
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
	cfg        Config
	setupToken string
}

// NewService returns a Service. secretKey is LINNET_SECRET_KEY.
func NewService(db DB, hasher *Hasher, secretKey []byte, cfg Config) *Service {
	cfg.defaults()
	return &Service{
		db:         db,
		q:          authdb.New(db),
		hasher:     hasher,
		cfg:        cfg,
		setupToken: deriveSetupToken(secretKey),
	}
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
	Email       string
	DisplayName string
	CSRFToken   string
	ExpiresAt   time.Time
	// Token is the cookie value. Set only when the session is created.
	Token string
}

// Login checks a local email and password and starts a session.
func (s *Service) Login(ctx context.Context, email, password string, meta Meta) (Session, error) {
	email = strings.TrimSpace(email)
	if email == "" || len(password) > MaxPasswordLen {
		s.hasher.VerifyDummy(ctx, password)
		return Session{}, ErrInvalidCredentials
	}
	now := s.cfg.Now()

	var (
		userID    uuid.UUID
		wrongPass bool
	)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		row, err := q.LockLocalLogin(ctx, email)
		if errors.Is(err, pgx.ErrNoRows) {
			s.hasher.VerifyDummy(ctx, password)
			return ErrInvalidCredentials
		}
		if err != nil {
			return fmt.Errorf("load identity: %w", err)
		}
		if row.PasswordHash == nil || !row.Active || (row.LockedUntil != nil && now.Before(*row.LockedUntil)) {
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
			failed := row.FailedAttempts + 1
			var until *time.Time
			if lock := s.lockFor(int(failed)); lock > 0 {
				t := now.Add(lock)
				until = &t
			}
			if err := q.RecordLoginFailure(ctx, authdb.RecordLoginFailureParams{ID: row.IdentityID, FailedAttempts: failed, LockedUntil: until}); err != nil {
				return fmt.Errorf("record failure: %w", err)
			}
			// Return nil so the counter commits; report the failure after.
			wrongPass = true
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
		if err := q.RecordLoginSuccess(ctx, authdb.RecordLoginSuccessParams{ID: row.IdentityID, Now: now, NewHash: newHash}); err != nil {
			return fmt.Errorf("record success: %w", err)
		}
		userID = row.UserID
		return nil
	})
	if err != nil {
		return Session{}, err
	}
	if wrongPass {
		return Session{}, ErrInvalidCredentials
	}
	return s.createSession(ctx, s.q, userID, meta)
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

func (s *Service) createSession(ctx context.Context, q *authdb.Queries, userID uuid.UUID, meta Meta) (Session, error) {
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
	})
	if err != nil {
		return Session{}, fmt.Errorf("create session: %w", err)
	}
	row, err := q.GetSession(ctx, hashToken(token))
	if err != nil {
		return Session{}, fmt.Errorf("load new session: %w", err)
	}
	sess.Email, sess.DisplayName = deref(row.Email), row.DisplayName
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
		Email:       deref(row.Email),
		DisplayName: row.DisplayName,
		CSRFToken:   row.CsrfToken,
		ExpiresAt:   row.ExpiresAt,
	}, nil
}

// Logout ends the session with this token. Unknown tokens are not an error.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.q.DeleteSessionByToken(ctx, hashToken(token))
}

// PurgeSessions deletes expired and idle sessions. Safe on every replica.
func (s *Service) PurgeSessions(ctx context.Context) (int64, error) {
	now := s.cfg.Now()
	return s.q.DeleteExpiredSessions(ctx, authdb.DeleteExpiredSessionsParams{Now: now, IdleCutoff: now.Add(-s.cfg.IdleTimeout)})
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
