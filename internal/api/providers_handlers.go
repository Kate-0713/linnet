// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/sso"
	"github.com/kate-0713/linnet/internal/validate"
)

// Identity providers: System admin only.
type providersHandlers struct {
	svc *sso.Service
	log *slog.Logger
}

func (h *providersHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, sso.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, sso.ErrInUse):
		writeProblem(w, http.StatusConflict, "people sign in with this provider; disable it instead")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

type providerJSON struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	Name           string          `json:"name"`
	Enabled        bool            `json:"enabled"`
	LinkByUsername bool            `json:"link_by_username"`
	Position       int32           `json:"position"`
	Config         *sso.LDAPConfig `json:"config"`
	// The secret itself is write-only.
	HasSecret     bool      `json:"has_secret"`
	IdentityCount int64     `json:"identity_count"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func toProviderJSON(p sso.Provider) providerJSON {
	return providerJSON{
		ID: p.ID.String(), Kind: p.Kind, Name: p.Name, Enabled: p.Enabled, LinkByUsername: p.LinkByUsername,
		Position: p.Position, Config: p.LDAP, HasSecret: p.HasSecret, IdentityCount: p.IdentityCount,
		CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
}

// providerRequest is the body for create and change. config is merged
// into the saved configuration; bind_password is write-only (null clears).
type providerRequest struct {
	Kind           string           `json:"kind"`
	Name           *string          `json:"name"`
	Enabled        *bool            `json:"enabled"`
	LinkByUsername *bool            `json:"link_by_username"`
	Position       *int32           `json:"position"`
	Preset         string           `json:"preset"`
	Config         json.RawMessage  `json:"config"`
	BindPassword   optional[string] `json:"bind_password"`
}

func (in providerRequest) input() sso.Input {
	out := sso.Input{
		Kind: in.Kind, Name: in.Name, Enabled: in.Enabled, LinkByUsername: in.LinkByUsername,
		Position: in.Position, Preset: in.Preset, Config: in.Config,
	}
	if in.BindPassword.Set {
		out.Secret.Set, out.Secret.Value = true, in.BindPassword.ptr()
	}
	return out
}

// GET /api/v1/auth-providers
func (h *providersHandlers) list(w http.ResponseWriter, r *http.Request) {
	ps, err := h.svc.Providers(r.Context())
	if err != nil {
		h.writeError(w, err, "list providers")
		return
	}
	out := make([]providerJSON, len(ps))
	for i, p := range ps {
		out[i] = toProviderJSON(p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// GET /api/v1/auth-providers/{id}
func (h *providersHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	p, err := h.svc.Get(r.Context(), id)
	if err != nil {
		h.writeError(w, err, "get provider")
		return
	}
	writeJSON(w, http.StatusOK, toProviderJSON(p))
}

// POST /api/v1/auth-providers
//
//	{kind: "ldap", name, preset?: active_directory|openldap, config: {...},
//	 bind_password?, enabled?, link_by_username?, position?}
func (h *providersHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in providerRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p, err := h.svc.Create(r.Context(), actorFrom(r), in.input())
	if err != nil {
		h.writeError(w, err, "create provider")
		return
	}
	w.Header().Set("Location", r.URL.Path+"/"+p.ID.String())
	writeJSON(w, http.StatusCreated, toProviderJSON(p))
}

// PATCH /api/v1/auth-providers/{id}
func (h *providersHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in providerRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p, err := h.svc.Update(r.Context(), actorFrom(r), id, in.input())
	if err != nil {
		h.writeError(w, err, "update provider")
		return
	}
	writeJSON(w, http.StatusOK, toProviderJSON(p))
}

// DELETE /api/v1/auth-providers/{id}
func (h *providersHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), actorFrom(r), id); err != nil {
		h.writeError(w, err, "delete provider")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/auth-providers/{id}/test  {username?}
//
// Connects with the saved settings and optionally looks someone up (no
// password), showing what sign-in would see: their DN and groups.
func (h *providersHandlers) test(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Username string `json:"username"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	res, err := h.svc.Test(r.Context(), id, in.Username)
	if err != nil {
		h.writeError(w, err, "test provider")
		return
	}
	out := map[string]any{"ok": res.OK, "error": nilIfEmpty(res.Error), "found": res.Found}
	if res.Found {
		out["user"] = map[string]any{
			"dn": res.DN, "subject": res.Identity.Subject, "username": res.Identity.Username,
			"display_name": res.Identity.DisplayName, "email": res.Identity.Email, "groups": res.Identity.Groups,
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
