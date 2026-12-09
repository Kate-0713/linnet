// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package accounts is the admin-managed account lifecycle: invites,
// password and MFA resets, deactivation, and the one-time links users
// redeem to set a password.
//
// There is no email yet (that's v2), so an admin hands each link over
// themselves. Every admin action is written to the audit log in the same
// transaction.
package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kate-0713/linnet/internal/accounts/accountsdb"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrUserNotFound means no user has the ID.
	ErrUserNotFound = errors.New("accounts: user not found")
	// ErrSelf means an admin tried a lifecycle action on their own account;
	// they use their own settings instead.
	ErrSelf = errors.New("accounts: use your own account settings for this")
	// ErrLastAdmin means the action would leave no active system admin.
	ErrLastAdmin = errors.New("accounts: this is the last active system admin")
	// ErrNotLocal means the user signs in through a directory or SSO.
	ErrNotLocal = errors.New("accounts: user has no local account")
	// ErrInvitePending means the user hasn't set a password yet; reissue
	// the invite instead of a reset.
	ErrInvitePending = errors.New("accounts: invite not yet accepted")
	// ErrAlreadyAccepted means the invite was used; issue a reset instead.
	ErrAlreadyAccepted = errors.New("accounts: invite already accepted")
	// ErrInactive means the account is deactivated.
	ErrInactive = errors.New("accounts: account is deactivated")
	// ErrTokenInvalid means a link is unknown, used, expired or for a
	// deactivated account. Callers must not say which.
	ErrTokenInvalid = errors.New("accounts: link is invalid or has expired")
)

// Token kinds.
const (
	KindInvite        = "invite"
	KindPasswordReset = "password_reset"
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	accountsdb.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Config holds link lifetimes. Zero fields take defaults.
type Config struct {
	InviteTTL time.Duration // default 7 days
	ResetTTL  time.Duration // default 24 hours
	Now       func() time.Time
}

// Service manages accounts.
type Service struct {
	db      DB
	q       *accountsdb.Queries
	hasher  *auth.Hasher
	baseURL *url.URL
	cfg     Config
}

// NewService returns a Service. baseURL is LINNET_BASE_URL, used to build
// the links handed to users.
func NewService(db DB, hasher *auth.Hasher, baseURL *url.URL, cfg Config) *Service {
	if cfg.InviteTTL == 0 {
		cfg.InviteTTL = 7 * 24 * time.Hour
	}
	if cfg.ResetTTL == 0 {
		cfg.ResetTTL = 24 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{db: db, q: accountsdb.New(db), hasher: hasher, baseURL: baseURL, cfg: cfg}
}

// Status is a user's lifecycle state.
type Status string

const (
	StatusInvited     Status = "invited" // local account with no password yet
	StatusActive      Status = "active"
	StatusDeactivated Status = "deactivated"
)

// User is an account as an admin sees it.
type User struct {
	ID          uuid.UUID
	Username    string
	DisplayName string
	Email       string
	Status      Status
	Local       bool // signs in with a Linnet password (vs directory/SSO)
	// Providers names the directories and identity providers the user is
	// linked to, in sign-in page order.
	Providers  []string
	MFAEnabled bool
	CreatedAt  time.Time
}

func status(active, local, hasPassword bool) Status {
	switch {
	case !active:
		return StatusDeactivated
	case local && !hasPassword:
		return StatusInvited
	default:
		return StatusActive
	}
}

// Link is a one-time link for a user. Value is shown once and never stored.
type Link struct {
	Kind      string
	Value     string
	URL       string
	ExpiresAt time.Time
}

func (s *Service) newLink(kind string, ttl time.Duration) Link {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	v := base64.RawURLEncoding.EncodeToString(b)
	u := *s.baseURL
	u.Path = strings.TrimRight(u.Path, "/") + "/set-password"
	// The token travels in the fragment, which browsers never send to the
	// server or in Referer headers, so it stays out of proxy and access logs.
	u.Fragment = "token=" + v
	return Link{Kind: kind, Value: v, URL: u.String(), ExpiresAt: s.cfg.Now().Add(ttl)}
}

func hashToken(v string) []byte {
	h := sha256.Sum256([]byte(v))
	return h[:]
}

func (s *Service) storeLink(ctx context.Context, q *accountsdb.Queries, actor audit.Actor, userID uuid.UUID, l Link) error {
	// A new link replaces any unused one, so only the latest handed-over
	// link works.
	if err := q.DeleteUnusedTokens(ctx, userID); err != nil {
		return fmt.Errorf("revoke old links: %w", err)
	}
	return q.InsertToken(ctx, accountsdb.InsertTokenParams{
		ID:        uuid.Must(uuid.NewV7()),
		TokenHash: hashToken(l.Value),
		UserID:    userID,
		Kind:      l.Kind,
		CreatedBy: uuid.NullUUID{UUID: actor.UserID, Valid: actor.UserID != uuid.Nil},
		ExpiresAt: l.ExpiresAt,
	})
}

// InviteInput describes a new local user.
type InviteInput struct {
	Username    string
	DisplayName string
	Email       string // optional
}

// Invite creates a local account with no password and returns the invite
// link for the admin to hand over.
func (s *Service) Invite(ctx context.Context, actor audit.Actor, in InviteInput) (User, Link, error) {
	in.Username = strings.TrimSpace(in.Username)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Email = strings.TrimSpace(in.Email)
	f := validate.FieldErrors{}
	if !validate.Username(in.Username) {
		f.Add("username", "must be 1 to 64 letters, digits, dots, hyphens or underscores, starting with a letter or digit")
	}
	if !validate.NonBlank(in.DisplayName, 200) {
		f.Add("display_name", "is required (at most 200 characters)")
	}
	if in.Email != "" && !validate.Email(in.Email) {
		f.Add("email", "must be a valid email address")
	}
	if err := f.Err(); err != nil {
		return User{}, Link{}, err
	}

	u := User{
		ID: uuid.Must(uuid.NewV7()), Username: in.Username, DisplayName: in.DisplayName, Email: in.Email,
		Status: StatusInvited, Local: true, CreatedAt: s.cfg.Now(),
	}
	link := s.newLink(KindInvite, s.cfg.InviteTTL)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var email *string
		if in.Email != "" {
			email = &in.Email
		}
		err := q.InsertUser(ctx, accountsdb.InsertUserParams{ID: u.ID, Username: u.Username, Email: email, DisplayName: u.DisplayName})
		if err != nil {
			return uniqueToField(err)
		}
		if err := q.InsertLocalIdentityNoPassword(ctx, accountsdb.InsertLocalIdentityNoPasswordParams{ID: uuid.Must(uuid.NewV7()), UserID: u.ID}); err != nil {
			return fmt.Errorf("create identity: %w", err)
		}
		if err := s.storeLink(ctx, q, actor, u.ID, link); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "user.invited", TargetType: "user", TargetID: u.ID,
			Details: map[string]any{"username": u.Username},
		})
	})
	if err != nil {
		return User{}, Link{}, err
	}
	return u, link, nil
}

func uniqueToField(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "users_username_lower_key":
			return validate.FieldErrors{"username": "is already taken"}
		case "users_email_lower_key":
			return validate.FieldErrors{"email": "is already used by another account"}
		}
	}
	return fmt.Errorf("create user: %w", err)
}

// lockTarget loads and locks the target of an admin action, refusing
// self-targeting.
func (s *Service) lockTarget(ctx context.Context, q *accountsdb.Queries, actor audit.Actor, userID uuid.UUID) (accountsdb.LockUserRow, error) {
	if actor.UserID == userID {
		return accountsdb.LockUserRow{}, ErrSelf
	}
	u, err := q.LockUser(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrUserNotFound
	}
	if err != nil {
		return u, fmt.Errorf("load user: %w", err)
	}
	return u, nil
}

// ReissueInvite replaces an unaccepted invite link (lost or expired).
func (s *Service) ReissueInvite(ctx context.Context, actor audit.Actor, userID uuid.UUID) (Link, error) {
	link := s.newLink(KindInvite, s.cfg.InviteTTL)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		u, err := s.lockTarget(ctx, q, actor, userID)
		switch {
		case err != nil:
			return err
		case !u.IsLocal:
			return ErrNotLocal
		case !u.Active:
			return ErrInactive
		case u.HasPassword:
			return ErrAlreadyAccepted
		}
		if err := s.storeLink(ctx, q, actor, userID, link); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "user.invite_reissued", TargetType: "user", TargetID: userID})
	})
	return link, err
}

// IssuePasswordReset returns a reset link for a local user who has a
// password. Redeeming it ends their sessions but leaves MFA in place.
func (s *Service) IssuePasswordReset(ctx context.Context, actor audit.Actor, userID uuid.UUID) (Link, error) {
	link := s.newLink(KindPasswordReset, s.cfg.ResetTTL)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		u, err := s.lockTarget(ctx, q, actor, userID)
		switch {
		case err != nil:
			return err
		case !u.IsLocal:
			return ErrNotLocal
		case !u.Active:
			return ErrInactive
		case !u.HasPassword:
			return ErrInvitePending
		}
		if err := s.storeLink(ctx, q, actor, userID, link); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "user.password_reset_issued", TargetType: "user", TargetID: userID})
	})
	return link, err
}

// ResetMFA removes a user's TOTP and recovery codes (lost authenticator) and
// ends their sessions. If a role requires MFA they must enrol again at next
// sign-in.
func (s *Service) ResetMFA(ctx context.Context, actor audit.Actor, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		u, err := s.lockTarget(ctx, q, actor, userID)
		if err != nil {
			return err
		}
		if !u.MfaEnabled {
			return nil // nothing to reset; not worth an error or an entry
		}
		if err := q.ClearMFA(ctx, userID); err != nil {
			return fmt.Errorf("clear MFA: %w", err)
		}
		if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
			return fmt.Errorf("delete recovery codes: %w", err)
		}
		if err := q.EndUserSessions(ctx, userID); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "user.mfa_reset", TargetType: "user", TargetID: userID})
	})
}

// Deactivate blocks a user from signing in, ends their sessions and
// revokes their links. Their history stays. The last active system admin
// can't be deactivated.
func (s *Service) Deactivate(ctx context.Context, actor audit.Actor, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.AdminGuardLock(ctx, rbac.AdminGuardKey); err != nil {
			return fmt.Errorf("admin guard: %w", err)
		}
		u, err := s.lockTarget(ctx, q, actor, userID)
		if err != nil {
			return err
		}
		if !u.Active {
			return nil
		}
		if u.IsSystemAdmin {
			others, err := q.CountOtherActiveSystemAdmins(ctx, userID)
			if err != nil {
				return fmt.Errorf("count admins: %w", err)
			}
			if others == 0 {
				return ErrLastAdmin
			}
		}
		if err := q.SetUserActive(ctx, accountsdb.SetUserActiveParams{ID: userID, Active: false}); err != nil {
			return fmt.Errorf("deactivate: %w", err)
		}
		if err := q.EndUserSessions(ctx, userID); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}
		if err := q.DeleteUnusedTokens(ctx, userID); err != nil {
			return fmt.Errorf("revoke links: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "user.deactivated", TargetType: "user", TargetID: userID})
	})
}

// Activate lets a deactivated user sign in again.
func (s *Service) Activate(ctx context.Context, actor audit.Actor, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		u, err := s.lockTarget(ctx, q, actor, userID)
		if err != nil {
			return err
		}
		if u.Active {
			return nil
		}
		if err := q.SetUserActive(ctx, accountsdb.SetUserActiveParams{ID: userID, Active: true}); err != nil {
			return fmt.Errorf("activate: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "user.activated", TargetType: "user", TargetID: userID})
	})
}

// LinkInfo is what the set-password page shows before the user submits.
type LinkInfo struct {
	Kind        string
	Username    string
	DisplayName string
	ExpiresAt   time.Time
}

// InspectLink describes a valid link without using it.
func (s *Service) InspectLink(ctx context.Context, value string) (LinkInfo, error) {
	if value == "" || len(value) > 128 {
		return LinkInfo{}, ErrTokenInvalid
	}
	t, err := s.q.GetToken(ctx, hashToken(value))
	if errors.Is(err, pgx.ErrNoRows) {
		return LinkInfo{}, ErrTokenInvalid
	}
	if err != nil {
		return LinkInfo{}, fmt.Errorf("load link: %w", err)
	}
	if t.UsedAt != nil || !s.cfg.Now().Before(t.ExpiresAt) || !t.Active {
		return LinkInfo{}, ErrTokenInvalid
	}
	return LinkInfo{Kind: t.Kind, Username: t.Username, DisplayName: t.DisplayName, ExpiresAt: t.ExpiresAt}, nil
}

// RedeemLink sets the user's password from an invite or reset link. The
// link works once. A reset also ends every existing session, so whoever
// held the old password is signed out. The user then signs in normally,
// MFA included: a link never stands in for the second factor.
func (s *Service) RedeemLink(ctx context.Context, value, password string, ip string) error {
	if value == "" || len(value) > 128 {
		return ErrTokenInvalid
	}
	if err := auth.CheckPasswordPolicy(password); err != nil {
		return validate.FieldErrors{"password": err.Error()}
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return err
	}
	now := s.cfg.Now()
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		t, err := q.LockToken(ctx, hashToken(value))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTokenInvalid
		}
		if err != nil {
			return fmt.Errorf("load link: %w", err)
		}
		if t.UsedAt != nil || !now.Before(t.ExpiresAt) || !t.Active {
			return ErrTokenInvalid
		}
		n, err := q.SetLocalPassword(ctx, accountsdb.SetLocalPasswordParams{UserID: t.UserID, PasswordHash: &hash})
		if err != nil {
			return fmt.Errorf("set password: %w", err)
		}
		if n != 1 {
			return ErrTokenInvalid // local identity gone since the link was made
		}
		if err := q.ConsumeToken(ctx, accountsdb.ConsumeTokenParams{ID: t.ID, Now: now}); err != nil {
			return fmt.Errorf("consume link: %w", err)
		}
		if err := q.EndUserSessions(ctx, t.UserID); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}
		action := "user.invite_accepted"
		if t.Kind == KindPasswordReset {
			action = "user.password_reset_completed"
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor:  audit.Actor{UserID: t.UserID, Username: t.Username, IP: ip},
			Action: action, TargetType: "user", TargetID: t.UserID,
		})
	})
}

// GetUser returns one user.
func (s *Service) GetUser(ctx context.Context, id uuid.UUID) (User, error) {
	r, err := s.q.GetUser(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("get user: %w", err)
	}
	return User{
		ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, Email: deref(r.Email),
		Status: status(r.Active, r.IsLocal, r.HasPassword), Local: r.IsLocal, Providers: r.Providers, MFAEnabled: r.MfaEnabled, CreatedAt: r.CreatedAt,
	}, nil
}

// likeEscaper escapes LIKE wildcards so a search matches them literally
// (PostgreSQL's default escape character is the backslash).
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// MaxPageSize caps ListUsers.
const MaxPageSize = 200

// ListUsers returns up to limit users after the cursor (nil for the first
// page), and the cursor for the next page (nil at the end). A non-empty
// search keeps users whose username, display name or email contains it,
// ignoring case.
func (s *Service) ListUsers(ctx context.Context, after *uuid.UUID, search string, limit int) ([]User, *uuid.UUID, error) {
	limit = min(max(limit, 1), MaxPageSize)
	arg := accountsdb.ListUsersParams{MaxRows: int32(limit + 1)} //nolint:gosec // bounded above
	if after != nil {
		arg.After = uuid.NullUUID{UUID: *after, Valid: true}
	}
	if search = strings.TrimSpace(search); search != "" {
		p := "%" + likeEscaper.Replace(search) + "%"
		arg.Pattern = &p
	}
	rows, err := s.q.ListUsers(ctx, arg)
	if err != nil {
		return nil, nil, fmt.Errorf("list users: %w", err)
	}
	var next *uuid.UUID
	if len(rows) > limit {
		rows = rows[:limit]
		id := rows[limit-1].ID
		next = &id
	}
	out := make([]User, len(rows))
	for i, r := range rows {
		out[i] = User{
			ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, Email: deref(r.Email),
			Status: status(r.Active, r.IsLocal, r.HasPassword), Local: r.IsLocal, Providers: r.Providers, MFAEnabled: r.MfaEnabled, CreatedAt: r.CreatedAt,
		}
	}
	return out, next, nil
}

// PurgeLinks deletes expired and used links. Safe on every replica.
func (s *Service) PurgeLinks(ctx context.Context) (int64, error) {
	return s.q.DeleteExpiredTokens(ctx, s.cfg.Now())
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
