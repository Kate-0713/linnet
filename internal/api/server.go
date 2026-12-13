// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api wires Linnet's HTTP surface: health probes now, and the
// /api/v1 REST API and embedded SPA as they land.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/idempotency"
	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/sso"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/tokens"
)

// Pinger reports whether a dependency (the database) is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the dependencies the HTTP layer needs.
type Deps struct {
	DB          Pinger
	Auth        *auth.Service
	RBAC        *rbac.Store
	Accounts    *accounts.Service
	Tickets     *tickets.Service
	Departments *departments.Service
	Settings    *settings.Service
	Recurring   *recurring.Service
	SSO         *sso.Service
	SLA         *sla.Service
	Notify      *notify.Service
	Tokens      *tokens.Service
	Idempotency *idempotency.Service
	// Web serves the UI at every non-API path. Nil: API only.
	Web http.Handler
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
	ah := &authHandlers{auth: d.Auth, rbac: d.RBAC, sessions: sessions, log: d.Log}
	oh := &oidcHandlers{auth: d.Auth, sso: d.SSO, sessions: sessions, log: d.Log}
	uh := &usersHandlers{acc: d.Accounts, rbac: d.RBAC, log: d.Log}
	authz := &Authz{Resolver: d.RBAC, User: UserFromPrincipal, Log: d.Log}
	admin := func(h http.HandlerFunc) http.Handler { return authz.Global(rbac.SystemAdmin, h) }
	th := &ticketsHandlers{svc: d.Tickets, rbac: d.RBAC, log: d.Log}
	dh := &departmentsHandlers{svc: d.Departments, rbac: d.RBAC, sla: d.SLA, log: d.Log}
	ph := &providersHandlers{svc: d.SSO, log: d.Log}
	rech := &recurringHandlers{svc: d.Recurring, log: d.Log}
	calh := &calendarsHandlers{svc: d.SLA, log: d.Log, now: time.Now}
	slah := &slaHandlers{svc: d.SLA, log: d.Log}
	whh := &webhooksHandlers{svc: d.Notify, log: d.Log}
	emh := &emailHandlers{svc: d.Notify, log: d.Log}
	tkh := &tokensHandlers{svc: d.Tokens, log: d.Log}
	// Department routes: Authz resolves the caller's permissions in {dept}
	// and requires the minimum for the route; the service makes the finer
	// checks (own versus any ticket, notes, assignment).
	dept := func(p rbac.Permission, h http.HandlerFunc) http.Handler { return authz.Department(p, h) }

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.Handle("GET /readyz", readyz(d.DB, d.Log))

	mux.HandleFunc("GET /api/v1/setup", ah.setupStatus)
	mux.HandleFunc("POST /api/v1/setup", ah.setup)
	mux.HandleFunc("GET /api/v1/auth/session", ah.session)
	mux.HandleFunc("POST /api/v1/auth/login", ah.login)
	mux.HandleFunc("POST /api/v1/auth/login/mfa", ah.loginMFA)
	mux.HandleFunc("POST /api/v1/auth/logout", ah.logout)
	mux.HandleFunc("PATCH /api/v1/auth/preferences", ah.setPreferences)
	mux.HandleFunc("GET /api/v1/auth/oidc/providers", oh.providers)
	mux.HandleFunc("GET /api/v1/auth/oidc/{id}/start", oh.start)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", oh.callback)
	mux.HandleFunc("POST /api/v1/auth/mfa/totp", ah.beginTOTP)
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/confirm", ah.confirmTOTP)
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/disable", ah.disableTOTP)
	mux.HandleFunc("POST /api/v1/auth/mfa/recovery-codes", ah.regenerateRecoveryCodes)
	mux.HandleFunc("POST /api/v1/auth/links/inspect", uh.inspectLink)
	mux.HandleFunc("POST /api/v1/auth/links/redeem", uh.redeemLink)

	// API tokens: your own, from a signed-in session only (a token can't
	// make tokens). System admins can see and revoke anyone's.
	mux.HandleFunc("GET /api/v1/tokens", tkh.list)
	mux.HandleFunc("POST /api/v1/tokens", tkh.create)
	mux.HandleFunc("DELETE /api/v1/tokens/{id}", tkh.revoke)
	mux.Handle("GET /api/v1/users/{id}/tokens", admin(tkh.listUser))
	mux.Handle("DELETE /api/v1/users/{id}/tokens/{token}", admin(tkh.revokeUser))

	// Business calendars: instance-wide, run by system admins; anyone
	// signed in may list them (department admins pick one).
	mux.HandleFunc("GET /api/v1/calendars", calh.list)
	mux.HandleFunc("GET /api/v1/calendars/regions", calh.regions)
	mux.Handle("POST /api/v1/calendars", admin(calh.create))
	mux.Handle("PATCH /api/v1/calendars/{id}", admin(calh.update))
	mux.Handle("DELETE /api/v1/calendars/{id}", admin(calh.remove))

	// Departments. Creating, archiving and renaming are for system admins;
	// department admins run members, categories, tags, mappings and settings.
	mux.HandleFunc("GET /api/v1/departments", dh.list)
	mux.Handle("POST /api/v1/departments", admin(dh.create))
	mux.Handle("GET /api/v1/departments/{dept}", authz.DepartmentAny(http.HandlerFunc(dh.get)))
	mux.Handle("PATCH /api/v1/departments/{dept}", dept(rbac.DeptAdmin, dh.update))
	mux.Handle("POST /api/v1/departments/{dept}/archive", admin(dh.setArchived(true)))
	mux.Handle("POST /api/v1/departments/{dept}/restore", admin(dh.setArchived(false)))
	mux.Handle("GET /api/v1/departments/{dept}/members", dept(rbac.DeptAdmin, dh.members))
	mux.Handle("POST /api/v1/departments/{dept}/members", dept(rbac.DeptAdmin, dh.addMember))
	mux.Handle("PUT /api/v1/departments/{dept}/members/{user}", dept(rbac.DeptAdmin, dh.setMemberRole))
	mux.Handle("DELETE /api/v1/departments/{dept}/members/{user}", dept(rbac.DeptAdmin, dh.removeMember))
	mux.Handle("GET /api/v1/departments/{dept}/people", authz.DepartmentAny(http.HandlerFunc(dh.people)))
	mux.Handle("GET /api/v1/departments/{dept}/categories", authz.DepartmentAny(http.HandlerFunc(dh.categories)))
	mux.Handle("POST /api/v1/departments/{dept}/categories", dept(rbac.DeptAdmin, dh.createCategory))
	mux.Handle("PATCH /api/v1/departments/{dept}/categories/{id}", dept(rbac.DeptAdmin, dh.updateCategory))
	// Tags are staff-only (internal), so even listing them needs
	// ticket.read_internal.
	mux.Handle("GET /api/v1/departments/{dept}/tags", dept(rbac.TicketReadInternal, dh.tags))
	mux.Handle("POST /api/v1/departments/{dept}/tags", dept(rbac.DeptAdmin, dh.createTag))
	mux.Handle("PATCH /api/v1/departments/{dept}/tags/{id}", dept(rbac.DeptAdmin, dh.updateTag))
	// SLA policies: department admins (conditions can name tags, which
	// are staff-only, so the list isn't for everyone).
	mux.Handle("GET /api/v1/departments/{dept}/sla-policies", dept(rbac.DeptAdmin, slah.list))
	mux.Handle("POST /api/v1/departments/{dept}/sla-policies", dept(rbac.DeptAdmin, slah.create))
	mux.Handle("PUT /api/v1/departments/{dept}/sla-policies/order", dept(rbac.DeptAdmin, slah.reorder))
	mux.Handle("PATCH /api/v1/departments/{dept}/sla-policies/{id}", dept(rbac.DeptAdmin, slah.update))
	mux.Handle("DELETE /api/v1/departments/{dept}/sla-policies/{id}", dept(rbac.DeptAdmin, slah.remove))
	// Webhooks: department admins (ADR 17).
	mux.Handle("GET /api/v1/departments/{dept}/webhooks", dept(rbac.DeptAdmin, whh.list))
	mux.Handle("POST /api/v1/departments/{dept}/webhooks", dept(rbac.DeptAdmin, whh.create))
	mux.Handle("PATCH /api/v1/departments/{dept}/webhooks/{id}", dept(rbac.DeptAdmin, whh.update))
	mux.Handle("DELETE /api/v1/departments/{dept}/webhooks/{id}", dept(rbac.DeptAdmin, whh.remove))
	mux.Handle("POST /api/v1/departments/{dept}/webhooks/{id}/rotate-secret", dept(rbac.DeptAdmin, whh.rotate))
	mux.Handle("POST /api/v1/departments/{dept}/webhooks/{id}/test", dept(rbac.DeptAdmin, whh.test))
	mux.Handle("GET /api/v1/departments/{dept}/webhooks/{id}/deliveries", dept(rbac.DeptAdmin, whh.deliveries))
	// Requester email: on/off and From per department (ADR 19).
	mux.Handle("GET /api/v1/departments/{dept}/email", dept(rbac.DeptAdmin, emh.getDept))
	mux.Handle("PATCH /api/v1/departments/{dept}/email", dept(rbac.DeptAdmin, emh.updateDept))
	mux.Handle("POST /api/v1/departments/{dept}/email/test", dept(rbac.DeptAdmin, emh.testDept))
	mux.Handle("GET /api/v1/departments/{dept}/group-mappings", dept(rbac.DeptAdmin, dh.mappings))
	mux.Handle("POST /api/v1/departments/{dept}/group-mappings", dept(rbac.DeptAdmin, dh.createMapping))
	mux.Handle("GET /api/v1/departments/{dept}/group-mappings/providers", dept(rbac.DeptAdmin, dh.mappingProviders))
	mux.Handle("PUT /api/v1/departments/{dept}/group-mappings/order", dept(rbac.DeptAdmin, dh.reorderMappings))
	mux.Handle("PUT /api/v1/departments/{dept}/group-mappings/{id}", dept(rbac.DeptAdmin, dh.updateMapping))
	mux.Handle("DELETE /api/v1/departments/{dept}/group-mappings/{id}", dept(rbac.DeptAdmin, dh.deleteMapping))
	sh := &settingsHandlers{svc: d.Settings, log: d.Log}
	mux.HandleFunc("GET /api/v1/settings", sh.get)
	mux.Handle("PATCH /api/v1/settings", admin(sh.update))
	// Not in GET /settings: it describes the internal network.
	mux.Handle("GET /api/v1/settings/private-destinations", admin(sh.privateDestinations))
	mux.Handle("PUT /api/v1/settings/private-destinations", admin(sh.setPrivateDestinations))
	// The SMTP server: system admins only, and the password never leaves.
	mux.Handle("GET /api/v1/settings/email", admin(emh.get))
	mux.Handle("PATCH /api/v1/settings/email", admin(emh.update))
	mux.Handle("POST /api/v1/settings/email/test", admin(emh.test))

	// Identity providers.
	mux.Handle("GET /api/v1/auth-providers", admin(ph.list))
	mux.Handle("POST /api/v1/auth-providers", admin(ph.create))
	mux.Handle("GET /api/v1/auth-providers/{id}", admin(ph.get))
	mux.Handle("PATCH /api/v1/auth-providers/{id}", admin(ph.update))
	mux.Handle("DELETE /api/v1/auth-providers/{id}", admin(ph.delete))
	mux.Handle("POST /api/v1/auth-providers/{id}/test", admin(ph.test))

	rh := &rolesHandlers{rbac: d.RBAC, log: d.Log}
	mux.HandleFunc("GET /api/v1/roles", rh.list)
	mux.Handle("GET /api/v1/permissions", admin(rh.permissions))
	mux.Handle("POST /api/v1/roles", admin(rh.create))
	mux.Handle("PATCH /api/v1/roles/{id}", admin(rh.update))
	mux.Handle("DELETE /api/v1/roles/{id}", admin(rh.delete))
	mux.Handle("PUT /api/v1/users/{id}/global-roles/{role}", admin(rh.setGlobalRole(true)))
	mux.Handle("DELETE /api/v1/users/{id}/global-roles/{role}", admin(rh.setGlobalRole(false)))

	// Tickets.
	mux.Handle("POST /api/v1/departments/{dept}/tickets", dept(rbac.TicketCreate, th.create))
	mux.Handle("GET /api/v1/departments/{dept}/tickets", dept(rbac.TicketReadOwn, th.list))
	mux.Handle("GET /api/v1/departments/{dept}/tickets/{number}", dept(rbac.TicketReadOwn, th.get))
	mux.Handle("PATCH /api/v1/departments/{dept}/tickets/{number}", dept(rbac.TicketReadOwn, th.update))
	mux.Handle("GET /api/v1/departments/{dept}/tickets/{number}/messages", dept(rbac.TicketReadOwn, th.messages))
	mux.Handle("POST /api/v1/departments/{dept}/tickets/{number}/messages", dept(rbac.TicketReadOwn, th.addMessage))
	mux.Handle("GET /api/v1/departments/{dept}/tickets/{number}/attachments/{id}", dept(rbac.TicketReadOwn, th.attachment))

	// Templates and recurring schedules: recurring.manage (Department admin).
	rm := func(h http.HandlerFunc) http.Handler { return dept(rbac.RecurringManage, h) }
	mux.Handle("GET /api/v1/departments/{dept}/templates", rm(rech.templates))
	mux.Handle("POST /api/v1/departments/{dept}/templates", rm(rech.createTemplate))
	mux.Handle("GET /api/v1/departments/{dept}/templates/{id}", rm(rech.template))
	mux.Handle("PATCH /api/v1/departments/{dept}/templates/{id}", rm(rech.updateTemplate))
	mux.Handle("DELETE /api/v1/departments/{dept}/templates/{id}", rm(rech.deleteTemplate))
	mux.Handle("GET /api/v1/departments/{dept}/schedules", rm(rech.schedules))
	mux.Handle("POST /api/v1/departments/{dept}/schedules", rm(rech.createSchedule))
	mux.Handle("POST /api/v1/departments/{dept}/schedules/preview", rm(rech.preview))
	mux.Handle("GET /api/v1/departments/{dept}/schedules/{id}", rm(rech.schedule))
	mux.Handle("PATCH /api/v1/departments/{dept}/schedules/{id}", rm(rech.updateSchedule))
	mux.Handle("DELETE /api/v1/departments/{dept}/schedules/{id}", rm(rech.deleteSchedule))
	mux.Handle("GET /api/v1/departments/{dept}/tickets/{number}/events", dept(rbac.TicketReadOwn, th.events))
	mux.Handle("GET /api/v1/departments/{dept}/views", dept(rbac.TicketReadOwn, th.views))
	mux.Handle("POST /api/v1/departments/{dept}/views", dept(rbac.TicketReadOwn, th.createView))
	mux.Handle("PATCH /api/v1/departments/{dept}/views/{id}", dept(rbac.TicketReadOwn, th.updateView))
	mux.Handle("DELETE /api/v1/departments/{dept}/views/{id}", dept(rbac.TicketReadOwn, th.deleteView))

	// User management: system admins only.
	mux.Handle("GET /api/v1/users", admin(uh.list))
	mux.Handle("POST /api/v1/users", admin(uh.invite))
	mux.Handle("GET /api/v1/users/{id}", admin(uh.get))
	mux.Handle("POST /api/v1/users/{id}/invite", admin(uh.linkAction(func(s *accounts.Service, r *http.Request, id uuid.UUID) (accounts.Link, error) {
		return s.ReissueInvite(r.Context(), actorFrom(r), id)
	}, "reissue invite")))
	mux.Handle("POST /api/v1/users/{id}/password-reset", admin(uh.linkAction(func(s *accounts.Service, r *http.Request, id uuid.UUID) (accounts.Link, error) {
		return s.IssuePasswordReset(r.Context(), actorFrom(r), id)
	}, "issue password reset")))
	mux.Handle("POST /api/v1/users/{id}/mfa-reset", admin(uh.action(func(s *accounts.Service, r *http.Request, id uuid.UUID) error {
		return s.ResetMFA(r.Context(), actorFrom(r), id)
	}, "reset MFA")))
	mux.Handle("POST /api/v1/users/{id}/deactivate", admin(uh.action(func(s *accounts.Service, r *http.Request, id uuid.UUID) error {
		return s.Deactivate(r.Context(), actorFrom(r), id)
	}, "deactivate user")))
	mux.Handle("POST /api/v1/users/{id}/activate", admin(uh.action(func(s *accounts.Service, r *http.Request, id uuid.UUID) error {
		return s.Activate(r.Context(), actorFrom(r), id)
	}, "activate user")))

	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusForbidden, "cross-origin request rejected")
	}))
	// Unknown API paths are a JSON 404, never the UI's page.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusNotFound, "")
	})
	tokenAuth := &TokenAuth{Tokens: d.Tokens, Log: d.Log}
	var inner http.Handler = mux
	if d.Idempotency != nil {
		inner = (&Idempotency{Keys: d.Idempotency, Log: d.Log}).Middleware(mux)
	}
	api := securityHeaders(cop.Handler(tokenAuth.Middleware(sessions.Middleware(inner))))
	if d.Web == nil {
		return api
	}
	// The UI's files need no session, CSRF check or database: keep them
	// out of that stack.
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.Handle("/healthz", api)
	root.Handle("/readyz", api)
	root.Handle("/", d.Web)
	return root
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
