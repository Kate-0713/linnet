// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api wires Linnet's HTTP surface: health probes now, and the
// /api/v1 REST API and embedded SPA as they land.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/alerts"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/backupjob"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/idempotency"
	"github.com/kate-0713/linnet/internal/inbound"
	"github.com/kate-0713/linnet/internal/kb"
	"github.com/kate-0713/linnet/internal/metrics"
	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/openapi"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/release"
	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/sso"
	"github.com/kate-0713/linnet/internal/storage"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/tokens"
	"github.com/kate-0713/linnet/internal/update"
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
	KB          *kb.Service
	Changes     *changes.Service
	Departments *departments.Service
	Settings    *settings.Service
	Recurring   *recurring.Service
	SSO         *sso.Service
	SLA         *sla.Service
	Notify      *notify.Service
	Tokens      *tokens.Service
	Inbound     *inbound.Service
	Alerts      *alerts.Service
	Release     *release.Checker
	Updater     *update.Updater
	Backups     *backupjob.Service
	Storage     *storage.Service
	// Metrics, if set, counts requests and serves /metrics (ADR 27).
	Metrics        *metrics.Registry
	MetricsHandler http.Handler
	// Version is the release, for the OpenAPI document.
	Version     string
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
func routesFor(d Deps) (*router, *Sessions) {
	sessions := &Sessions{Auth: d.Auth, Secure: d.SecureCookies, Log: d.Log}
	ah := &authHandlers{auth: d.Auth, rbac: d.RBAC, sessions: sessions, log: d.Log}
	oh := &oidcHandlers{auth: d.Auth, sso: d.SSO, sessions: sessions, log: d.Log}
	uh := &usersHandlers{acc: d.Accounts, rbac: d.RBAC, log: d.Log}
	authz := &Authz{Resolver: d.RBAC, User: UserFromPrincipal, Log: d.Log}
	th := &ticketsHandlers{svc: d.Tickets, rbac: d.RBAC, log: d.Log}
	dh := &departmentsHandlers{svc: d.Departments, rbac: d.RBAC, sla: d.SLA, log: d.Log}
	ph := &providersHandlers{svc: d.SSO, log: d.Log}
	rech := &recurringHandlers{svc: d.Recurring, log: d.Log}
	calh := &calendarsHandlers{svc: d.SLA, log: d.Log, now: time.Now}
	slah := &slaHandlers{svc: d.SLA, log: d.Log}
	whh := &webhooksHandlers{svc: d.Notify, log: d.Log}
	emh := &emailHandlers{svc: d.Notify, log: d.Log}
	tkh := &tokensHandlers{svc: d.Tokens, log: d.Log}
	mbh := &mailboxHandlers{svc: d.Inbound, log: d.Log}
	alh := &alertsHandlers{svc: d.Alerts, log: d.Log}
	// Department routes: Authz resolves the caller's permissions in {dept}
	// and requires the minimum for the route; the service makes the finer
	// checks (own versus any ticket, notes, assignment).

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.Handle("GET /readyz", readyz(d.DB, d.Log))
	rt := &router{mux: mux, authz: authz}
	archived := q("archived", "true: include archived ones")

	// Sign-in, setup and the account.
	rt.public("GET /api/v1/setup", ah.setupStatus, op{Summary: "Whether first-run setup is needed", Resp: setupStatusJSON{}})
	rt.public("POST /api/v1/alerts/{token}", alh.receive, op{Summary: "Receive a monitoring alert", Description: "For Grafana, Uptime Kuma, Beszel or anything that can send the generic format below. The URL's token is the only credential: department admins make it with an alert source. Alerts with the same key update one ticket.", Body: genericAlertRequest{}, Resp: alertResultsJSON{}, Errors: []int{http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusTooManyRequests}})
	rt.public("POST /api/v1/setup", ah.setup, op{Summary: "Create the first admin and department", Description: "Needs the setup token from the server log. Signs the new admin in.", Body: setupRequest{}, Resp: sessionJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusForbidden, http.StatusConflict}})
	rt.public("GET /api/v1/auth/session", ah.session, op{Summary: "The current session", Resp: sessionWithPermissionsJSON{}, Errors: []int{http.StatusUnauthorized}})
	rt.public("POST /api/v1/auth/login", ah.login, op{Summary: "Sign in with a user name and password", Description: "Answers the session, or a challenge when two-factor is on: finish with /auth/login/mfa.", Body: loginRequest{}, Resp: sessionJSON{}, Errors: []int{http.StatusUnauthorized, http.StatusTooManyRequests}})
	rt.public("POST /api/v1/auth/login/mfa", ah.loginMFA, op{Summary: "Finish signing in with a two-factor code", Body: loginMFARequest{}, Resp: sessionJSON{}, Errors: []int{http.StatusUnauthorized, http.StatusTooManyRequests}})
	rt.signedIn("POST /api/v1/auth/logout", ah.logout, op{Summary: "Sign out"})
	rt.signedIn("PATCH /api/v1/auth/preferences", ah.setPreferences, op{Summary: "Set your theme and mode", Body: preferencesRequest{}, Resp: prefsJSON{}})
	rt.public("GET /api/v1/auth/oidc/providers", oh.providers, op{Summary: "Single sign-on providers to offer", Resp: listOf(oidcOptionJSON{})})
	rt.public("GET /api/v1/auth/oidc/{id}/start", oh.start, op{Summary: "Start single sign-on (a browser redirect)", Query: []queryParam{q("return_to", "a Linnet path to land on afterwards")}, Resp: nil, Status: http.StatusFound})
	rt.public("GET /api/v1/auth/oidc/callback", oh.callback, op{Summary: "Single sign-on callback (a browser redirect)", Status: http.StatusFound})
	rt.signedIn("POST /api/v1/auth/mfa/totp", ah.beginTOTP, op{Summary: "Start setting up an authenticator app", Body: passwordConfirmRequest{}, Resp: totpEnrolmentJSON{}})
	rt.signedIn("POST /api/v1/auth/mfa/totp/confirm", ah.confirmTOTP, op{Summary: "Confirm the authenticator app", Body: totpCodeRequest{}, Resp: recoveryCodesJSON{}})
	rt.signedIn("POST /api/v1/auth/mfa/totp/disable", ah.disableTOTP, op{Summary: "Turn off two-factor", Body: disableTOTPRequest{}})
	rt.signedIn("POST /api/v1/auth/mfa/recovery-codes", ah.regenerateRecoveryCodes, op{Summary: "Replace your recovery codes", Body: recoveryCodesRequest{}, Resp: recoveryCodesJSON{}})
	rt.public("POST /api/v1/auth/links/inspect", uh.inspectLink, op{Summary: "Check an invite or password-reset link", Body: linkRequest{}, Resp: linkInfoJSON{}, Errors: []int{http.StatusNotFound}})
	rt.public("POST /api/v1/auth/links/redeem", uh.redeemLink, op{Summary: "Set a password from an invite or reset link", Body: redeemLinkRequest{}, Errors: []int{http.StatusNotFound}})

	// API tokens: your own, from a signed-in session only (a token can't
	// make tokens). System admins can see and revoke anyone's.
	rt.signedIn("GET /api/v1/tokens", tkh.list, op{Summary: "Your API tokens", Resp: tokenListJSON{}})
	rt.signedIn("POST /api/v1/tokens", tkh.create, op{Summary: "Make an API token", Description: "The token is in the response, once. expires_in_days: 1 to 365, or 0 for never (default 90).", Body: createTokenRequest{}, Resp: tokenJSON{}, Status: http.StatusCreated})
	rt.signedIn("DELETE /api/v1/tokens/{id}", tkh.revoke, op{Summary: "Revoke one of your API tokens"})
	rt.admin("GET /api/v1/users/{id}/tokens", tkh.listUser, op{Summary: "A user's API tokens", Resp: tokenListJSON{}})
	rt.admin("DELETE /api/v1/users/{id}/tokens/{token}", tkh.revokeUser, op{Summary: "Revoke a user's API token"})

	// Business calendars: instance-wide, run by system admins; anyone
	// signed in may list them (department admins pick one).
	rt.signedIn("GET /api/v1/calendars", calh.list, op{Summary: "Business-hours calendars", Resp: listOf(calendarJSON{})})
	rt.signedIn("GET /api/v1/calendars/regions", calh.regions, op{Summary: "Built-in holiday sets", Resp: listOf(regionJSON{})})
	rt.admin("POST /api/v1/calendars", calh.create, op{Summary: "Make a calendar", Body: calendarRequest{}, Resp: calendarJSON{}, Status: http.StatusCreated})
	rt.admin("PATCH /api/v1/calendars/{id}", calh.update, op{Summary: "Change a calendar", Body: calendarRequest{}, Resp: calendarJSON{}})
	rt.admin("DELETE /api/v1/calendars/{id}", calh.remove, op{Summary: "Delete a calendar", Errors: []int{http.StatusConflict}})

	// Departments. Creating, archiving and renaming are for system admins;
	// department admins run members, categories, tags, mappings and settings.
	rt.signedIn("GET /api/v1/departments", dh.list, op{Summary: "Departments you can open", Description: "?archived=true (system admins) lists every department.", Query: []queryParam{archived}, Resp: listOf(departmentBriefJSON{})})
	rt.admin("POST /api/v1/departments", dh.create, op{Summary: "Make a department", Body: createDepartmentRequest{}, Resp: departmentJSON{}, Status: http.StatusCreated})
	rt.deptAny("GET /api/v1/departments/{dept}", dh.get, op{Summary: "A department, with your permissions in it", Resp: departmentJSON{}})
	rt.dept(rbac.DeptAdmin, "PATCH /api/v1/departments/{dept}", dh.update, op{Summary: "Change a department's settings", Body: updateDepartmentRequest{}, Resp: departmentJSON{}})
	rt.admin("POST /api/v1/departments/{dept}/archive", dh.setArchived(true), op{Summary: "Archive a department"})
	rt.admin("POST /api/v1/departments/{dept}/restore", dh.setArchived(false), op{Summary: "Restore an archived department"})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/members", dh.members, op{Summary: "Members, by user name", Paged: true, Resp: pageOf(memberJSON{})})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/members", dh.addMember, op{Summary: "Add a member", Body: addMemberRequest{}, Resp: memberJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.DeptAdmin, "PUT /api/v1/departments/{dept}/members/{user}", dh.setMemberRole, op{Summary: "Change a member's role", Body: memberRoleRequest{}, Resp: memberJSON{}})
	rt.dept(rbac.DeptAdmin, "DELETE /api/v1/departments/{dept}/members/{user}", dh.removeMember, op{Summary: "Remove a member"})
	rt.deptAny("GET /api/v1/departments/{dept}/people", dh.people, op{Summary: "People to pick as assignee or requester", Description: "Needs ticket.assign, ticket.update or recurring.manage.", Resp: listOf(personOptionJSON{})})
	rt.deptAny("GET /api/v1/departments/{dept}/categories", dh.categories, op{Summary: "Categories", Query: []queryParam{archived}, Resp: listOf(categoryJSON{})})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/categories", dh.createCategory, op{Summary: "Make a category", Body: createCategoryRequest{}, Resp: categoryJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.DeptAdmin, "PATCH /api/v1/departments/{dept}/categories/{id}", dh.updateCategory, op{Summary: "Rename or archive a category", Body: updateCategoryRequest{}, Resp: categoryJSON{}})
	// Tags are staff-only (internal), so even listing them needs
	// ticket.read_internal.
	rt.dept(rbac.TicketReadInternal, "GET /api/v1/departments/{dept}/tags", dh.tags, op{Summary: "Tags (staff only)", Query: []queryParam{archived}, Resp: listOf(tagJSON{})})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/tags", dh.createTag, op{Summary: "Make a tag", Body: createTagRequest{}, Resp: tagJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.DeptAdmin, "PATCH /api/v1/departments/{dept}/tags/{id}", dh.updateTag, op{Summary: "Change or archive a tag", Body: updateTagRequest{}, Resp: tagJSON{}})
	// SLA policies: department admins (conditions can name tags, which
	// are staff-only, so the list isn't for everyone).
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/sla-policies", slah.list, op{Summary: "SLA policies, in the order they're tried", Resp: listOf(policyJSON{})})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/sla-policies", slah.create, op{Summary: "Make an SLA policy", Body: policyRequest{}, Resp: policyJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.DeptAdmin, "PUT /api/v1/departments/{dept}/sla-policies/order", slah.reorder, op{Summary: "Reorder SLA policies", Body: policyOrderRequest{}, Resp: listOf(policyJSON{})})
	rt.dept(rbac.DeptAdmin, "PATCH /api/v1/departments/{dept}/sla-policies/{id}", slah.update, op{Summary: "Change an SLA policy", Body: policyRequest{}, Resp: policyJSON{}})
	rt.dept(rbac.DeptAdmin, "DELETE /api/v1/departments/{dept}/sla-policies/{id}", slah.remove, op{Summary: "Delete an SLA policy", Description: "Only when no open ticket uses it.", Errors: []int{http.StatusConflict}})
	// Webhooks and Matrix rooms: department admins (ADR 17, 18).
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/webhooks", whh.list, op{Summary: "Webhooks and Matrix rooms", Resp: webhookListJSON{}})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/webhooks", whh.create, op{Summary: "Add a webhook or Matrix room", Description: "A webhook's signing secret is in the response, once.", Body: webhookRequest{}, Resp: webhookJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.DeptAdmin, "PATCH /api/v1/departments/{dept}/webhooks/{id}", whh.update, op{Summary: "Change a webhook or Matrix room", Body: webhookRequest{}, Resp: webhookJSON{}})
	rt.dept(rbac.DeptAdmin, "DELETE /api/v1/departments/{dept}/webhooks/{id}", whh.remove, op{Summary: "Delete a webhook or Matrix room"})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/webhooks/{id}/rotate-secret", whh.rotate, op{Summary: "Replace a webhook's signing secret", Resp: secretJSON{}})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/webhooks/{id}/test", whh.test, op{Summary: "Send a test event now", Resp: deliveryTestJSON{}})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/webhooks/{id}/deliveries", whh.deliveries, op{Summary: "Recent deliveries (newest 50)", Resp: listOf(deliveryJSON{})})
	// Requester email: on/off and From per department (ADR 19).
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/email", emh.getDept, op{Summary: "The department's requester email settings", Resp: deptEmailJSON{}})
	rt.dept(rbac.DeptAdmin, "PATCH /api/v1/departments/{dept}/email", emh.updateDept, op{Summary: "Turn requester email on or off; set its From", Body: departmentEmailRequest{}, Resp: deptEmailJSON{}})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/email/test", emh.testDept, op{Summary: "Send a test email to yourself", Resp: deliveryTestJSON{}})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/alert-sources", alh.list, op{Summary: "Alert sources: monitoring tools that open tickets", Resp: alertSourceListJSON{}})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/alert-sources", alh.create, op{Summary: "Add an alert source", Description: "The token is in the response, once.", Body: alertSourceRequest{}, Resp: alertSourceJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.DeptAdmin, "PUT /api/v1/departments/{dept}/alert-sources/{id}", alh.update, op{Summary: "Change an alert source", Body: alertSourceRequest{}, Resp: alertSourceJSON{}})
	rt.dept(rbac.DeptAdmin, "DELETE /api/v1/departments/{dept}/alert-sources/{id}", alh.remove, op{Summary: "Delete an alert source", Description: "Its tickets stay; its URL stops working."})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/alert-sources/{id}/rotate-token", alh.rotate, op{Summary: "Replace an alert source's token (and so its URL)", Resp: alertTokenJSON{}})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/alert-sources/{id}/alerts", alh.alerts, op{Summary: "The source's alerts (most recently seen 50)", Resp: listOf(alertJSON{})})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/mailbox", mbh.get, op{Summary: "The department's incoming mail (email to tickets)", Resp: mailboxJSON{}})
	rt.dept(rbac.DeptAdmin, "PUT /api/v1/departments/{dept}/mailbox", mbh.put, op{Summary: "Set up or change the department's incoming mail", Description: "Mail already in the folder is never imported: only mail arriving after the first check.", Body: mailboxRequest{}, Resp: mailboxJSON{}})
	rt.dept(rbac.DeptAdmin, "DELETE /api/v1/departments/{dept}/mailbox", mbh.remove, op{Summary: "Stop reading the department's mailbox and forget its settings"})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/mailbox/test", mbh.test, op{Summary: "Connect, sign in and open the folder", Resp: deliveryTestJSON{}})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/mailbox/messages", mbh.messages, op{Summary: "Recently read mail and what happened to it (newest 50)", Resp: listOf(inboundMessageJSON{})})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/group-mappings", dh.mappings, op{Summary: "Directory group mappings", Resp: listOf(mappingJSON{})})
	rt.dept(rbac.DeptAdmin, "POST /api/v1/departments/{dept}/group-mappings", dh.createMapping, op{Summary: "Map a directory group to a role", Body: groupMappingRequest{}, Resp: mappingJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.DeptAdmin, "GET /api/v1/departments/{dept}/group-mappings/providers", dh.mappingProviders, op{Summary: "Sign-in providers groups can come from", Resp: listOf(mappingProviderJSON{})})
	rt.dept(rbac.DeptAdmin, "PUT /api/v1/departments/{dept}/group-mappings/order", dh.reorderMappings, op{Summary: "Reorder group mappings", Body: reorderRequest{}})
	rt.dept(rbac.DeptAdmin, "PUT /api/v1/departments/{dept}/group-mappings/{id}", dh.updateMapping, op{Summary: "Change a group mapping", Body: updateGroupMappingRequest{}, Resp: mappingJSON{}})
	rt.dept(rbac.DeptAdmin, "DELETE /api/v1/departments/{dept}/group-mappings/{id}", dh.deleteMapping, op{Summary: "Delete a group mapping"})
	sh := &settingsHandlers{svc: d.Settings, log: d.Log}
	rt.signedIn("GET /api/v1/settings", sh.get, op{Summary: "Instance settings everyone needs (the time zone)", Resp: settingsJSON{}})
	rt.admin("PATCH /api/v1/settings", sh.update, op{Summary: "Change instance settings", Body: settingsRequest{}, Resp: settingsJSON{}})
	// Not in GET /settings: it describes the internal network.
	rt.admin("GET /api/v1/settings/private-destinations", sh.privateDestinations, op{Summary: "Private networks webhooks and mailboxes may reach", Resp: privateDestinationsJSON{}})
	rt.admin("PUT /api/v1/settings/private-destinations", sh.setPrivateDestinations, op{Summary: "Set the private networks webhooks and mailboxes may reach", Body: privateDestinationsRequest{}, Resp: privateDestinationsJSON{}})
	rlh := &releaseHandlers{checker: d.Release, updater: d.Updater, settings: d.Settings, log: d.Log}
	rt.admin("GET /api/v1/system/release", rlh.get, op{Summary: "This build's version and the newest release", Resp: releaseJSON{}})
	rt.admin("POST /api/v1/system/release/check", rlh.check, op{Summary: "Check GitHub for a new release now", Resp: releaseJSON{}})
	rt.admin("POST /api/v1/system/update", rlh.update, op{Summary: "Install the newest release and restart", Description: "Native installs only, and only when a signed-in admin asks: never automatic. Downloads the release, checks its signature and checksum, takes a backup into the data directory, keeps the current binary as <name>.previous, swaps in the new one and restarts. Follow it with GET /system/release.", Body: updateRequest{}, Resp: releaseJSON{}, Status: http.StatusAccepted, Errors: []int{http.StatusConflict}})
	rt.admin("PUT /api/v1/settings/release-check", rlh.setCheck, op{Summary: "Turn the daily release check on or off", Body: releaseCheckRequest{}, Resp: releaseJSON{}})
	bkh := &backupsHandlers{svc: d.Backups, log: d.Log}
	rt.admin("GET /api/v1/settings/backups", bkh.get, op{Summary: "Scheduled backup settings", Resp: backupSettingsJSON{}})
	rt.admin("PUT /api/v1/settings/backups", bkh.put, op{Summary: "Change scheduled backups", Body: backupSettingsRequest{}, Resp: backupSettingsJSON{}})
	rt.admin("POST /api/v1/settings/backups/test", bkh.test, op{Summary: "Write and delete a test file at each backup destination", Resp: backupTestJSON{}})
	rt.admin("POST /api/v1/backups/run", bkh.run, op{Summary: "Back up now to the configured destinations", Description: "Runs in the background; follow it with GET /backups/runs.", Status: http.StatusAccepted, Errors: []int{http.StatusConflict}})
	rt.admin("GET /api/v1/backups/runs", bkh.runs, op{Summary: "Recent backup runs (newest 30)", Resp: listOf(backupRunJSON{})})
	sth := &storageHandlers{svc: d.Storage, log: d.Log}
	rt.admin("GET /api/v1/settings/storage", sth.get, op{Summary: "Where attachments are stored", Resp: storageJSON{}})
	rt.admin("PUT /api/v1/settings/storage", sth.put, op{Summary: "Set up the attachments bucket", Description: "While attachments are in the bucket only the access key and secret may change: move them back to the server to use another bucket.", Body: storageRequest{}, Resp: storageJSON{}, Errors: []int{http.StatusConflict}})
	rt.admin("POST /api/v1/settings/storage/test", sth.test, op{Summary: "Write, read back and delete an encrypted test file in the bucket", Resp: storageTestJSON{}})
	rt.admin("POST /api/v1/settings/storage/move", sth.move, op{Summary: "Copy every attachment to the other store, then switch to it", Description: "Runs in the background; follow it with GET /settings/storage. Uploads meanwhile go to both stores. The old copies are left in place.", Body: storageMoveRequest{}, Resp: storageJSON{}, Status: http.StatusAccepted, Errors: []int{http.StatusConflict}})
	rt.admin("POST /api/v1/settings/storage/move/stop", sth.stop, op{Summary: "Stop a move; attachments stay where they were", Resp: storageJSON{}})
	rt.admin("GET /api/v1/settings/metrics", sh.metrics, op{Summary: "Whether Prometheus metrics are on", Resp: metricsSettingsJSON{}})
	rt.admin("POST /api/v1/settings/metrics/token", sh.rotateMetricsToken, op{Summary: "Turn metrics on, or replace the scrape token", Description: "The old token stops working at once. The new one is in the response, once.", Resp: metricsTokenJSON{}})
	rt.admin("DELETE /api/v1/settings/metrics/token", sh.disableMetrics, op{Summary: "Turn metrics off: /metrics answers 404"})
	// The SMTP server: system admins only, and the password never leaves.
	rt.admin("GET /api/v1/settings/email", emh.get, op{Summary: "The SMTP server", Resp: emailSettingsJSON{}})
	rt.admin("PATCH /api/v1/settings/email", emh.update, op{Summary: "Change the SMTP server", Description: "password: \"\" removes it; it's never returned.", Body: emailSettingsRequest{}, Resp: emailSettingsJSON{}})
	rt.admin("POST /api/v1/settings/email/test", emh.test, op{Summary: "Send a test email", Body: testEmailRequest{}, Resp: deliveryTestJSON{}})

	// Sign-in providers (LDAP, OIDC).
	rt.admin("GET /api/v1/auth-providers", ph.list, op{Summary: "Sign-in providers", Resp: listOf(providerJSON{})})
	rt.admin("POST /api/v1/auth-providers", ph.create, op{Summary: "Add a sign-in provider", Body: providerRequest{}, Resp: providerJSON{}, Status: http.StatusCreated})
	rt.admin("GET /api/v1/auth-providers/{id}", ph.get, op{Summary: "A sign-in provider", Resp: providerJSON{}})
	rt.admin("PATCH /api/v1/auth-providers/{id}", ph.update, op{Summary: "Change a sign-in provider", Description: "Secrets are write-only: null clears them.", Body: providerRequest{}, Resp: providerJSON{}})
	rt.admin("DELETE /api/v1/auth-providers/{id}", ph.delete, op{Summary: "Delete a sign-in provider", Errors: []int{http.StatusConflict}})
	rt.admin("POST /api/v1/auth-providers/{id}/test", ph.test, op{Summary: "Test a sign-in provider", Body: providerTestRequest{}, Resp: providerTestJSON{}})

	rh := &rolesHandlers{rbac: d.RBAC, log: d.Log}
	rt.signedIn("GET /api/v1/roles", rh.list, op{Summary: "Roles", Resp: listOf(roleJSON{})})
	rt.admin("GET /api/v1/permissions", rh.permissions, op{Summary: "Every permission, for the role editor", Resp: listOf(permissionJSON{})})
	rt.admin("POST /api/v1/roles", rh.create, op{Summary: "Make a role", Body: createRoleRequest{}, Resp: roleJSON{}, Status: http.StatusCreated})
	rt.admin("PATCH /api/v1/roles/{id}", rh.update, op{Summary: "Change a role", Body: updateRoleRequest{}, Resp: roleJSON{}})
	rt.admin("POST /api/v1/roles/{id}/review", rh.review, op{Summary: "Decide on a custom role's new permissions", Body: reviewRoleRequest{}, Resp: roleJSON{}, Errors: []int{http.StatusConflict}})
	rt.admin("DELETE /api/v1/roles/{id}", rh.delete, op{Summary: "Delete a role", Errors: []int{http.StatusConflict}})
	rt.admin("PUT /api/v1/users/{id}/global-roles/{role}", rh.setGlobalRole(true), op{Summary: "Give a user a global role"})
	rt.admin("DELETE /api/v1/users/{id}/global-roles/{role}", rh.setGlobalRole(false), op{Summary: "Take a global role from a user"})

	// Tickets.
	rt.dept(rbac.TicketCreate, "POST /api/v1/departments/{dept}/tickets", th.create, op{Summary: "Raise a ticket", Body: createTicketRequest{}, Resp: ticketJSON{}, Status: http.StatusCreated, ETag: true})
	rt.dept(rbac.TicketReadOwn, "GET /api/v1/departments/{dept}/tickets", th.list, op{
		Summary:     "Find tickets",
		Description: "filter takes the query language of saved views, e.g. `status:open assignee:me tag:vip printer`. Requesters see only their own tickets.",
		Paged:       true, Resp: pageOf(ticketJSON{}),
		Query: []queryParam{
			q("filter", "a query, as in saved views"), q("q", "the same as filter (the UI's search box)"),
			q("view", "start from a saved view's query (ID)"), q("status", "comma-separated statuses"),
			q("assignee", "a user ID, me or none"), q("requester", "a user ID or me"), q("category", "a category ID"),
			{"sort", "the order", openapi.Schema{"type": "string", "enum": []string{"newest", "oldest", "updated", "priority", "relevance"}}},
		},
	})
	rt.dept(rbac.TicketReadOwn, "GET /api/v1/departments/{dept}/tickets/{number}", th.get, op{Summary: "A ticket", Resp: ticketJSON{}, ETag: true})
	rt.dept(rbac.TicketReadOwn, "PATCH /api/v1/departments/{dept}/tickets/{number}", th.update, op{Summary: "Change a ticket", Description: "Each field needs its permission (ticket.update, ticket.assign). Send If-Match to change it only if nobody else has.", Body: updateTicketRequest{}, Resp: ticketJSON{}, ETag: true, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.TicketReadOwn, "GET /api/v1/departments/{dept}/tickets/{number}/messages", th.messages, op{Summary: "A ticket's messages, oldest first", Description: "Internal notes only for those with ticket.read_internal.", Paged: true, Resp: pageOf(messageJSON{})})
	rt.dept(rbac.TicketReadOwn, "POST /api/v1/departments/{dept}/tickets/{number}/messages", th.addMessage, op{Summary: "Reply, or add an internal note", Description: "JSON, or multipart/form-data with files (25 MiB each, 10 at most). A status change with a reply honours If-Match.", Body: messageRequest{}, Multipart: true, Resp: messageCreatedJSON{}, Status: http.StatusCreated, ETag: true, Errors: []int{http.StatusConflict, http.StatusRequestEntityTooLarge}})
	rt.dept(rbac.TicketReadOwn, "GET /api/v1/departments/{dept}/tickets/{number}/attachments/{id}", th.attachment, op{Summary: "Download an attachment", Resp: openapi.Schema{"type": "string", "contentMediaType": "application/octet-stream"}, ContentType: "application/octet-stream"})

	// Templates and recurring schedules: recurring.manage (Department admin).
	rm := func(pattern string, h http.HandlerFunc, o op) { rt.dept(rbac.RecurringManage, pattern, h, o) }
	rm("GET /api/v1/departments/{dept}/templates", rech.templates, op{Summary: "Ticket templates", Resp: listOf(templateJSON{})})
	rm("POST /api/v1/departments/{dept}/templates", rech.createTemplate, op{Summary: "Make a ticket template", Body: templateRequest{}, Resp: templateJSON{}, Status: http.StatusCreated})
	rm("GET /api/v1/departments/{dept}/templates/{id}", rech.template, op{Summary: "A ticket template", Resp: templateJSON{}})
	rm("PATCH /api/v1/departments/{dept}/templates/{id}", rech.updateTemplate, op{Summary: "Change a ticket template", Body: templateRequest{}, Resp: templateJSON{}})
	rm("DELETE /api/v1/departments/{dept}/templates/{id}", rech.deleteTemplate, op{Summary: "Delete a ticket template", Errors: []int{http.StatusConflict}})
	rm("GET /api/v1/departments/{dept}/schedules", rech.schedules, op{Summary: "Recurring schedules", Resp: listOf(scheduleJSON{})})
	rm("POST /api/v1/departments/{dept}/schedules", rech.createSchedule, op{Summary: "Make a recurring schedule", Body: scheduleRequest{}, Resp: scheduleJSON{}, Status: http.StatusCreated})
	rm("POST /api/v1/departments/{dept}/schedules/preview", rech.preview, op{Summary: "The next runs of a rule, without saving it", Body: schedulePreviewRequest{}, Resp: schedulePreviewJSON{}})
	rm("GET /api/v1/departments/{dept}/schedules/{id}", rech.schedule, op{Summary: "A recurring schedule", Resp: scheduleJSON{}})
	rm("PATCH /api/v1/departments/{dept}/schedules/{id}", rech.updateSchedule, op{Summary: "Change a recurring schedule", Body: scheduleRequest{}, Resp: scheduleJSON{}})
	rm("DELETE /api/v1/departments/{dept}/schedules/{id}", rech.deleteSchedule, op{Summary: "Delete a recurring schedule"})
	rt.dept(rbac.TicketReadOwn, "GET /api/v1/departments/{dept}/tickets/{number}/events", th.events, op{Summary: "A ticket's activity, oldest first", Paged: true, Resp: pageOf(ticketEventJSON{})})
	rt.dept(rbac.TicketReadOwn, "GET /api/v1/departments/{dept}/views", th.views, op{Summary: "Saved views: yours and shared ones", Resp: listOf(viewJSON{})})
	rt.dept(rbac.TicketReadOwn, "POST /api/v1/departments/{dept}/views", th.createView, op{Summary: "Save a view", Body: createViewRequest{}, Resp: viewJSON{}, Status: http.StatusCreated})
	rt.dept(rbac.TicketReadOwn, "PATCH /api/v1/departments/{dept}/views/{id}", th.updateView, op{Summary: "Change a saved view", Body: updateViewRequest{}, Resp: viewJSON{}})
	rt.dept(rbac.TicketReadOwn, "DELETE /api/v1/departments/{dept}/views/{id}", th.deleteView, op{Summary: "Delete a saved view"})

	// Knowledge base (ADR 33, 34). The service decides what each member
	// sees; history and drafts need kb.write.
	kbh := &kbHandlers{svc: d.KB, log: d.Log}
	const articles = "/api/v1/departments/{dept}/kb/articles"
	rt.deptRead(rbac.KBReadInternal, "GET "+articles, kbh.list, op{
		Summary:     "Find articles",
		Description: "By title, or best match first with q. Members without kb.write see published articles only.",
		Paged:       true, Resp: pageOf(articleSummaryJSON{}),
		Query: []queryParam{q("q", "search words"), q("category", "a category ID"), q("archived", "true: the archive (kb.write)")},
	})
	rt.dept(rbac.KBWrite, "POST "+articles, kbh.create, op{Summary: "Start an article (a draft)", Body: createArticleRequest{}, Resp: articleJSON{}, Status: http.StatusCreated})
	rt.deptRead(rbac.KBReadInternal, "GET "+articles+"/{id}", kbh.get, op{Summary: "An article", Description: "published is what readers see; latest (kb.write) is the newest revision.", Resp: articleJSON{}})
	rt.dept(rbac.KBWrite, "PATCH "+articles+"/{id}", kbh.update, op{Summary: "Change who an article is for, or its category", Description: "Applies at once. Changing the visibility of a published article needs kb.publish.", Body: updateArticleRequest{}, Resp: articleJSON{}, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.KBWrite, "GET "+articles+"/{id}/revisions", kbh.history, op{Summary: "An article's revisions, newest first", Resp: listOf(revisionBriefJSON{})})
	rt.dept(rbac.KBWrite, "POST "+articles+"/{id}/revisions", kbh.save, op{Summary: "Save a new revision", Description: "base_revision is the number you edited; 409 if there's a newer one.", Body: saveRevisionRequest{}, Resp: articleJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.KBWrite, "GET "+articles+"/{id}/revisions/{revision}", kbh.revision, op{Summary: "One revision", Resp: revisionJSON{}})
	rt.dept(rbac.KBWrite, "POST "+articles+"/{id}/revisions/{revision}/restore", kbh.restoreRevision, op{Summary: "Save an old revision again as the newest", Resp: articleJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.KBPublish, "POST "+articles+"/{id}/publish", kbh.publish, op{Summary: "Publish the newest revision", Description: "revision is the one you read; 409 if there's a newer one.", Body: publishRequest{}, Resp: articleJSON{}, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.KBPublish, "POST "+articles+"/{id}/unpublish", kbh.unpublish, op{Summary: "Withdraw an article from readers"})
	rt.dept(rbac.KBPublish, "POST "+articles+"/{id}/archive", kbh.setArchived(true), op{Summary: "Archive an article"})
	rt.dept(rbac.KBPublish, "POST "+articles+"/{id}/restore", kbh.setArchived(false), op{Summary: "Restore an archived article"})
	rt.dept(rbac.KBWrite, "POST "+articles+"/{id}/files", kbh.addFile, op{Summary: "Add a file to an article", Description: "25 MiB at most. Readers can open it once a published revision lists it.", Upload: true, Resp: articleFileJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusConflict, http.StatusRequestEntityTooLarge}})
	const ticketArticles = "/api/v1/departments/{dept}/tickets/{number}/articles"
	rt.deptRead(rbac.KBReadInternal, "GET "+ticketArticles, kbh.links, op{Summary: "The articles on a ticket", Description: "Only those the caller can open.", Resp: listOf(linkedArticleJSON{})})
	rt.dept(rbac.TicketUpdate, "POST "+ticketArticles, kbh.link, op{Summary: "Put an article on a ticket", Description: "Does nothing if it's already there. 20 at most.", Body: linkArticleRequest{}, Errors: []int{http.StatusConflict}})
	rt.dept(rbac.TicketUpdate, "DELETE "+ticketArticles+"/{id}", kbh.unlink, op{Summary: "Take an article off a ticket", Errors: []int{http.StatusConflict}})
	rt.deptRead(rbac.KBReadInternal, "GET /api/v1/departments/{dept}/kb/suggestions", kbh.suggestions, op{Summary: "Articles that may answer a ticket", Description: "Published articles for requesters sharing a word with text; five at most.", Query: []queryParam{q("text", "the ticket's title")}, Resp: listOf(suggestionJSON{})})
	rt.deptRead(rbac.KBReadInternal, "GET "+articles+"/{id}/files/{file}", kbh.file, op{Summary: "Download an article's file", Resp: openapi.Schema{"type": "string", "contentMediaType": "application/octet-stream"}, ContentType: "application/octet-stream"})

	// Recurring standard changes (ADR 39): recurring.manage, as for tickets,
	// and the handlers also ask for the change permissions.
	rm("GET /api/v1/departments/{dept}/change-schedules", rech.changeSchedules, op{Summary: "Recurring standard changes", Description: "Also needs change.read.", Resp: listOf(changeScheduleJSON{})})
	rm("POST /api/v1/departments/{dept}/change-schedules", rech.createChangeSchedule, op{Summary: "Make a recurring standard change", Description: "Also needs change.create. The changes are raised in your name.", Body: changeScheduleRequest{}, Resp: changeScheduleJSON{}, Status: http.StatusCreated})
	rm("GET /api/v1/departments/{dept}/change-schedules/{id}", rech.changeSchedule, op{Summary: "A recurring standard change", Description: "Also needs change.read.", Resp: changeScheduleJSON{}})
	rm("PATCH /api/v1/departments/{dept}/change-schedules/{id}", rech.updateChangeSchedule, op{Summary: "Change a recurring standard change", Description: "Also needs change.create. Later changes are raised in your name.", Body: changeScheduleRequest{}, Resp: changeScheduleJSON{}})
	rm("DELETE /api/v1/departments/{dept}/change-schedules/{id}", rech.deleteChangeSchedule, op{Summary: "Delete a recurring standard change"})

	// Change control (ADR 37, 38). Changing one needs change.manage, or
	// change.create on your own: the service decides, so those routes ask
	// only for change.read.
	chh := &changesHandlers{svc: d.Changes, log: d.Log}
	const changesPath = "/api/v1/departments/{dept}/changes"
	const changePath = changesPath + "/{change}"
	conflict := []int{http.StatusConflict}
	rt.dept(rbac.ChangeRead, "GET "+changesPath, chh.list, op{
		Summary: "Change requests, newest first", Paged: true, Resp: pageOf(changeSummaryJSON{}),
		Query: []queryParam{q("q", "a number (C12) or words in the title"), q("status", "one or more statuses, comma-separated"), q("type", "standard, normal or emergency"), q("risk", "low, medium or high"), q("approval", "needed: awaiting approval, or an emergency change without it; mine: waiting for your decision")},
	})
	rt.dept(rbac.ChangeCreate, "POST "+changesPath, chh.create, op{Summary: "Raise a change (a draft)", Body: createChangeRequest{}, Resp: changeJSON{}, Status: http.StatusCreated, ETag: true})
	rt.dept(rbac.ChangeRead, "GET "+changePath, chh.get, op{Summary: "A change", Resp: changeJSON{}, ETag: true})
	rt.dept(rbac.ChangeRead, "PATCH "+changePath, chh.update, op{Summary: "Edit a change", Description: "Editing the type, risk, window or a plan raises plan_version and sends a scheduled change back for approval.", Body: updateChangeRequest{}, Resp: changeJSON{}, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeRead, "POST "+changePath+"/status", chh.status, op{Summary: "Move a change to another status", Description: "Only to one of next_statuses. Nothing can be moved to scheduled: approval does that.", Body: changeStatusRequest{}, Resp: changeJSON{}, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeRead, "GET "+changePath+"/approvers", chh.candidates, op{Summary: "Who can be named as an approver", Description: "For those who can change it. The raiser is listed only when nobody else can approve.", Resp: listOf(approverJSON{})})
	rt.dept(rbac.ChangeRead, "PUT "+changePath+"/approvers", chh.setApprovers, op{Summary: "Change the listed approvers", Description: "While it waits. Those staying keep their decision, and anyone who has rejected it stays.", Body: changeApproversRequest{}, Resp: changeJSON{}, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeApprove, "POST "+changePath+"/decision", chh.decide, op{Summary: "Approve or reject a change", Description: "For listed approvers. 412 if the plan has changed since plan_version. API tokens can't.", Body: changeDecisionRequest{}, Resp: changeJSON{}, ETag: true, Errors: []int{http.StatusConflict, http.StatusPreconditionFailed}})

	// Standard change templates (ADR 39), with the same split: the service
	// decides who may change one.
	const ctPath = "/api/v1/departments/{dept}/change-templates"
	const ctOne = ctPath + "/{id}"
	rt.dept(rbac.ChangeRead, "GET "+ctPath, chh.templates, op{Summary: "Standard change templates", Resp: listOf(changeTemplateSummaryJSON{})})
	rt.dept(rbac.ChangeCreate, "POST "+ctPath, chh.createTemplate, op{Summary: "Write a standard change template (a draft)", Body: createChangeTemplateRequest{}, Resp: changeTemplateJSON{}, Status: http.StatusCreated, ETag: true})
	rt.dept(rbac.ChangeRead, "GET "+ctOne, chh.getTemplate, op{Summary: "A standard change template", Resp: changeTemplateJSON{}, ETag: true})
	rt.dept(rbac.ChangeRead, "PATCH "+ctOne, chh.updateTemplate, op{Summary: "Edit a template", Description: "Editing the risk, a plan or the duration raises plan_version and sends the template back to draft.", Body: updateChangeTemplateRequest{}, Resp: changeTemplateJSON{}, ETag: true})
	rt.dept(rbac.ChangeRead, "DELETE "+ctOne, chh.deleteTemplate, op{Summary: "Delete a template", Description: "Changes raised from it stay. Refused while a schedule uses it.", Errors: conflict})
	rt.dept(rbac.ChangeRead, "POST "+ctOne+"/submit", chh.submitTemplate, op{Summary: "Ask for a draft template to be approved", Body: changeApproversRequest{}, Resp: changeTemplateJSON{}, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeRead, "GET "+ctOne+"/approvers", chh.templateCandidates, op{Summary: "Who can be named to approve a template", Resp: listOf(approverJSON{})})
	rt.dept(rbac.ChangeRead, "PUT "+ctOne+"/approvers", chh.setTemplateApprovers, op{Summary: "Change a template's listed approvers", Body: changeApproversRequest{}, Resp: changeTemplateJSON{}, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeApprove, "POST "+ctOne+"/decision", chh.decideTemplate, op{Summary: "Approve or reject a template", Description: "For listed approvers. 412 if the plan has changed since plan_version. API tokens can't.", Body: changeDecisionRequest{}, Resp: changeTemplateJSON{}, ETag: true, Errors: []int{http.StatusConflict, http.StatusPreconditionFailed}})
	rt.dept(rbac.ChangeRead, "POST "+ctOne+"/withdraw", chh.withdrawTemplate, op{Summary: "Take a template's approval away", Description: "Changes already raised from it stand.", Resp: changeTemplateJSON{}, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeRead, "GET "+ctOne+"/events", chh.templateEvents, op{Summary: "A template's trail", Paged: true, Resp: pageOf(changeEventJSON{})})
	rt.dept(rbac.ChangeCreate, "POST "+ctOne+"/raise", chh.raise, op{Summary: "Raise a standard change from an approved template", Description: "It is scheduled straight away.", Body: raiseStandardRequest{}, Resp: changeJSON{}, Status: http.StatusCreated, ETag: true, Errors: conflict})
	rt.dept(rbac.ChangeRead, "GET "+changePath+"/events", chh.events, op{Summary: "A change's trail, oldest first", Paged: true, Resp: pageOf(changeEventJSON{})})
	rt.dept(rbac.ChangeRead, "GET "+changePath+"/tickets", chh.tickets, op{Summary: "The tickets on a change", Description: "Only those the caller can open.", Resp: listOf(changeTicketJSON{})})
	rt.dept(rbac.ChangeRead, "POST "+changePath+"/tickets", chh.linkTicket, op{Summary: "Link a ticket to a change", Description: "Does nothing if it's already there. 50 at most.", Body: linkTicketRequest{}, Errors: conflict})
	rt.dept(rbac.ChangeRead, "DELETE "+changePath+"/tickets/{ticket}", chh.unlinkTicket, op{Summary: "Take a ticket off a change", Errors: conflict})
	rt.dept(rbac.ChangeRead, "POST "+changePath+"/files", chh.addFile, op{Summary: "Attach a file to a change", Description: "25 MiB at most. Counts as editing the plan.", Upload: true, Resp: changeFileJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusConflict, http.StatusRequestEntityTooLarge}})
	rt.dept(rbac.ChangeRead, "GET "+changePath+"/files/{file}", chh.file, op{Summary: "Download a change's file", Resp: openapi.Schema{"type": "string", "contentMediaType": "application/octet-stream"}, ContentType: "application/octet-stream"})
	rt.dept(rbac.ChangeRead, "DELETE "+changePath+"/files/{file}", chh.removeFile, op{Summary: "Remove a change's file", Description: "Counts as editing the plan.", Errors: conflict})

	// User management: system admins only.
	rt.admin("GET /api/v1/users", uh.list, op{Summary: "Users", Query: []queryParam{q("q", "search user names, display names and email")}, Paged: true, Resp: pageOf(adminUserJSON{})})
	rt.admin("POST /api/v1/users", uh.invite, op{Summary: "Invite a user", Description: "The invite link is in the response, once.", Body: inviteRequest{}, Resp: inviteJSON{}, Status: http.StatusCreated, Errors: []int{http.StatusConflict}})
	rt.admin("GET /api/v1/users/{id}", uh.get, op{Summary: "A user", Resp: adminUserJSON{}})
	rt.admin("POST /api/v1/users/{id}/invite", uh.linkAction(func(s *accounts.Service, r *http.Request, id uuid.UUID) (accounts.Link, error) {
		return s.ReissueInvite(r.Context(), actorFrom(r), id)
	}, "reissue invite"), op{Summary: "Issue a new invite link", Resp: linkResultJSON{}, Errors: []int{http.StatusConflict}})
	rt.admin("POST /api/v1/users/{id}/password-reset", uh.linkAction(func(s *accounts.Service, r *http.Request, id uuid.UUID) (accounts.Link, error) {
		return s.IssuePasswordReset(r.Context(), actorFrom(r), id)
	}, "issue password reset"), op{Summary: "Issue a password-reset link", Resp: linkResultJSON{}, Errors: []int{http.StatusConflict}})
	rt.admin("POST /api/v1/users/{id}/mfa-reset", uh.action(func(s *accounts.Service, r *http.Request, id uuid.UUID) error {
		return s.ResetMFA(r.Context(), actorFrom(r), id)
	}, "reset MFA"), op{Summary: "Turn off a user's two-factor"})
	rt.admin("POST /api/v1/users/{id}/deactivate", uh.action(func(s *accounts.Service, r *http.Request, id uuid.UUID) error {
		return s.Deactivate(r.Context(), actorFrom(r), id)
	}, "deactivate user"), op{Summary: "Deactivate a user", Description: "Ends their sessions and stops their API tokens.", Errors: []int{http.StatusConflict}})
	rt.admin("POST /api/v1/users/{id}/activate", uh.action(func(s *accounts.Service, r *http.Request, id uuid.UUID) error {
		return s.Activate(r.Context(), actorFrom(r), id)
	}, "activate user"), op{Summary: "Reactivate a user"})

	// This document.
	spec := newSpecHandler(rt, d.Version, d.Log)
	rt.public("GET /api/v1/openapi.json", spec.ServeHTTP, op{Summary: "This API's OpenAPI 3.1 document", Resp: openapi.Schema{"type": "object"}})

	return rt, sessions
}

func NewHandler(d Deps) http.Handler {
	rt, sessions := routesFor(d)
	mux := rt.mux
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusForbidden, "cross-origin request rejected")
	}))
	// Unknown API paths are a JSON 404, never the UI's page.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusNotFound, "")
	})
	if d.MetricsHandler != nil {
		mux.Handle("/metrics", d.MetricsHandler)
	}
	tokenAuth := &TokenAuth{Tokens: d.Tokens, Log: d.Log}
	inner := recordRoute(mux)
	if d.Idempotency != nil {
		inner = (&Idempotency{Keys: d.Idempotency, Log: d.Log}).Middleware(inner)
	}
	api := securityHeaders(observe(d.Metrics, cop.Handler(tokenAuth.Middleware(sessions.Middleware(inner)))))
	if d.Web == nil {
		return api
	}
	// The UI's files need no session, CSRF check or database: keep them
	// out of that stack.
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.Handle("/healthz", api)
	root.Handle("/readyz", api)
	root.Handle("/metrics", api)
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

// observe counts every request by its matched route (ADR 27). The route
// is filled in by recordRoute, which sits right around the mux: requests
// are copied on the way down (WithContext), so the pattern the mux sets
// isn't visible out here otherwise.
func observe(reg *metrics.Registry, next http.Handler) http.Handler {
	if reg == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		route := new(string)
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), routeKey{}, route)))
		reg.Observe(r.Method, *route, sw.code, time.Since(start))
	})
}

type routeKey struct{}

func recordRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if p, ok := r.Context().Value(routeKey{}).(*string); ok {
			_, path, found := strings.Cut(r.Pattern, " ")
			if !found {
				path = r.Pattern
			}
			*p = path
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	code  int
	wrote bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.wrote {
		s.code, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
