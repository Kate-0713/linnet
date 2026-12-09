// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/sso"
)

// OIDC sign-in. These are browser navigations, not API calls: they answer
// with redirects. Failures go to /login?sso_error=<code> for the UI to
// explain; the codes are listed in signInErrorCode.
type oidcHandlers struct {
	auth     *auth.Service
	sso      *sso.Service
	sessions *Sessions
	log      *slog.Logger
}

const stateCookieAge = 600 // seconds; matches the sign-in lifetime

func (h *oidcHandlers) stateCookieName() string {
	if h.sessions.Secure {
		return "__Host-linnet_oidc_state"
	}
	return "linnet_oidc_state"
}

// The state cookie ties the callback to the browser that started the
// sign-in. Lax is enough: the provider's redirect back is a top-level GET.
func (h *oidcHandlers) setStateCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure follows the base URL, as for the session cookie
		Name: h.stateCookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: h.sessions.Secure, SameSite: http.SameSiteLaxMode,
	})
}

func signInFailed(w http.ResponseWriter, r *http.Request, code string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login?"+url.Values{"sso_error": {code}}.Encode(), http.StatusFound)
}

// GET /api/v1/auth/oidc/providers → {items: [{id, name}]}
//
// Public, for sign-in buttons.
func (h *oidcHandlers) providers(w http.ResponseWriter, r *http.Request) {
	opts, err := h.sso.SignInOptions(r.Context())
	if err != nil {
		h.log.Error("list sign-in options", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	items := make([]map[string]string, len(opts))
	for i, o := range opts {
		items[i] = map[string]string{"id": o.ID.String(), "name": o.Name}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GET /api/v1/auth/oidc/{id}/start?return_to=/path
func (h *oidcHandlers) start(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		signInFailed(w, r, "unavailable")
		return
	}
	redirect, state, err := h.sso.StartOIDC(r.Context(), id, r.URL.Query().Get("return_to"))
	switch {
	case errors.Is(err, sso.ErrNotFound):
		signInFailed(w, r, "unavailable")
		return
	case errors.Is(err, sso.ErrProviderFailed):
		signInFailed(w, r, "provider_error")
		return
	case err != nil:
		h.log.Error("start OIDC sign-in", "err", err)
		signInFailed(w, r, "error")
		return
	}
	h.setStateCookie(w, state, stateCookieAge)
	w.Header().Set("Cache-Control", "no-store")
	// The provider's authorization endpoint, from the discovery document of
	// an issuer the admin configured.
	http.Redirect(w, r, redirect, http.StatusFound) //nolint:gosec // G710: see above
}

// GET /api/v1/auth/oidc/callback?code=…&state=…
func (h *oidcHandlers) callback(w http.ResponseWriter, r *http.Request) {
	h.setStateCookie(w, "", -1) // single use, whatever happens
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		code := "provider_error"
		if e == "access_denied" {
			code = "denied"
		}
		signInFailed(w, r, code)
		return
	}
	var cookieState string
	if c, err := r.Cookie(h.stateCookieName()); err == nil {
		cookieState = c.Value
	}
	ext, returnTo, err := h.sso.FinishOIDC(r.Context(), q.Get("state"), cookieState, q.Get("code"))
	if err == nil {
		var res auth.LoginResult
		// The provider did MFA: no TOTP step, and roles that require MFA
		// are satisfied for this session.
		res, err = h.auth.SignIn(r.Context(), ext, clientMeta(r), true)
		if err == nil && res.Session != nil {
			if old, cerr := r.Cookie(h.sessions.cookieName()); cerr == nil {
				if lerr := h.auth.Logout(r.Context(), old.Value); lerr != nil {
					h.log.Warn("end previous session", "err", lerr)
				}
			}
			h.sessions.setCookie(w, *res.Session)
			w.Header().Set("Cache-Control", "no-store")
			// SafeReturnTo keeps this to a path on this site.
			http.Redirect(w, r, sso.SafeReturnTo(returnTo), http.StatusFound) //nolint:gosec // G710: see above
			return
		}
		if err == nil {
			err = errors.New("OIDC sign-in produced no session")
		}
	}
	code := signInErrorCode(err)
	if code == "error" {
		h.log.Error("OIDC sign-in", "err", err)
	}
	signInFailed(w, r, code)
}

// signInErrorCode names a failure for the sign-in page:
//
//	expired        took too long, used twice, or started in another browser
//	denied         cancelled at the provider, or the account is deactivated
//	provider_error the provider's response didn't verify, or it's unreachable
//	unavailable    the provider is disabled or gone
//	no_access      no group mapping lets this person in
//	username_taken a Linnet account has this username and linking is off
//	bad_username   the provider's username can't be a Linnet username
//	error          anything else (logged)
func signInErrorCode(err error) string {
	switch {
	case errors.Is(err, sso.ErrLoginExpired):
		return "expired"
	case errors.Is(err, sso.ErrProviderFailed):
		return "provider_error"
	case errors.Is(err, auth.ErrProviderDisabled), errors.Is(err, sso.ErrNotFound):
		return "unavailable"
	case errors.Is(err, auth.ErrNoAccess):
		return "no_access"
	case errors.Is(err, auth.ErrUsernameTaken):
		return "username_taken"
	case errors.Is(err, auth.ErrBadExternalUsername):
		return "bad_username"
	case errors.Is(err, auth.ErrInvalidCredentials):
		return "denied"
	}
	return "error"
}
