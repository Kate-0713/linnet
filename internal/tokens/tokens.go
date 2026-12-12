// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tokens manages personal API tokens (ADR 20): bearer tokens a
// user makes for scripts, limited by scopes and never exceeding the
// owner's live permissions.
package tokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/tokens/tokensdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Prefix starts every token, so leaked tokens are easy to spot (and to
// add to secret scanners).
const Prefix = "lnt_"

// Limits.
const (
	MaxPerUser    = 20
	MaxExpiryDays = 365
	touchInterval = time.Minute
	displayPrefix = 12 // characters of the token kept for lists: "lnt_" + 8
)

var (
	// ErrNotFound means no such token for that user.
	ErrNotFound = errors.New("tokens: not found")
	// ErrInvalid means a presented token is unknown, expired or its owner
	// is deactivated. Callers answer 401 without saying which.
	ErrInvalid = errors.New("tokens: invalid token")
)

// DB is what the service needs.
type DB interface {
	tokensdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service manages tokens.
type Service struct {
	db  DB
	q   *tokensdb.Queries
	now func() time.Time
}

// NewService returns a Service; now may be nil for the real clock.
func NewService(db DB, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: tokensdb.New(db), now: now}
}

// Token describes a token; the secret itself is never stored.
type Token struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Name       string
	Prefix     string // the token's first characters
	Scopes     []rbac.TokenScope
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	LastUsedIP string
	CreatedAt  time.Time
}

func scopesOf(l store.StringList) []rbac.TokenScope {
	out := make([]rbac.TokenScope, 0, len(l))
	for _, s := range l {
		if sc := rbac.TokenScope(s); sc.Known() {
			out = append(out, sc) // an unknown scope (after a rollback) grants nothing
		}
	}
	return out
}

// List returns a user's tokens, newest first.
func (s *Service) List(ctx context.Context, user uuid.UUID) ([]Token, error) {
	rows, err := s.q.ListTokens(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	out := make([]Token, len(rows))
	for i, r := range rows {
		out[i] = Token{
			ID: r.ID, UserID: r.UserID, Name: r.Name, Prefix: r.Prefix, Scopes: scopesOf(r.Scopes),
			ExpiresAt: r.ExpiresAt, LastUsedAt: r.LastUsedAt, LastUsedIP: r.LastUsedIp, CreatedAt: r.CreatedAt,
		}
	}
	return out, nil
}

// CreateInput is a new token. ExpiresInDays 0 means it never expires.
type CreateInput struct {
	Name          string
	Scopes        []string
	ExpiresInDays int
}

func hash(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func newSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b)
}

// Create makes a token for user and returns it with its secret, which is
// shown once.
func (s *Service) Create(ctx context.Context, actor audit.Actor, user uuid.UUID, in CreateInput) (Token, string, error) {
	f := validate.FieldErrors{}
	name := strings.TrimSpace(in.Name)
	if !validate.NonBlank(name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	var scopes []rbac.TokenScope
	for _, raw := range in.Scopes {
		sc := rbac.TokenScope(raw)
		if !sc.Known() {
			f.Add("scopes", "unknown scope "+raw)
			break
		}
		scopes = append(scopes, sc)
	}
	scopes = rbac.SortScopes(scopes)
	if len(scopes) == 0 && f["scopes"] == "" {
		f.Add("scopes", "choose at least one scope")
	}
	if in.ExpiresInDays < 0 || in.ExpiresInDays > MaxExpiryDays {
		f.Add("expires_in_days", fmt.Sprintf("must be between 1 and %d, or 0 for never", MaxExpiryDays))
	}
	if err := f.Err(); err != nil {
		return Token{}, "", err
	}
	now := s.now().UTC()
	t := Token{ID: uuid.Must(uuid.NewV7()), UserID: user, Name: name, Scopes: scopes, CreatedAt: now}
	if in.ExpiresInDays > 0 {
		exp := now.AddDate(0, 0, in.ExpiresInDays)
		t.ExpiresAt = &exp
	}
	secret := newSecret()
	t.Prefix = secret[:displayPrefix]
	raw := make(store.StringList, len(scopes))
	for i, sc := range scopes {
		raw[i] = string(sc)
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.CountTokens(ctx, user)
		if err != nil {
			return err
		}
		if n >= MaxPerUser {
			return validate.FieldErrors{"name": fmt.Sprintf("you can have at most %d tokens; revoke one first", MaxPerUser)}
		}
		if err := q.InsertToken(ctx, tokensdb.InsertTokenParams{
			ID: t.ID, UserID: user, Name: name, Prefix: t.Prefix, Hash: hash(secret), Scopes: raw, ExpiresAt: t.ExpiresAt,
		}); err != nil {
			if store.UniqueTarget(err) == "api_tokens_user_name_key" {
				return validate.FieldErrors{"name": "you already have a token with this name"}
			}
			return fmt.Errorf("save token: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "token.created", TargetType: "user", TargetID: user,
			Details: map[string]any{"token_id": t.ID, "name": name, "scopes": raw, "expires_at": t.ExpiresAt},
		})
	})
	if err != nil {
		return Token{}, "", err
	}
	return t, secret, nil
}

// Revoke deletes one of user's tokens.
func (s *Service) Revoke(ctx context.Context, actor audit.Actor, user, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).DeleteToken(ctx, tokensdb.DeleteTokenParams{ID: id, UserID: user})
		if err != nil {
			return fmt.Errorf("revoke token: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "token.revoked", TargetType: "user", TargetID: user,
			Details: map[string]any{"token_id": id},
		})
	})
}

// Principal is who a valid token acts for, and how far.
type Principal struct {
	TokenID  uuid.UUID
	Name     string
	UserID   uuid.UUID
	Username string
	Scopes   []rbac.TokenScope
	Allowed  rbac.Set // the most the token may do; intersect with the owner's permissions
}

// Authenticate checks a presented token. Unknown, expired and
// deactivated-owner tokens are all ErrInvalid.
func (s *Service) Authenticate(ctx context.Context, secret, ip string) (Principal, error) {
	if !strings.HasPrefix(secret, Prefix) || len(secret) > 100 {
		return Principal{}, ErrInvalid
	}
	r, err := s.q.TokenByHash(ctx, hash(secret))
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, ErrInvalid
	}
	if err != nil {
		return Principal{}, fmt.Errorf("look up token: %w", err)
	}
	now := s.now().UTC()
	if !r.Active || (r.ExpiresAt != nil && !now.Before(*r.ExpiresAt)) {
		return Principal{}, ErrInvalid
	}
	if r.LastUsedAt == nil || r.LastUsedAt.Before(now.Add(-touchInterval)) {
		if len(ip) > 64 {
			ip = ip[:64]
		}
		if err := s.q.TouchToken(ctx, tokensdb.TouchTokenParams{ID: r.ID, Now: &now, Ip: ip, StaleBefore: ptr(now.Add(-touchInterval))}); err != nil {
			return Principal{}, fmt.Errorf("touch token: %w", err)
		}
	}
	sc := scopesOf(r.Scopes)
	return Principal{
		TokenID: r.ID, Name: r.Name, UserID: r.UserID, Username: r.Username,
		Scopes: sc, Allowed: rbac.AllowedBy(sc),
	}, nil
}

func ptr[T any](v T) *T { return &v }

// PruneExpired deletes tokens that expired more than a week ago (kept a
// while so their owners can see why a script stopped).
func (s *Service) PruneExpired(ctx context.Context) (int64, error) {
	return s.q.DeleteExpiredTokens(ctx, ptr(s.now().UTC().AddDate(0, 0, -7)))
}
