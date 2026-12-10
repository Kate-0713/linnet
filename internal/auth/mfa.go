// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth/authdb"
)

var (
	// ErrMFAAlreadyEnabled means the user already has TOTP set up.
	ErrMFAAlreadyEnabled = errors.New("auth: MFA is already enabled")
	// ErrMFANotEnabled means the user has no confirmed TOTP.
	ErrMFANotEnabled = errors.New("auth: MFA is not enabled")
	// ErrNoPendingEnrolment means ConfirmTOTP was called before BeginTOTP.
	ErrNoPendingEnrolment = errors.New("auth: no TOTP enrolment in progress")
	// ErrInvalidCode means a TOTP or recovery code did not match.
	ErrInvalidCode = errors.New("auth: invalid code")
	// ErrMFARequired means MFA can't be turned off: a role requires it.
	ErrMFARequired = errors.New("auth: MFA is required by one of your roles")
	// ErrLocalAccountsOnly means the user has neither a local password nor
	// a directory account: OIDC accounts get MFA from their provider.
	ErrLocalAccountsOnly = errors.New("auth: TOTP is for local and directory accounts; use your identity provider's MFA")
	// ErrChallengeInvalid means the login challenge is unknown, used up or
	// expired. The user starts again from the password step.
	ErrChallengeInvalid = errors.New("auth: login challenge expired or invalid")
)

func totpContext(userID uuid.UUID) string { return "totp:" + userID.String() }

func (s *Service) recoveryHash(userID uuid.UUID, code string) []byte {
	return s.box.MAC("recovery:"+userID.String(), []byte(normaliseRecoveryCode(code)))
}

// Enrolment is a TOTP secret awaiting confirmation. URL is the otpauth://
// URI for a QR code; Secret is for manual entry.
type Enrolment struct {
	Secret string
	URL    string
}

// BeginTOTP starts (or restarts) TOTP enrolment with a fresh secret. The
// secret is stored encrypted but is inactive until ConfirmTOTP.
//
// The current password is required, so a stolen session can't enrol an
// attacker's authenticator. Wrong passwords count towards the lockout.
func (s *Service) BeginTOTP(ctx context.Context, userID uuid.UUID, password string) (Enrolment, error) {
	var (
		e         Enrolment
		wrongPass bool
		directory bool
	)
	now := s.cfg.Now()
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		id, err := q.LockLocalIdentityByUser(ctx, userID)
		if errors.Is(err, sql.ErrNoRows) {
			directory = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("load identity: %w", err)
		}
		if id.PasswordHash == nil || isLocked(id.LockedUntil, now) || len(password) > MaxPasswordLen {
			s.hasher.VerifyDummy(ctx, password)
			return ErrInvalidCredentials
		}
		ok, _, err := s.hasher.Verify(ctx, password, *id.PasswordHash)
		if err != nil {
			return fmt.Errorf("verify password: %w", err)
		}
		if !ok {
			wrongPass = true
			return s.recordFailure(ctx, q, id.ID, id.FailedAttempts, now)
		}
		e, err = s.startTOTP(ctx, q, userID)
		return err
	})
	if err != nil {
		return Enrolment{}, err
	}
	if wrongPass {
		return Enrolment{}, ErrInvalidCredentials
	}
	if directory {
		return s.beginDirectoryTOTP(ctx, userID, password)
	}
	return e, nil
}

// beginDirectoryTOTP is BeginTOTP for a directory (LDAP) account: the
// password is checked with the directory, outside a transaction, and
// failures count towards the same lockout as sign-in. OIDC-only accounts
// get MFA from their provider and can't enrol here.
func (s *Service) beginDirectoryTOTP(ctx context.Context, userID uuid.UUID, password string) (Enrolment, error) {
	id, err := s.q.DirectoryIdentityByUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || s.dir == nil {
		return Enrolment{}, ErrLocalAccountsOnly
	}
	if err != nil {
		return Enrolment{}, fmt.Errorf("load identity: %w", err)
	}
	if password == "" || len(password) > MaxPasswordLen || isLocked(id.LockedUntil, s.cfg.Now()) {
		return Enrolment{}, ErrInvalidCredentials
	}
	err = s.dir.VerifyPassword(ctx, id.AuthProviderID.UUID, id.Username, password)
	if errors.Is(err, ErrInvalidCredentials) {
		if err := s.countFailure(ctx, id.ID); err != nil {
			return Enrolment{}, err
		}
		return Enrolment{}, ErrInvalidCredentials
	}
	if err != nil {
		return Enrolment{}, err
	}
	var e Enrolment
	err = s.db.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		e, err = s.startTOTP(ctx, s.q.WithTx(tx), userID)
		return err
	})
	return e, err
}

// startTOTP stores a fresh pending secret.
func (s *Service) startTOTP(ctx context.Context, q *authdb.Queries, userID uuid.UUID) (Enrolment, error) {
	st, err := q.LockMFAState(ctx, userID)
	if err != nil {
		return Enrolment{}, fmt.Errorf("load MFA state: %w", err)
	}
	if st.MfaEnabledAt != nil {
		return Enrolment{}, ErrMFAAlreadyEnabled
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer: s.cfg.Issuer, AccountName: st.Username,
		Period: totpPeriod, Digits: totpDigits,
	})
	if err != nil {
		return Enrolment{}, fmt.Errorf("generate TOTP secret: %w", err)
	}
	e := Enrolment{Secret: key.Secret(), URL: key.URL()}
	return e, q.SetPendingTOTP(ctx, authdb.SetPendingTOTPParams{
		ID: userID, Secret: s.box.Seal([]byte(e.Secret), totpContext(userID)),
	})
}

// ConfirmTOTP activates a pending enrolment once the user proves their app
// works, and returns a fresh set of recovery codes to show once.
func (s *Service) ConfirmTOTP(ctx context.Context, userID uuid.UUID, code string) ([]string, error) {
	var codes []string
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		st, err := q.LockMFAState(ctx, userID)
		if err != nil {
			return fmt.Errorf("load MFA state: %w", err)
		}
		if st.MfaEnabledAt != nil {
			return ErrMFAAlreadyEnabled
		}
		if st.MfaSecret == nil {
			return ErrNoPendingEnrolment
		}
		secret, err := s.box.Open(st.MfaSecret, totpContext(userID))
		if err != nil {
			return fmt.Errorf("decrypt TOTP secret: %w", err)
		}
		c, ok := isTOTPCode(code)
		if !ok {
			return ErrInvalidCode
		}
		step, ok := matchTOTP(string(secret), c, s.cfg.Now(), nil)
		if !ok {
			return ErrInvalidCode
		}
		if err := q.EnableTOTP(ctx, authdb.EnableTOTPParams{ID: userID, Now: s.cfg.Now(), Step: step}); err != nil {
			return fmt.Errorf("enable TOTP: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			Actor:  audit.Actor{UserID: userID, Username: st.Username},
			Action: "user.mfa_enabled", TargetType: "user", TargetID: userID,
		}); err != nil {
			return err
		}
		codes, err = s.replaceRecoveryCodes(ctx, q, userID)
		return err
	})
	return codes, err
}

// DisableTOTP turns MFA off after a valid TOTP or recovery code, unless a
// role the user holds requires it.
func (s *Service) DisableTOTP(ctx context.Context, userID uuid.UUID, code string) error {
	return s.withVerifiedMFA(ctx, userID, code, func(tx *sql.Tx, q *authdb.Queries, st authdb.LockMFAStateRow) error {
		if st.MfaRequired {
			return ErrMFARequired
		}
		if err := q.ClearTOTP(ctx, userID); err != nil {
			return fmt.Errorf("clear TOTP: %w", err)
		}
		if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
			return fmt.Errorf("delete recovery codes: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor:  audit.Actor{UserID: userID, Username: st.Username},
			Action: "user.mfa_disabled", TargetType: "user", TargetID: userID,
		})
	})
}

// RegenerateRecoveryCodes replaces all recovery codes after a valid code.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, userID uuid.UUID, code string) ([]string, error) {
	var codes []string
	err := s.withVerifiedMFA(ctx, userID, code, func(_ *sql.Tx, q *authdb.Queries, _ authdb.LockMFAStateRow) error {
		var err error
		codes, err = s.replaceRecoveryCodes(ctx, q, userID)
		return err
	})
	return codes, err
}

// withVerifiedMFA checks a TOTP or recovery code for a signed-in user, then
// runs fn in the same transaction.
func (s *Service) withVerifiedMFA(ctx context.Context, userID uuid.UUID, code string, fn func(*sql.Tx, *authdb.Queries, authdb.LockMFAStateRow) error) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		st, err := q.LockMFAState(ctx, userID)
		if err != nil {
			return fmt.Errorf("load MFA state: %w", err)
		}
		if st.MfaEnabledAt == nil {
			return ErrMFANotEnabled
		}
		ok, err := s.checkSecondFactor(ctx, q, userID, st, code)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidCode
		}
		return fn(tx, q, st)
	})
}

// checkSecondFactor verifies a TOTP code (with replay protection) or
// consumes a recovery code. The caller must be in a write transaction,
// which holds the database's write lock, so the replay check holds.
func (s *Service) checkSecondFactor(ctx context.Context, q *authdb.Queries, userID uuid.UUID, st authdb.LockMFAStateRow, input string) (bool, error) {
	if c, ok := isTOTPCode(input); ok {
		secret, err := s.box.Open(st.MfaSecret, totpContext(userID))
		if err != nil {
			return false, fmt.Errorf("decrypt TOTP secret: %w", err)
		}
		step, ok := matchTOTP(string(secret), c, s.cfg.Now(), st.MfaLastStep)
		if !ok {
			return false, nil
		}
		return true, q.SetTOTPLastStep(ctx, authdb.SetTOTPLastStepParams{ID: userID, Step: step})
	}
	if len(normaliseRecoveryCode(input)) != 10 {
		return false, nil
	}
	n, err := q.UseRecoveryCode(ctx, authdb.UseRecoveryCodeParams{
		UserID: userID, CodeHash: s.recoveryHash(userID, input), Now: s.cfg.Now(),
	})
	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}
	return n == 1, nil
}

func (s *Service) replaceRecoveryCodes(ctx context.Context, q *authdb.Queries, userID uuid.UUID) ([]string, error) {
	if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
		return nil, fmt.Errorf("delete recovery codes: %w", err)
	}
	codes := newRecoveryCodes()
	for _, c := range codes {
		if err := q.InsertRecoveryCode(ctx, authdb.InsertRecoveryCodeParams{
			ID: uuid.Must(uuid.NewV7()), UserID: userID, CodeHash: s.recoveryHash(userID, c),
		}); err != nil {
			return nil, fmt.Errorf("store recovery code: %w", err)
		}
	}
	return codes, nil
}

// CompleteMFA exchanges a login challenge and a TOTP or recovery code for a
// session. Wrong codes count towards the identity lockout, and a challenge
// allows at most challengeMaxAttempts tries.
func (s *Service) CompleteMFA(ctx context.Context, challengeToken, code string, meta Meta) (Session, error) {
	if challengeToken == "" || len(challengeToken) > 128 {
		return Session{}, ErrChallengeInvalid
	}
	now := s.cfg.Now()
	var (
		sess      Session
		outcome   error // reported after commit, so counters persist
		succeeded bool
	)
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		ch, err := q.LockMFAChallenge(ctx, hashToken(challengeToken))
		if errors.Is(err, sql.ErrNoRows) {
			outcome = ErrChallengeInvalid
			return nil
		}
		if err != nil {
			return fmt.Errorf("load challenge: %w", err)
		}
		if !now.Before(ch.ExpiresAt) || !ch.Active {
			outcome = ErrChallengeInvalid
			return q.DeleteMFAChallenge(ctx, ch.ID)
		}
		if isLocked(ch.LockedUntil, now) {
			outcome = ErrInvalidCode
			return nil
		}
		st, err := q.LockMFAState(ctx, ch.UserID)
		if err != nil {
			return fmt.Errorf("load MFA state: %w", err)
		}
		if st.MfaEnabledAt == nil {
			outcome = ErrChallengeInvalid
			return q.DeleteMFAChallenge(ctx, ch.ID)
		}
		ok, err := s.checkSecondFactor(ctx, q, ch.UserID, st, code)
		if err != nil {
			return err
		}
		if !ok {
			outcome = ErrInvalidCode
			if err := s.recordFailure(ctx, q, ch.IdentityID, ch.FailedAttempts, now); err != nil {
				return err
			}
			if ch.Attempts+1 >= challengeMaxAttempts {
				return q.DeleteMFAChallenge(ctx, ch.ID)
			}
			return q.IncrementChallengeAttempts(ctx, ch.ID)
		}
		if err := q.RecordLoginSuccess(ctx, authdb.RecordLoginSuccessParams{ID: ch.IdentityID, Now: now}); err != nil {
			return fmt.Errorf("record success: %w", err)
		}
		if err := q.DeleteMFAChallenge(ctx, ch.ID); err != nil {
			return fmt.Errorf("consume challenge: %w", err)
		}
		sess, err = s.createSession(ctx, q, ch.UserID, meta, false)
		succeeded = err == nil
		return err
	})
	if err != nil {
		return Session{}, err
	}
	if !succeeded {
		return Session{}, outcome
	}
	return sess, nil
}
