// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tokens"
	"github.com/kate-0713/linnet/internal/validate"
)

// API tokens (ADR 20). People manage their own tokens from a signed-in
// session; system admins can list and revoke anyone's.
type tokensHandlers struct {
	svc *tokens.Service
	log *slog.Logger
}

type tokenJSON struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes" enum:"tickets:read,tickets:write,recurring:write,kb:read,kb:write,changes:read,changes:write,departments:admin,admin"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	LastUsedIP string     `json:"last_used_ip,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	// Token appears once, in the response that makes it.
	Token string `json:"token,omitempty"`
}

func toTokenJSON(t tokens.Token) tokenJSON {
	sc := make([]string, len(t.Scopes))
	for i, s := range t.Scopes {
		sc[i] = string(s)
	}
	return tokenJSON{
		ID: t.ID.String(), Name: t.Name, Prefix: t.Prefix, Scopes: sc, ExpiresAt: utc(t.ExpiresAt),
		LastUsedAt: utc(t.LastUsedAt), LastUsedIP: t.LastUsedIP, CreatedAt: t.CreatedAt.UTC(),
	}
}

func (h *tokensHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, tokens.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

func (h *tokensHandlers) listFor(w http.ResponseWriter, r *http.Request, user uuid.UUID) {
	ts, err := h.svc.List(r.Context(), user)
	if err != nil {
		h.writeError(w, err, "list tokens")
		return
	}
	out := make([]tokenJSON, len(ts))
	for i, t := range ts {
		out[i] = toTokenJSON(t)
	}
	scopes := make([]string, 0, len(rbac.TokenScopes()))
	for _, s := range rbac.TokenScopes() {
		scopes = append(scopes, string(s))
	}
	writeJSON(w, http.StatusOK, tokenListJSON{Items: out, Scopes: scopes})
}

// GET /api/v1/tokens   (signed-in session: your own tokens)
func (h *tokensHandlers) list(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	h.listFor(w, r, sess.UserID)
}

type createTokenRequest struct {
	Name          string   `json:"name"`
	Scopes        []string `json:"scopes" enum:"tickets:read,tickets:write,recurring:write,kb:read,kb:write,changes:read,changes:write,departments:admin,admin"`
	ExpiresInDays *int     `json:"expires_in_days" doc:"1 to 365, or 0 for never; default 90"`
}

// POST /api/v1/tokens  {name, scopes, expires_in_days}  (0: never)
func (h *tokensHandlers) create(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	var in createTokenRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	days := 90
	if in.ExpiresInDays != nil {
		days = *in.ExpiresInDays
	}
	t, secret, err := h.svc.Create(r.Context(), actorFrom(r), sess.UserID, tokens.CreateInput{Name: in.Name, Scopes: in.Scopes, ExpiresInDays: days})
	if err != nil {
		h.writeError(w, err, "create token")
		return
	}
	out := toTokenJSON(t)
	out.Token = secret
	noReplay(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, out)
}

// DELETE /api/v1/tokens/{id}
func (h *tokensHandlers) revoke(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.Revoke(r.Context(), actorFrom(r), sess.UserID, id); err != nil {
		h.writeError(w, err, "revoke token")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/v1/users/{id}/tokens   (system admins)
func (h *tokensHandlers) listUser(w http.ResponseWriter, r *http.Request) {
	user, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	h.listFor(w, r, user)
}

// DELETE /api/v1/users/{id}/tokens/{token}   (system admins)
func (h *tokensHandlers) revokeUser(w http.ResponseWriter, r *http.Request) {
	user, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "token")
	if !ok {
		return
	}
	if err := h.svc.Revoke(r.Context(), actorFrom(r), user, id); err != nil {
		h.writeError(w, err, "revoke token")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
