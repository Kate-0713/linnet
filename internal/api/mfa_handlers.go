// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"net/http"

	"github.com/kate-0713/linnet/internal/auth"
)

// requireSession returns the request's session or writes a 401.
func requireSession(w http.ResponseWriter, r *http.Request) (auth.Session, bool) {
	sess, ok := SessionFrom(r.Context())
	if !ok {
		writeProblem(w, http.StatusUnauthorized, "")
	}
	return sess, ok
}

// writeMFAError maps MFA service errors to responses.
func (h *authHandlers) writeMFAError(w http.ResponseWriter, err error, op string) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeProblem(w, http.StatusUnauthorized, "incorrect password")
	case errors.Is(err, auth.ErrInvalidCode):
		writeProblem(w, http.StatusUnprocessableEntity, "invalid code")
	case errors.Is(err, auth.ErrMFAAlreadyEnabled):
		writeProblem(w, http.StatusConflict, "MFA is already enabled")
	case errors.Is(err, auth.ErrMFANotEnabled):
		writeProblem(w, http.StatusConflict, "MFA is not enabled")
	case errors.Is(err, auth.ErrNoPendingEnrolment):
		writeProblem(w, http.StatusConflict, "start TOTP enrolment first")
	case errors.Is(err, auth.ErrMFARequired):
		writeProblem(w, http.StatusConflict, "MFA is required by one of your roles")
	case errors.Is(err, auth.ErrLocalAccountsOnly):
		writeProblem(w, http.StatusConflict, "TOTP is for local and directory accounts; use your identity provider's MFA")
	case errors.Is(err, auth.ErrDirectoryUnavailable):
		writeProblem(w, http.StatusServiceUnavailable, "the sign-in directory is unavailable; try again shortly")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

type passwordConfirmRequest struct {
	Password string `json:"password"`
}

// POST /api/v1/auth/mfa/totp  {password} -> {secret, otpauth_url}
func (h *authHandlers) beginTOTP(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	var in passwordConfirmRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	e, err := h.auth.BeginTOTP(r.Context(), sess.UserID, in.Password)
	if err != nil {
		h.writeMFAError(w, err, "begin TOTP")
		return
	}
	writeJSON(w, http.StatusOK, totpEnrolmentJSON{Secret: e.Secret, OtpauthURL: e.URL})
}

type totpCodeRequest struct {
	Code string `json:"code"`
}

// POST /api/v1/auth/mfa/totp/confirm  {code} -> {recovery_codes}
func (h *authHandlers) confirmTOTP(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	var in totpCodeRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	codes, err := h.auth.ConfirmTOTP(r.Context(), sess.UserID, in.Code)
	if err != nil {
		h.writeMFAError(w, err, "confirm TOTP")
		return
	}
	h.log.Info("TOTP enabled", "user_id", sess.UserID)
	writeJSON(w, http.StatusOK, recoveryCodesJSON{RecoveryCodes: codes})
}

type disableTOTPRequest struct {
	Code string `json:"code"`
}

// POST /api/v1/auth/mfa/totp/disable  {code}
func (h *authHandlers) disableTOTP(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	var in disableTOTPRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.auth.DisableTOTP(r.Context(), sess.UserID, in.Code); err != nil {
		h.writeMFAError(w, err, "disable TOTP")
		return
	}
	h.log.Info("TOTP disabled", "user_id", sess.UserID)
	w.WriteHeader(http.StatusNoContent)
}

type recoveryCodesRequest struct {
	Code string `json:"code"`
}

// POST /api/v1/auth/mfa/recovery-codes  {code} -> {recovery_codes}
func (h *authHandlers) regenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	var in recoveryCodesRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	codes, err := h.auth.RegenerateRecoveryCodes(r.Context(), sess.UserID, in.Code)
	if err != nil {
		h.writeMFAError(w, err, "regenerate recovery codes")
		return
	}
	writeJSON(w, http.StatusOK, recoveryCodesJSON{RecoveryCodes: codes})
}
