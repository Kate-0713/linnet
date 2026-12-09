// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth/authdb"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrSetupDone means the instance already has users.
	ErrSetupDone = errors.New("auth: setup has already been completed")
	// ErrBadSetupToken means the setup token is missing or wrong.
	ErrBadSetupToken = errors.New("auth: invalid setup token")
)

// setupLockKey is the advisory-lock key that serialises setup attempts.
const setupLockKey = 0x6c696e6e65740001 // "linnet" + 1

// deriveSetupToken derives the one-time setup token from the secret key.
// Every replica derives the same token without storing anything, and only
// someone holding the secret key or reading the server log can claim a
// fresh, internet-exposed instance.
func deriveSetupToken(secretKey []byte) string {
	mac := hmac.New(sha256.New, secretKey)
	mac.Write([]byte("linnet/setup-token/v1"))
	raw := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(mac.Sum(nil)))[:20]
	return raw[0:5] + "-" + raw[5:10] + "-" + raw[10:15] + "-" + raw[15:20]
}

// SetupToken returns the token to print in the log while setup is pending.
func (s *Service) SetupToken() string { return s.setupToken }

func normaliseSetupToken(t string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(t)))
}

// SetupNeeded reports whether the instance has no users yet.
func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	hasUsers, err := s.q.AnyUsers(ctx)
	if err != nil {
		return false, fmt.Errorf("check for users: %w", err)
	}
	return !hasUsers, nil
}

// SetupInput is what the first-run wizard collects.
type SetupInput struct {
	SetupToken  string
	Username    string
	Email       string // optional
	DisplayName string
	Password    string
	Department  DepartmentInput
}

// DepartmentInput describes the first department.
type DepartmentInput struct {
	Name         string
	Slug         string
	TicketPrefix string
}

func (in *SetupInput) validate() error {
	in.Username = strings.TrimSpace(in.Username)
	in.Email = strings.TrimSpace(in.Email)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Department.Name = strings.TrimSpace(in.Department.Name)
	in.Department.Slug = strings.TrimSpace(in.Department.Slug)
	in.Department.TicketPrefix = strings.TrimSpace(in.Department.TicketPrefix)

	f := validate.FieldErrors{}
	if !validate.Username(in.Username) {
		f.Add("username", "must be 1 to 64 letters, digits, dots, hyphens or underscores, starting with a letter or digit")
	}
	if in.Email != "" && !validate.Email(in.Email) {
		f.Add("email", "must be a valid email address")
	}
	if !validate.NonBlank(in.DisplayName, 200) {
		f.Add("display_name", "is required (at most 200 characters)")
	}
	if err := CheckPasswordPolicy(in.Password); err != nil {
		f.Add("password", err.Error())
	}
	if !validate.NonBlank(in.Department.Name, 200) {
		f.Add("department.name", "is required (at most 200 characters)")
	}
	if !validate.Slug(in.Department.Slug) {
		if validate.SlugReserved(in.Department.Slug) {
			f.Add("department.slug", "is reserved by Linnet; choose another")
		} else {
			f.Add("department.slug", "must be lowercase letters, digits and single hyphens")
		}
	}
	if !validate.TicketPrefix(in.Department.TicketPrefix) {
		f.Add("department.ticket_prefix", "must be 1 to 10 capital letters or digits, starting with a letter")
	}
	return f.Err()
}

// Setup creates the first system admin and the first department, and logs
// the admin in. It works exactly once per instance.
func (s *Service) Setup(ctx context.Context, in SetupInput, meta Meta) (Session, error) {
	want := normaliseSetupToken(s.setupToken)
	if subtle.ConstantTimeCompare([]byte(normaliseSetupToken(in.SetupToken)), []byte(want)) != 1 {
		return Session{}, ErrBadSetupToken
	}
	if err := in.validate(); err != nil {
		return Session{}, err
	}
	hash, err := s.hasher.Hash(ctx, in.Password)
	if err != nil {
		return Session{}, err
	}

	var sess Session
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.SetupLock(ctx, setupLockKey); err != nil {
			return fmt.Errorf("setup lock: %w", err)
		}
		hasUsers, err := q.AnyUsers(ctx)
		if err != nil {
			return fmt.Errorf("check for users: %w", err)
		}
		if hasUsers {
			return ErrSetupDone
		}

		userID := uuid.Must(uuid.NewV7())
		var email *string
		if in.Email != "" {
			email = &in.Email
		}
		if err := q.InsertUser(ctx, authdb.InsertUserParams{ID: userID, Username: in.Username, Email: email, DisplayName: in.DisplayName}); err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		if err := q.InsertLocalIdentity(ctx, authdb.InsertLocalIdentityParams{
			ID: uuid.Must(uuid.NewV7()), UserID: userID, PasswordHash: &hash,
		}); err != nil {
			return fmt.Errorf("create identity: %w", err)
		}
		n, err := q.GrantGlobalRole(ctx, authdb.GrantGlobalRoleParams{UserID: userID, RoleKey: rbac.RoleSystemAdmin})
		if err != nil {
			return fmt.Errorf("grant system admin: %w", err)
		}
		if n != 1 {
			return errors.New("grant system admin: built-in role missing (EnsureBuiltinRoles not run)")
		}
		if err := q.InsertDepartment(ctx, authdb.InsertDepartmentParams{
			ID: uuid.Must(uuid.NewV7()), Name: in.Department.Name, Slug: in.Department.Slug, TicketPrefix: in.Department.TicketPrefix,
		}); err != nil {
			return fmt.Errorf("create department: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			Actor:  audit.Actor{UserID: userID, Username: in.Username, IP: meta.IP},
			Action: "system.setup_completed", TargetType: "user", TargetID: userID,
			Details: map[string]any{"department": in.Department.Slug},
		}); err != nil {
			return err
		}
		sess, err = s.createSession(ctx, q, userID, meta, false)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return sess, nil
}
