// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth/authdb"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrNoAccess means the provider vouched for the person, but no group
	// mapping gives them a department and they have no Linnet account.
	ErrNoAccess = errors.New("auth: your account has no access to Linnet; ask an administrator")
	// ErrUsernameTaken means a first sign-in matched an existing account
	// that this provider may not link to.
	ErrUsernameTaken = errors.New("auth: a Linnet account with this username already exists; ask an administrator to link it")
	// ErrBadExternalUsername means the provider's username can't be used
	// as a Linnet username.
	ErrBadExternalUsername = errors.New("auth: the username from your identity provider isn't valid in Linnet; ask an administrator")
	// ErrDirectoryUnavailable means no directory could be reached. It is
	// reported separately so people don't think their password is wrong.
	ErrDirectoryUnavailable = errors.New("auth: the sign-in directory is unavailable; try again shortly")
	// ErrProviderDisabled means the provider was switched off mid-flow.
	ErrProviderDisabled = errors.New("auth: this sign-in method is disabled")
)

// ExternalIdentity is a person a directory or identity provider has
// authenticated.
type ExternalIdentity struct {
	ProviderID  uuid.UUID
	Kind        string // "ldap" or "oidc"
	Subject     string // stable ID: objectGUID, entryUUID or the OIDC sub
	Username    string
	DisplayName string
	Email       string
	// Groups are matched case-insensitively against group mappings. LDAP
	// gives each group's DN and its CN, so a mapping can use either.
	Groups []string
	// GroupsIncomplete means the provider said there were more groups than
	// it would list (Entra ID's "overage"). Memberships are then left as
	// they are rather than synced to a partial list.
	GroupsIncomplete bool
}

// PasswordDirectory checks usernames and passwords against directories
// (LDAP). The sso package implements it.
type PasswordDirectory interface {
	// AuthenticatePassword tries each enabled directory in order. It
	// returns ErrInvalidCredentials when none accepts the pair, and
	// ErrDirectoryUnavailable when one that might have couldn't be reached.
	AuthenticatePassword(ctx context.Context, username, password string) (ExternalIdentity, error)
	// VerifyPassword checks a password with one directory, for
	// re-authentication (enrolling MFA).
	VerifyPassword(ctx context.Context, providerID uuid.UUID, username, password string) error
}

// SetDirectory enables directory sign-in.
func (s *Service) SetDirectory(d PasswordDirectory) { s.dir = d }

// loginDirectory signs in a username that has no local password.
//
// The lockout is checked before the directory is asked, so guessing
// through Linnet can't lock the person out of the directory itself (and
// the whole domain with it). The directory is called outside any
// transaction: holding a database connection through a network call would
// let slow logins exhaust the pool.
func (s *Service) loginDirectory(ctx context.Context, username, password string, meta Meta) (LoginResult, error) {
	if s.dir == nil || password == "" {
		s.hasher.VerifyDummy(ctx, password)
		return LoginResult{}, ErrInvalidCredentials
	}
	now := s.cfg.Now()
	known, err := s.q.DirectoryIdentitiesByUsername(ctx, username)
	if err != nil {
		return LoginResult{}, fmt.Errorf("load directory identities: %w", err)
	}
	for _, id := range known {
		if !id.Active || isLocked(id.LockedUntil, now) {
			return LoginResult{}, ErrInvalidCredentials
		}
	}
	ext, err := s.dir.AuthenticatePassword(ctx, username, password)
	if errors.Is(err, ErrInvalidCredentials) {
		for _, id := range known {
			if err := s.countFailure(ctx, id.ID); err != nil {
				return LoginResult{}, err
			}
		}
		return LoginResult{}, ErrInvalidCredentials
	}
	if err != nil {
		return LoginResult{}, err
	}
	return s.SignIn(ctx, ext, meta, false)
}

// linkFallback runs after a wrong local password. If the account isn't
// linked to any provider yet and a directory allows linking by username,
// the password may be the person's directory password: they are moving to
// the directory. The local failure has already been counted, so this
// doesn't give guesses a free second try.
func (s *Service) linkFallback(ctx context.Context, userID uuid.UUID, username, password string, meta Meta) (LoginResult, error) {
	if s.dir == nil {
		return LoginResult{}, ErrInvalidCredentials
	}
	linked, err := s.q.HasExternalIdentity(ctx, userID)
	if err != nil {
		return LoginResult{}, fmt.Errorf("check identities: %w", err)
	}
	possible, err := s.q.AnyLinkingDirectory(ctx)
	if err != nil {
		return LoginResult{}, fmt.Errorf("check directories: %w", err)
	}
	if linked || !possible {
		return LoginResult{}, ErrInvalidCredentials
	}
	ext, err := s.dir.AuthenticatePassword(ctx, username, password)
	if err != nil {
		return LoginResult{}, ErrInvalidCredentials
	}
	return s.SignIn(ctx, ext, meta, false)
}

// countFailure records a failed directory password for an identity.
func (s *Service) countFailure(ctx context.Context, identityID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.LockIdentityFailures(ctx, identityID)
		if err != nil {
			return fmt.Errorf("lock identity: %w", err)
		}
		return s.recordFailure(ctx, q, identityID, n, s.cfg.Now())
	})
}

// SignIn turns an authenticated external identity into a session (or an
// MFA challenge). In one transaction it:
//
//  1. finds the Linnet account for (provider, subject); failing that, links
//     an account with the same username if the provider allows it; failing
//     that, creates an account, but only if group mappings give the person
//     a role in at least one department;
//  2. refreshes the display name and email from the provider;
//  3. re-syncs department roles from the person's groups;
//  4. asks for the Linnet TOTP code if the user has one and the provider
//     didn't do MFA itself (mfaDone).
func (s *Service) SignIn(ctx context.Context, ext ExternalIdentity, meta Meta, mfaDone bool) (LoginResult, error) {
	if ext.Subject == "" || ext.ProviderID == uuid.Nil {
		return LoginResult{}, errors.New("auth: external identity without a subject")
	}
	var res LoginResult
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		pol, err := q.GetProviderPolicy(ctx, ext.ProviderID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!pol.Enabled || pol.Kind != ext.Kind)) {
			return ErrProviderDisabled
		}
		if err != nil {
			return fmt.Errorf("load provider: %w", err)
		}
		mappings, err := q.ProviderMappings(ctx, ext.ProviderID)
		if err != nil {
			return fmt.Errorf("load group mappings: %w", err)
		}

		var (
			userID, identityID uuid.UUID
			mfaEnabled         bool
			actor              = audit.Actor{Username: ext.Username, IP: meta.IP}
		)
		cur, err := q.LockExternalIdentity(ctx, authdb.LockExternalIdentityParams{ProviderID: uuid.NullUUID{UUID: ext.ProviderID, Valid: true}, Subject: ext.Subject})
		switch {
		case err == nil:
			if !cur.Active {
				return ErrInvalidCredentials
			}
			userID, identityID, mfaEnabled = cur.UserID, cur.IdentityID, cur.MfaEnabled
		case errors.Is(err, pgx.ErrNoRows):
			userID, identityID, mfaEnabled, err = s.firstSignIn(ctx, tx, q, ext, pol.LinkByUsername, mappings, meta)
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("load identity: %w", err)
		}
		actor.UserID = userID

		if err := s.refreshProfile(ctx, q, userID, ext); err != nil {
			return err
		}
		if err := s.syncGroups(ctx, tx, q, actor, userID, ext, mappings); err != nil {
			return err
		}

		now := s.cfg.Now()
		if mfaEnabled && !mfaDone {
			c := Challenge{Token: randomToken(), ExpiresAt: now.Add(challengeTTL)}
			if err := q.CreateMFAChallenge(ctx, authdb.CreateMFAChallengeParams{
				ID: uuid.Must(uuid.NewV7()), TokenHash: hashToken(c.Token), UserID: userID,
				IdentityID: identityID, ExpiresAt: c.ExpiresAt,
			}); err != nil {
				return fmt.Errorf("create MFA challenge: %w", err)
			}
			res.Challenge = &c
			return nil
		}
		if err := q.RecordLoginSuccess(ctx, authdb.RecordLoginSuccessParams{ID: identityID, Now: now}); err != nil {
			return fmt.Errorf("record success: %w", err)
		}
		sess, err := s.createSession(ctx, q, userID, meta, mfaDone)
		if err != nil {
			return err
		}
		res.Session = &sess
		return nil
	})
	return res, err
}

// firstSignIn links or creates the account for an identity seen for the
// first time.
func (s *Service) firstSignIn(ctx context.Context, tx pgx.Tx, q *authdb.Queries, ext ExternalIdentity, linkByUsername bool,
	mappings []authdb.ProviderMappingsRow, meta Meta,
) (userID, identityID uuid.UUID, mfaEnabled bool, err error) {
	identityID = uuid.Must(uuid.NewV7())
	insertIdentity := func(user uuid.UUID) error {
		if err := q.InsertExternalIdentity(ctx, authdb.InsertExternalIdentityParams{
			ID: identityID, UserID: user, Provider: ext.Kind,
			AuthProviderID: uuid.NullUUID{UUID: ext.ProviderID, Valid: true}, Subject: ext.Subject,
		}); err != nil {
			return fmt.Errorf("insert identity: %w", err)
		}
		return nil
	}

	existing, err := q.LockUserByUsername(ctx, authdb.LockUserByUsernameParams{
		ProviderID: uuid.NullUUID{UUID: ext.ProviderID, Valid: true}, Username: ext.Username,
	})
	switch {
	case err == nil:
		// Linking needs the provider's opt-in, and never replaces an
		// identity the account already has with this provider (the
		// directory's ID for the person changed: an admin should look).
		if !linkByUsername || existing.HasProviderIdentity {
			return uuid.Nil, uuid.Nil, false, ErrUsernameTaken
		}
		if !existing.Active {
			return uuid.Nil, uuid.Nil, false, ErrInvalidCredentials
		}
		if err := insertIdentity(existing.ID); err != nil {
			return uuid.Nil, uuid.Nil, false, err
		}
		removed, err := q.ClearLocalPassword(ctx, existing.ID)
		if err != nil {
			return uuid.Nil, uuid.Nil, false, fmt.Errorf("remove local password: %w", err)
		}
		err = audit.Record(ctx, tx, audit.Entry{
			Actor: audit.Actor{UserID: existing.ID, Username: ext.Username, IP: meta.IP}, Action: "auth.identity_linked",
			TargetType: "user", TargetID: existing.ID,
			Details: map[string]any{"provider_id": ext.ProviderID, "kind": ext.Kind, "subject": ext.Subject,
				"local_password_removed": removed > 0},
		})
		return existing.ID, identityID, existing.MfaEnabled, err
	case !errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, uuid.Nil, false, fmt.Errorf("look up username: %w", err)
	}

	// New account: only for people the group mappings let in.
	if len(bestRoles(mappings, ext.Groups)) == 0 {
		return uuid.Nil, uuid.Nil, false, ErrNoAccess
	}
	if !validate.Username(ext.Username) {
		return uuid.Nil, uuid.Nil, false, ErrBadExternalUsername
	}
	userID = uuid.Must(uuid.NewV7())
	if err := q.InsertUser(ctx, authdb.InsertUserParams{
		ID: userID, Username: ext.Username, DisplayName: displayNameOr(ext), Email: nil,
	}); err != nil {
		return uuid.Nil, uuid.Nil, false, fmt.Errorf("create user: %w", err)
	}
	if err := insertIdentity(userID); err != nil {
		return uuid.Nil, uuid.Nil, false, err
	}
	err = audit.Record(ctx, tx, audit.Entry{
		Actor: audit.Actor{UserID: userID, Username: ext.Username, IP: meta.IP}, Action: "auth.user_provisioned",
		TargetType: "user", TargetID: userID,
		Details: map[string]any{"provider_id": ext.ProviderID, "kind": ext.Kind, "subject": ext.Subject},
	})
	return userID, identityID, false, err
}

func displayNameOr(ext ExternalIdentity) string {
	if n := strings.TrimSpace(ext.DisplayName); n != "" && len(n) <= 200 {
		return n
	}
	return ext.Username
}

// refreshProfile copies the display name and email from the provider, so
// a rename in the directory reaches Linnet. An email another account
// already uses is skipped rather than failing the sign-in.
func (s *Service) refreshProfile(ctx context.Context, q *authdb.Queries, userID uuid.UUID, ext ExternalIdentity) error {
	cur, err := q.GetProfile(ctx, userID)
	if err != nil {
		return fmt.Errorf("load profile: %w", err)
	}
	name, email := displayNameOr(ext), cur.Email
	if e := strings.TrimSpace(ext.Email); e != "" && validate.Email(e) {
		taken, err := q.EmailTakenByOther(ctx, authdb.EmailTakenByOtherParams{Email: e, UserID: userID})
		if err != nil {
			return fmt.Errorf("check email: %w", err)
		}
		if !taken {
			email = &e
		}
	}
	if name == cur.DisplayName && strEq(email, cur.Email) {
		return nil
	}
	if err := q.UpdateProfile(ctx, authdb.UpdateProfileParams{ID: userID, DisplayName: name, Email: email}); err != nil {
		return fmt.Errorf("update profile: %w", err)
	}
	return nil
}

func strEq(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// syncGroups applies group mappings to the user's department roles.
func (s *Service) syncGroups(ctx context.Context, tx pgx.Tx, q *authdb.Queries, actor audit.Actor, userID uuid.UUID,
	ext ExternalIdentity, mappings []authdb.ProviderMappingsRow,
) error {
	if len(mappings) == 0 || ext.GroupsIncomplete {
		return nil
	}
	rows, err := q.LockUserMemberships(ctx, userID)
	if err != nil {
		return fmt.Errorf("load memberships: %w", err)
	}
	current := make(map[uuid.UUID]membership, len(rows))
	for _, r := range rows {
		current[r.DepartmentID] = membership{role: r.RoleID, manual: r.Source != "group_sync"}
	}
	changes := planSync(mappings, ext.Groups, current)
	if len(changes) == 0 {
		return nil
	}
	detail := make([]map[string]any, 0, len(changes))
	for _, c := range changes {
		p := struct{ UserID, DepartmentID, RoleID uuid.UUID }{userID, c.dept, c.role}
		switch c.op {
		case opAdd:
			err = q.InsertSyncedMembership(ctx, authdb.InsertSyncedMembershipParams{UserID: p.UserID, DepartmentID: p.DepartmentID, RoleID: p.RoleID})
		case opChange:
			err = q.UpdateSyncedMembership(ctx, authdb.UpdateSyncedMembershipParams{UserID: p.UserID, DepartmentID: p.DepartmentID, RoleID: p.RoleID})
		case opRemove:
			err = q.DeleteSyncedMembership(ctx, authdb.DeleteSyncedMembershipParams{UserID: p.UserID, DepartmentID: p.DepartmentID})
		}
		if err != nil {
			return fmt.Errorf("sync membership: %w", err)
		}
		d := map[string]any{"op": string(c.op), "department_id": c.dept}
		if c.op != opRemove {
			d["role_id"] = c.role
		}
		detail = append(detail, d)
	}
	return audit.Record(ctx, tx, audit.Entry{
		Actor: actor, Action: "auth.groups_synced", TargetType: "user", TargetID: userID,
		Details: map[string]any{"provider_id": ext.ProviderID, "changes": detail},
	})
}

type membership struct {
	role   uuid.UUID
	manual bool
}

type syncOp string

const (
	opAdd    syncOp = "added"
	opChange syncOp = "changed"
	opRemove syncOp = "removed"
)

type syncChange struct {
	op   syncOp
	dept uuid.UUID
	role uuid.UUID
}

// bestRoles picks, per department, the role from the highest-precedence
// mapping whose group the person is in.
func bestRoles(mappings []authdb.ProviderMappingsRow, groups []string) map[uuid.UUID]uuid.UUID {
	in := make(map[string]bool, len(groups))
	for _, g := range groups {
		in[strings.ToLower(strings.TrimSpace(g))] = true
	}
	best := map[uuid.UUID]authdb.ProviderMappingsRow{}
	for _, m := range mappings {
		if !in[strings.ToLower(strings.TrimSpace(m.GroupName))] {
			continue
		}
		if b, ok := best[m.DepartmentID]; !ok || m.Precedence > b.Precedence {
			best[m.DepartmentID] = m
		}
	}
	out := make(map[uuid.UUID]uuid.UUID, len(best))
	for d, m := range best {
		out[d] = m.RoleID
	}
	return out
}

// planSync works out membership changes. Only departments this provider
// has mappings in are touched, and manual memberships never are: an admin
// who adds someone by hand keeps that decision.
func planSync(mappings []authdb.ProviderMappingsRow, groups []string, current map[uuid.UUID]membership) []syncChange {
	want := bestRoles(mappings, groups)
	seen := map[uuid.UUID]bool{}
	var out []syncChange
	for _, m := range mappings {
		d := m.DepartmentID
		if seen[d] {
			continue
		}
		seen[d] = true
		cur, has := current[d]
		role, wanted := want[d]
		switch {
		case has && cur.manual:
		case wanted && !has:
			out = append(out, syncChange{opAdd, d, role})
		case wanted && cur.role != role:
			out = append(out, syncChange{opChange, d, role})
		case !wanted && has:
			out = append(out, syncChange{opRemove, d, uuid.Nil})
		}
	}
	return out
}
