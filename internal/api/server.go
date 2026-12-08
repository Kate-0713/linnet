// Package api wires Linnet's HTTP surface: health probes now, and the
// /api/v1 REST API and embedded SPA as they land.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/auth"
)

// Pinger reports whether a dependency (Postgres) is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the dependencies the HTTP layer needs.
type Deps struct {
	DB   Pinger
	Auth *auth.Service
	// SecureCookies follows the scheme of LINNET_BASE_URL.
	SecureCookies bool
	Log           *slog.Logger
}

// NewHandler returns the root handler.
//
// Layers, outermost first: security headers; cross-origin protection
// (rejects unsafe cross-site browser requests by Sec-Fetch-Site/Origin);
// session loading plus the per-session CSRF token check.
func NewHandler(d Deps) http.Handler {
	sessions := &Sessions{Auth: d.Auth, Secure: d.SecureCookies, Log: d.Log}
	ah := &authHandlers{auth: d.Auth, sessions: sessions, log: d.Log}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.Handle("GET /readyz", readyz(d.DB, d.Log))

	mux.HandleFunc("GET /api/v1/setup", ah.setupStatus)
	mux.HandleFunc("POST /api/v1/setup", ah.setup)
	mux.HandleFunc("GET /api/v1/auth/session", ah.session)
	mux.HandleFunc("POST /api/v1/auth/login", ah.login)
	mux.HandleFunc("POST /api/v1/auth/login/mfa", ah.loginMFA)
	mux.HandleFunc("POST /api/v1/auth/logout", ah.logout)
	mux.HandleFunc("POST /api/v1/auth/mfa/totp", ah.beginTOTP)
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/confirm", ah.confirmTOTP)
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/disable", ah.disableTOTP)
	mux.HandleFunc("POST /api/v1/auth/mfa/recovery-codes", ah.regenerateRecoveryCodes)

	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusForbidden, "cross-origin request rejected")
	}))
	return securityHeaders(cop.Handler(sessions.Middleware(mux)))
}

// NewServer returns an http.Server with conservative timeouts so slow or
// idle clients cannot pin connections open indefinitely.
func NewServer(addr string, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// securityHeaders sets headers that are correct for every response. The CSP
// for the SPA will be set where the SPA is served.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// healthz is the liveness probe: the process is up and serving.
func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok\n"))
}

// readyz is the readiness probe: the database is reachable. Error details go
// to the log, never to the (unauthenticated) caller.
func readyz(db Pinger, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			log.Warn("readiness check failed", "err", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("database unavailable\n"))
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
}
