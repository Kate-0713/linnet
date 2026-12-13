// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// rolesHandlers manages roles and global role grants (system admins).
type rolesHandlers struct {
	rbac *rbac.Store
	log  *slog.Logger
}

type roleJSON struct {
	ID          string   `json:"id"`
	Key         string   `json:"key,omitempty"`
	Name        string   `json:"name"`
	Scope       string   `json:"scope"`
	Permissions []string `json:"permissions"`
	BuiltIn     bool     `json:"built_in"`
	Locked      bool     `json:"locked"`
	RequireMFA  bool     `json:"require_mfa"`
	// NewPermissions were added since this custom role was last reviewed.
	NewPermissions []string `json:"new_permissions"`
}

func toRoleJSON(x rbac.Role) roleJSON {
	return roleJSON{
		ID: x.ID.String(), Key: x.Key, Name: x.Name, Scope: string(x.Scope), Permissions: toStrings(x.Permissions),
		BuiltIn: x.BuiltIn, Locked: x.Locked, RequireMFA: x.RequireMFA,
		NewPermissions: toStrings(x.NewPermissions),
	}
}

func toStrings(in []rbac.Permission) []string {
	out := make([]string, len(in))
	for i, p := range in {
		out[i] = string(p)
	}
	return out
}

func toPermissions(in []string) []rbac.Permission {
	out := make([]rbac.Permission, len(in))
	for i, p := range in {
		out[i] = rbac.Permission(p)
	}
	return out
}

func (h *rolesHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, rbac.ErrInvalidPermissions):
		writeValidation(w, validate.FieldErrors{"permissions": trimPrefix(err.Error(), rbac.ErrInvalidPermissions.Error()+": ")})
	case errors.Is(err, rbac.ErrRoleNameTaken):
		writeValidation(w, validate.FieldErrors{"name": "is already used by another role"})
	case errors.Is(err, rbac.ErrRoleNotFound), errors.Is(err, rbac.ErrUserNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, rbac.ErrRoleLocked), errors.Is(err, rbac.ErrBuiltinRole), errors.Is(err, rbac.ErrRoleInUse),
		errors.Is(err, rbac.ErrSelf), errors.Is(err, rbac.ErrLastAdmin):
		writeProblem(w, http.StatusConflict, trimPrefix(err.Error(), "rbac: "))
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/roles   (any signed-in user: department admins pick roles)
func (h *rolesHandlers) list(w http.ResponseWriter, r *http.Request) {
	if _, ok := requirePrincipal(w, r); !ok {
		return
	}
	rs, err := h.rbac.ListRoles(r.Context())
	if err != nil {
		h.writeError(w, err, "list roles")
		return
	}
	out := make([]roleJSON, len(rs))
	for i, x := range rs {
		out[i] = toRoleJSON(x)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type permissionJSON struct {
	Name    string   `json:"name"`
	Scope   string   `json:"scope"`
	Implies []string `json:"implies"`
}

// GET /api/v1/permissions   (system admins: the role editor)
//
// Every permission with its scope and the permissions it grants directly,
// so the editor never needs its own copy of the rules.
func (h *rolesHandlers) permissions(w http.ResponseWriter, _ *http.Request) {
	all := rbac.All()
	out := make([]permissionJSON, len(all))
	for i, p := range all {
		imp := p.Implies()
		names := make([]string, len(imp))
		for j, q := range imp {
			names[j] = string(q)
		}
		out[i] = permissionJSON{Name: string(p), Scope: string(p.Scope()), Implies: names}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type createRoleRequest struct {
	Name        string   `json:"name"`
	Scope       string   `json:"scope"`
	Permissions []string `json:"permissions"`
	RequireMFA  bool     `json:"require_mfa"`
}

// POST /api/v1/roles  {name, scope, permissions, require_mfa?}
//
// To clone a role, send its permissions under a new name.
func (h *rolesHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in createRoleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.rbac.CreateRole(r.Context(), actorFrom(r), in.Name, rbac.Scope(in.Scope), toPermissions(in.Permissions), in.RequireMFA)
	if err != nil {
		h.writeError(w, err, "create role")
		return
	}
	w.Header().Set("Location", "/api/v1/roles/"+x.ID.String())
	writeJSON(w, http.StatusCreated, toRoleJSON(x))
}

type updateRoleRequest struct {
	Name        *string   `json:"name"`
	Permissions *[]string `json:"permissions"`
	RequireMFA  *bool     `json:"require_mfa"`
}

// PATCH /api/v1/roles/{id}  {name?, permissions?, require_mfa?}
//
// System admin's name and permissions are locked; require_mfa can change
// on every role.
func (h *rolesHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in updateRoleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	cur, err := h.rbac.GetRole(r.Context(), id)
	if err != nil {
		h.writeError(w, err, "get role")
		return
	}
	actor := actorFrom(r)
	if in.Name != nil || in.Permissions != nil {
		name, perms := cur.Name, cur.Permissions
		if in.Name != nil {
			name = *in.Name
		}
		if in.Permissions != nil {
			perms = toPermissions(*in.Permissions)
		}
		if err := h.rbac.UpdateRole(r.Context(), actor, id, name, perms); err != nil {
			h.writeError(w, err, "update role")
			return
		}
	}
	if in.RequireMFA != nil && *in.RequireMFA != cur.RequireMFA {
		if err := h.rbac.SetRequireMFA(r.Context(), actor, id, *in.RequireMFA); err != nil {
			h.writeError(w, err, "set require_mfa")
			return
		}
	}
	x, err := h.rbac.GetRole(r.Context(), id)
	if err != nil {
		h.writeError(w, err, "get role")
		return
	}
	writeJSON(w, http.StatusOK, toRoleJSON(x))
}

type reviewRoleRequest struct {
	Add     []string `json:"add"`
	Dismiss []string `json:"dismiss"`
}

// POST /api/v1/roles/{id}/review  {add, dismiss}
//
// Decides on a custom role's new permissions.
func (h *rolesHandlers) review(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in reviewRoleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.rbac.ReviewRole(r.Context(), actorFrom(r), id, toPermissions(in.Add), toPermissions(in.Dismiss)); err != nil {
		h.writeError(w, err, "review role")
		return
	}
	x, err := h.rbac.GetRole(r.Context(), id)
	if err != nil {
		h.writeError(w, err, "get role")
		return
	}
	writeJSON(w, http.StatusOK, toRoleJSON(x))
}

// DELETE /api/v1/roles/{id}   (custom roles nobody holds)
func (h *rolesHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.rbac.DeleteRole(r.Context(), actorFrom(r), id); err != nil {
		h.writeError(w, err, "delete role")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PUT and DELETE /api/v1/users/{id}/global-roles/{role}
func (h *rolesHandlers) setGlobalRole(grant bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := pathUUID(w, r, "id")
		if !ok {
			return
		}
		role, ok := pathUUID(w, r, "role")
		if !ok {
			return
		}
		var err error
		if grant {
			err = h.rbac.GrantGlobalRole(r.Context(), actorFrom(r), user, role)
		} else {
			err = h.rbac.RevokeGlobalRole(r.Context(), actorFrom(r), user, role)
		}
		if err != nil {
			h.writeError(w, err, "change global role")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
