// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tokens"
)

// Principal is who a request acts for: a signed-in session or an API
// token. Token is nil for sessions.
type Principal struct {
	UserID   uuid.UUID
	Username string
	Token    *tokens.Principal
}

// limit narrows perms to what the request's token allows. Sessions are
// unlimited.
func (p Principal) limit(perms rbac.Set) rbac.Set {
	if p.Token == nil {
		return perms
	}
	return perms.Intersect(p.Token.Allowed)
}

type principalKey struct{}

// PrincipalFrom returns the request's principal, if it has one.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

func withPrincipal(r *http.Request, p Principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
}

// UserFromPrincipal is the UserFunc for Authz.
func UserFromPrincipal(r *http.Request) (uuid.UUID, bool) {
	p, ok := PrincipalFrom(r.Context())
	return p.UserID, ok
}

// requirePrincipal is requireSession for routes open to API tokens.
func requirePrincipal(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		writeProblem(w, http.StatusUnauthorized, "")
	}
	return p, ok
}

// globalPerms resolves the caller's instance-wide permissions, narrowed
// by their token.
func globalPerms(r *http.Request, res PermissionResolver) (rbac.Set, error) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		return rbac.Set{}, nil
	}
	perms, err := res.GlobalPermissionsFor(r.Context(), p.UserID)
	if err != nil {
		return rbac.Set{}, err
	}
	return p.limit(perms), nil
}

// TokenAuth authenticates "Authorization: Bearer lnt_…" requests. It
// runs before Sessions: a request with a bearer token is judged on the
// token alone (its cookie is ignored) and needs no CSRF token, since
// browsers never attach it on their own.
type TokenAuth struct {
	Tokens *tokens.Service
	Log    *slog.Logger
}

// tokenAllowed: tokens work on the API, except for signing in, the
// account itself (password, MFA) and managing tokens: a token can't mint
// tokens or lock its owner out.
func tokenAllowed(path string) bool {
	return strings.HasPrefix(path, "/api/v1/") &&
		!strings.HasPrefix(path, "/api/v1/auth/") &&
		!strings.HasPrefix(path, "/api/v1/setup") &&
		path != "/api/v1/tokens" && !strings.HasPrefix(path, "/api/v1/tokens/")
}

// Middleware: see TokenAuth.
func (t *TokenAuth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		// Alert webhooks are authenticated by the token in their URL;
		// monitoring tools may add their own Authorization, which isn't
		// ours to judge (ADR 26).
		// So is /metrics, by its own scrape token (ADR 27).
		if h == "" || strings.HasPrefix(r.URL.Path, "/api/v1/alerts/") || r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		scheme, secret, _ := strings.Cut(h, " ")
		if !strings.EqualFold(scheme, "Bearer") || secret == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="linnet"`)
			writeProblem(w, http.StatusUnauthorized, "use Authorization: Bearer <token>")
			return
		}
		if !tokenAllowed(r.URL.Path) {
			writeProblem(w, http.StatusForbidden, "not available with an API token; sign in instead")
			return
		}
		tp, err := t.Tokens.Authenticate(r.Context(), strings.TrimSpace(secret), clientMeta(r).IP)
		if errors.Is(err, tokens.ErrInvalid) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="linnet", error="invalid_token"`)
			writeProblem(w, http.StatusUnauthorized, "invalid or expired API token")
			return
		}
		if err != nil {
			t.Log.Error("authenticate API token", "err", err)
			writeProblem(w, http.StatusInternalServerError, "")
			return
		}
		next.ServeHTTP(w, withPrincipal(r, Principal{UserID: tp.UserID, Username: tp.Username, Token: &tp}))
	})
}
