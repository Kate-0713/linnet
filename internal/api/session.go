// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/auth"
)

// CSRFHeader carries the session's CSRF token on unsafe requests.
const CSRFHeader = "X-CSRF-Token"

// Sessions loads cookie sessions and enforces CSRF.
type Sessions struct {
	Auth *auth.Service
	// Secure is true when LINNET_BASE_URL is https. It adds the Secure flag
	// and the __Host- cookie prefix, which pins the cookie to this exact
	// host and path.
	Secure bool
	Log    *slog.Logger
}

func (s *Sessions) cookieName() string {
	if s.Secure {
		return "__Host-linnet_session"
	}
	return "linnet_session"
}

type sessionKey struct{}

// SessionFrom returns the session for the request, if it has one.
func SessionFrom(ctx context.Context) (auth.Session, bool) {
	sess, ok := ctx.Value(sessionKey{}).(auth.Session)
	return sess, ok
}

// UserFromSession is the UserFunc for Authz.
func UserFromSession(r *http.Request) (uuid.UUID, bool) {
	sess, ok := SessionFrom(r.Context())
	return sess.UserID, ok
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// Middleware resolves the session cookie, if any, and requires the CSRF
// token on unsafe requests made with it. Requests without a session pass
// through; handlers that need one reject them.
func (s *Sessions) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := PrincipalFrom(r.Context()); ok && p.Token != nil {
			next.ServeHTTP(w, r) // an API token request: the cookie doesn't count
			return
		}
		c, err := r.Cookie(s.cookieName())
		if err != nil || c.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		sess, err := s.Auth.Authenticate(r.Context(), c.Value)
		if errors.Is(err, auth.ErrNoSession) {
			s.clearCookie(w)
			next.ServeHTTP(w, r)
			return
		}
		if err != nil {
			s.Log.Error("authenticate session", "err", err)
			writeProblem(w, http.StatusInternalServerError, "")
			return
		}
		if !safeMethod(r.Method) {
			got := r.Header.Get(CSRFHeader)
			if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) != 1 {
				writeProblem(w, http.StatusForbidden, "missing or invalid CSRF token")
				return
			}
		}
		if sess.MFAEnrolmentRequired && !mfaEnrolmentAllowed(r.URL.Path) {
			writeProblem(w, http.StatusForbidden, "MFA enrolment required: set up an authenticator app first")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess))
		next.ServeHTTP(w, withPrincipal(r, Principal{UserID: sess.UserID, Username: sess.Username}))
	})
}

// mfaEnrolmentAllowed lists what a session that must enrol in MFA can
// reach: the auth endpoints (session, logout, enrolment) and anything
// outside the API (the SPA's static files). Fail closed for the rest.
func mfaEnrolmentAllowed(path string) bool {
	return strings.HasPrefix(path, "/api/v1/auth/") || !strings.HasPrefix(path, "/api/")
}

func (s *Sessions) setCookie(w http.ResponseWriter, sess auth.Session) {
	// Secure follows the base URL scheme: it must be off for plain-http
	// development, and HttpOnly and SameSite are always set.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: see above
		Name:     s.cookieName(),
		Value:    sess.Token,
		Path:     "/",
		Expires:  sess.ExpiresAt,
		HttpOnly: true,
		Secure:   s.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Sessions) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: as in setCookie
		Name:     s.cookieName(),
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// clientMeta describes the client for the session record. RemoteAddr is the
// direct peer; behind a reverse proxy that is the proxy until trusted-proxy
// handling lands. It is informational only.
func clientMeta(r *http.Request) auth.Meta {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	return auth.Meta{UserAgent: r.UserAgent(), IP: ip}
}
