// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

type usersHandlers struct {
	acc  *accounts.Service
	rbac *rbac.Store
	log  *slog.Logger
}

type globalRoleJSON struct {
	ID   string `json:"id"`
	Key  string `json:"key,omitempty"`
	Name string `json:"name"`
}

// withGlobalRoles returns users with their global roles filled in.
func (h *usersHandlers) withGlobalRoles(r *http.Request, users []adminUserJSON) ([]adminUserJSON, error) {
	ids := make([]uuid.UUID, 0, len(users))
	for _, u := range users {
		ids = append(ids, uuid.MustParse(u.ID))
	}
	grants, err := h.rbac.GlobalRolesFor(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	out := make([]adminUserJSON, 0, len(users))
	for _, u := range users {
		u.GlobalRoles = []globalRoleJSON{}
		for _, g := range grants[uuid.MustParse(u.ID)] {
			u.GlobalRoles = append(u.GlobalRoles, globalRoleJSON{ID: g.RoleID.String(), Key: g.Key, Name: g.Name})
		}
		out = append(out, u)
	}
	return out, nil
}

type adminUserJSON struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email,omitempty"`
	Status      string `json:"status"`
	Source      string `json:"source"` // "local" or "external"
	// Providers names the directories and identity providers the user
	// signs in with; empty for local-only users.
	Providers  []string  `json:"providers"`
	MFAEnabled bool      `json:"mfa_enabled"`
	CreatedAt  time.Time `json:"created_at"`
	// GlobalRoles (System admin, Auditor, custom global roles).
	GlobalRoles []globalRoleJSON `json:"global_roles"`
}

func toAdminUserJSON(u accounts.User) adminUserJSON {
	src := "external"
	if u.Local {
		src = "local"
	}
	if u.Providers == nil {
		u.Providers = []string{}
	}
	return adminUserJSON{
		ID: u.ID.String(), Username: u.Username, DisplayName: u.DisplayName, Email: u.Email,
		Status: string(u.Status), Source: src, Providers: u.Providers, MFAEnabled: u.MFAEnabled, CreatedAt: u.CreatedAt.UTC(),
		GlobalRoles: []globalRoleJSON{},
	}
}

// linkJSON carries a one-time link. It appears in exactly one response:
// the admin passes it on, and it can't be fetched again.
type linkJSON struct {
	Kind      string    `json:"kind"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

func toLinkJSON(l accounts.Link) linkJSON {
	return linkJSON{Kind: l.Kind, URL: l.URL, ExpiresAt: l.ExpiresAt.UTC()}
}

// actorFrom builds the audit actor from the session. Routes using it sit
// behind Authz, so a session is present.
func actorFrom(r *http.Request) audit.Actor {
	p, _ := PrincipalFrom(r.Context())
	a := audit.Actor{UserID: p.UserID, Username: p.Username, IP: clientMeta(r).IP}
	if p.Token != nil {
		a.TokenID = p.Token.TokenID
	}
	return a
}

func (h *usersHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, accounts.ErrUserNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, accounts.ErrSelf),
		errors.Is(err, accounts.ErrLastAdmin),
		errors.Is(err, accounts.ErrNotLocal),
		errors.Is(err, accounts.ErrInvitePending),
		errors.Is(err, accounts.ErrAlreadyAccepted),
		errors.Is(err, accounts.ErrInactive):
		writeProblem(w, http.StatusConflict, userMessage(err))
	case errors.Is(err, accounts.ErrTokenInvalid):
		writeProblem(w, http.StatusBadRequest, userMessage(err))
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// userMessage strips the "accounts: " prefix for display.
func userMessage(err error) string {
	const p = "accounts: "
	s := err.Error()
	if len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}

func pathUserID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "")
		return uuid.Nil, false
	}
	return id, true
}

// GET /api/v1/users?q=<search>&cursor=<id>&limit=<n>
func (h *usersHandlers) list(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > accounts.MaxPageSize {
			writeProblem(w, http.StatusBadRequest, "limit must be 1 to "+strconv.Itoa(accounts.MaxPageSize))
			return
		}
		limit = n
	}
	var after *uuid.UUID
	if v := r.URL.Query().Get("cursor"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			writeProblem(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		after = &id
	}
	users, next, err := h.acc.ListUsers(r.Context(), after, r.URL.Query().Get("q"), limit)
	if err != nil {
		h.writeError(w, err, "list users")
		return
	}
	out := struct {
		Items      []adminUserJSON `json:"items"`
		NextCursor string          `json:"next_cursor,omitempty"`
	}{Items: make([]adminUserJSON, len(users))}
	for i, u := range users {
		out.Items[i] = toAdminUserJSON(u)
	}
	if out.Items, err = h.withGlobalRoles(r, out.Items); err != nil {
		h.writeError(w, err, "list global roles")
		return
	}
	if next != nil {
		out.NextCursor = next.String()
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/users/{id}
func (h *usersHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUserID(w, r)
	if !ok {
		return
	}
	u, err := h.acc.GetUser(r.Context(), id)
	if err != nil {
		h.writeError(w, err, "get user")
		return
	}
	out, err := h.withGlobalRoles(r, []adminUserJSON{toAdminUserJSON(u)})
	if err != nil {
		h.writeError(w, err, "list global roles")
		return
	}
	writeJSON(w, http.StatusOK, out[0])
}

// POST /api/v1/users  {username, display_name, email?} -> {user, link}
func (h *usersHandlers) invite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	u, link, err := h.acc.Invite(r.Context(), actorFrom(r), accounts.InviteInput{
		Username: in.Username, DisplayName: in.DisplayName, Email: in.Email,
	})
	if err != nil {
		h.writeError(w, err, "invite user")
		return
	}
	w.Header().Set("Location", "/api/v1/users/"+u.ID.String())
	writeJSON(w, http.StatusCreated, struct {
		User adminUserJSON `json:"user"`
		Link linkJSON      `json:"link"`
	}{toAdminUserJSON(u), toLinkJSON(link)})
}

// linkAction handles POST /api/v1/users/{id}/invite and /password-reset.
func (h *usersHandlers) linkAction(issue func(*accounts.Service, *http.Request, uuid.UUID) (accounts.Link, error), op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathUserID(w, r)
		if !ok {
			return
		}
		link, err := issue(h.acc, r, id)
		if err != nil {
			h.writeError(w, err, op)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Link linkJSON `json:"link"`
		}{toLinkJSON(link)})
	}
}

// action handles the POST /api/v1/users/{id}/<verb> endpoints with no body.
func (h *usersHandlers) action(do func(*accounts.Service, *http.Request, uuid.UUID) error, op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathUserID(w, r)
		if !ok {
			return
		}
		if err := do(h.acc, r, id); err != nil {
			h.writeError(w, err, op)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// POST /api/v1/auth/links/inspect  {token} -> {kind, username, display_name, expires_at}
//
// Public: the set-password page calls it to greet the user before they
// choose a password. The token comes in the body, never the URL.
func (h *usersHandlers) inspectLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	info, err := h.acc.InspectLink(r.Context(), in.Token)
	if err != nil {
		h.writeError(w, err, "inspect link")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": info.Kind, "username": info.Username, "display_name": info.DisplayName, "expires_at": info.ExpiresAt.UTC(),
	})
}

// POST /api/v1/auth/links/redeem  {token, password}
//
// Public. Sets the password; the user then signs in normally (with MFA if
// they have it).
func (h *usersHandlers) redeemLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.acc.RedeemLink(r.Context(), in.Token, in.Password, clientMeta(r).IP); err != nil {
		h.writeError(w, err, "redeem link")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
