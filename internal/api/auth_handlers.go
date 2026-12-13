// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

type authHandlers struct {
	auth     *auth.Service
	rbac     *rbac.Store
	sessions *Sessions
	log      *slog.Logger
}

type userJSON struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name"`
}

type sessionJSON struct {
	User                 userJSON  `json:"user"`
	CSRFToken            string    `json:"csrf_token"`
	ExpiresAt            time.Time `json:"expires_at"`
	MFAEnabled           bool      `json:"mfa_enabled"`
	MFAEnrolmentRequired bool      `json:"mfa_enrolment_required"`
	Preferences          prefsJSON `json:"preferences"`
}

type prefsJSON struct {
	Theme string `json:"theme"`
	Mode  string `json:"mode"`
}

func toSessionJSON(s auth.Session) sessionJSON {
	return sessionJSON{
		User:                 userJSON{ID: s.UserID.String(), Username: s.Username, Email: s.Email, DisplayName: s.DisplayName},
		CSRFToken:            s.CSRFToken,
		ExpiresAt:            s.ExpiresAt.UTC(),
		MFAEnabled:           s.MFAEnabled,
		MFAEnrolmentRequired: s.MFAEnrolmentRequired,
		Preferences:          prefsJSON{Theme: s.Preferences.Theme, Mode: s.Preferences.Mode},
	}
}

// challengeJSON is the login response for users with MFA: no cookie yet.
type challengeJSON struct {
	MFARequired bool      `json:"mfa_required"`
	MFAToken    string    `json:"mfa_token"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// GET /api/v1/auth/session
func (h *authHandlers) session(w http.ResponseWriter, r *http.Request) {
	sess, ok := SessionFrom(r.Context())
	if !ok {
		writeProblem(w, http.StatusUnauthorized, "")
		return
	}
	// What the UI may offer everywhere (admin pages); per-department
	// permissions come with each department.
	perms, err := h.rbac.GlobalPermissionsFor(r.Context(), sess.UserID)
	if err != nil {
		h.log.Error("session permissions", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	global := []string{}
	for _, p := range perms.List() {
		global = append(global, string(p))
	}
	out := sessionWithPermissionsJSON{toSessionJSON(sess), global}
	writeJSON(w, http.StatusOK, out)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// POST /api/v1/auth/login
func (h *authHandlers) login(w http.ResponseWriter, r *http.Request) {
	var in loginRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	res, err := h.auth.Login(r.Context(), in.Username, in.Password, clientMeta(r))
	if h.writeSignInError(w, err) {
		return
	}
	if err != nil {
		h.log.Error("login", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	if res.Challenge != nil {
		writeJSON(w, http.StatusOK, challengeJSON{MFARequired: true, MFAToken: res.Challenge.Token, ExpiresAt: res.Challenge.ExpiresAt.UTC()})
		return
	}
	h.startSession(w, r, *res.Session)
}

// writeSignInError answers the sign-in failures people should see. The
// SSO-specific ones are only reachable with correct credentials, so they
// tell an attacker nothing a password guess didn't.
func (h *authHandlers) writeSignInError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrProviderDisabled):
		writeProblem(w, http.StatusUnauthorized, "invalid username or password")
	case errors.Is(err, auth.ErrNoAccess), errors.Is(err, auth.ErrUsernameTaken), errors.Is(err, auth.ErrBadExternalUsername):
		writeProblem(w, http.StatusForbidden, strings.TrimPrefix(err.Error(), "auth: "))
	case errors.Is(err, auth.ErrDirectoryUnavailable):
		writeProblem(w, http.StatusServiceUnavailable, "the sign-in directory is unavailable; try again shortly")
	default:
		return false
	}
	return true
}

type preferencesRequest struct {
	Theme *string `json:"theme"`
	Mode  *string `json:"mode"`
}

// PATCH /api/v1/auth/preferences  {theme?, mode?} → {theme, mode}
//
// The signed-in user's own appearance settings. Under /auth/ so a session
// that must still enrol in MFA can use it too.
func (h *authHandlers) setPreferences(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	var in preferencesRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p, err := h.auth.SetPreferences(r.Context(), sess.UserID, sess.Preferences, auth.PreferencesPatch{Theme: in.Theme, Mode: in.Mode})
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case err != nil:
		h.log.Error("set preferences", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	default:
		writeJSON(w, http.StatusOK, prefsJSON{Theme: p.Theme, Mode: p.Mode})
	}
}

// startSession replaces any existing session with sess and returns it.
func (h *authHandlers) startSession(w http.ResponseWriter, r *http.Request, sess auth.Session) {
	if old, err := r.Cookie(h.sessions.cookieName()); err == nil {
		if err := h.auth.Logout(r.Context(), old.Value); err != nil {
			h.log.Warn("end previous session", "err", err)
		}
	}
	h.sessions.setCookie(w, sess)
	writeJSON(w, http.StatusOK, toSessionJSON(sess))
}

type loginMFARequest struct {
	MFAToken string `json:"mfa_token"`
	Code     string `json:"code"`
}

// POST /api/v1/auth/login/mfa
func (h *authHandlers) loginMFA(w http.ResponseWriter, r *http.Request) {
	var in loginMFARequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	sess, err := h.auth.CompleteMFA(r.Context(), in.MFAToken, in.Code, clientMeta(r))
	switch {
	case errors.Is(err, auth.ErrInvalidCode):
		writeProblem(w, http.StatusUnauthorized, "invalid code")
	case errors.Is(err, auth.ErrChallengeInvalid):
		writeProblem(w, http.StatusUnauthorized, "login expired, sign in again")
	case err != nil:
		h.log.Error("complete MFA", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	default:
		h.startSession(w, r, sess)
	}
}

// POST /api/v1/auth/logout
func (h *authHandlers) logout(w http.ResponseWriter, r *http.Request) {
	if _, ok := SessionFrom(r.Context()); ok {
		c, _ := r.Cookie(h.sessions.cookieName())
		if err := h.auth.Logout(r.Context(), c.Value); err != nil {
			h.log.Error("logout", "err", err)
			writeProblem(w, http.StatusInternalServerError, "")
			return
		}
	}
	h.sessions.clearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/v1/setup
func (h *authHandlers) setupStatus(w http.ResponseWriter, r *http.Request) {
	needed, err := h.auth.SetupNeeded(r.Context())
	if err != nil {
		h.log.Error("setup status", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, setupStatusJSON{Needed: needed})
}

type setupRequest struct {
	SetupToken  string `json:"setup_token"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
	Department  struct {
		Name         string `json:"name"`
		Slug         string `json:"slug"`
		TicketPrefix string `json:"ticket_prefix"`
	} `json:"department"`
}

// POST /api/v1/setup
func (h *authHandlers) setup(w http.ResponseWriter, r *http.Request) {
	var in setupRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	sess, err := h.auth.Setup(r.Context(), auth.SetupInput{
		SetupToken:  in.SetupToken,
		Username:    in.Username,
		Email:       in.Email,
		DisplayName: in.DisplayName,
		Password:    in.Password,
		Department: auth.DepartmentInput{
			Name: in.Department.Name, Slug: in.Department.Slug, TicketPrefix: in.Department.TicketPrefix,
		},
	}, clientMeta(r))
	var fe validate.FieldErrors
	switch {
	case errors.Is(err, auth.ErrBadSetupToken):
		writeProblem(w, http.StatusForbidden, "invalid setup token (it is printed in the server log)")
	case errors.Is(err, auth.ErrSetupDone):
		writeProblem(w, http.StatusConflict, "setup has already been completed")
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case err != nil:
		h.log.Error("setup", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	default:
		h.log.Info("setup completed", "user_id", sess.UserID)
		h.sessions.setCookie(w, sess)
		writeJSON(w, http.StatusCreated, toSessionJSON(sess))
	}
}
