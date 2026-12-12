// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
)

// DeptPathValue is the path wildcard that carries the department ID in
// every department-scoped route, e.g. /api/v1/departments/{dept}/tickets.
const DeptPathValue = "dept"

// PermissionResolver resolves a user's permissions in a department and
// instance-wide. *rbac.Store implements it.
type PermissionResolver interface {
	PermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (rbac.Set, error)
	GlobalPermissionsFor(ctx context.Context, userID uuid.UUID) (rbac.Set, error)
}

// UserFunc returns the authenticated user for a request. The session and
// API-token middleware will provide it; until then it is injected.
type UserFunc func(*http.Request) (uuid.UUID, bool)

// Scope is the resolved access for one request in one department.
// Repositories for department-scoped data take Scope.DepartmentID as a
// required argument.
type Scope struct {
	UserID       uuid.UUID
	DepartmentID uuid.UUID
	Perms        rbac.Set
}

type scopeKey struct{}

// ScopeFrom returns the department scope set by Authz.Department.
func ScopeFrom(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(scopeKey{}).(Scope)
	return s, ok
}

// Authz is the one place department permissions are resolved.
type Authz struct {
	Resolver PermissionResolver
	User     UserFunc
	Log      *slog.Logger
}

// Department wraps a department-scoped handler. It resolves the caller's
// permissions in the {dept} department once, requires perm, and puts the
// Scope in the request context. Every department route is registered
// through it, so a route cannot exist without a permission check.
//
// Responses:
//   - 401 if there is no authenticated user;
//   - 404 if the department does not exist or the caller has no access to
//     it at all, so department IDs cannot be probed;
//   - 403 if the caller has some access but lacks perm.
//
// Handlers then make finer checks (own ticket versus any ticket) against
// Scope.Perms.
func (a *Authz) Department(perm rbac.Permission, next http.Handler) http.Handler {
	if !perm.Known() || perm.Scope() != rbac.ScopeDepartment {
		// A typo here must stop the server from starting, not fail open.
		panic("api: Department needs a known department permission, got " + string(perm))
	}
	return a.department(perm, next)
}

// DepartmentAny is Department for routes any member may use (department
// details, its categories): it requires some access to {dept}, nothing
// more.
func (a *Authz) DepartmentAny(next http.Handler) http.Handler {
	return a.department("", next)
}

func (a *Authz) department(perm rbac.Permission, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, ok := a.User(r)
		if !ok {
			writeProblem(w, http.StatusUnauthorized, "")
			return
		}
		deptID, err := uuid.Parse(r.PathValue(DeptPathValue))
		if err != nil {
			writeProblem(w, http.StatusNotFound, "")
			return
		}
		perms, err := a.Resolver.PermissionsFor(r.Context(), userID, deptID)
		p, _ := PrincipalFrom(r.Context())
		limited := p.limit(perms)
		switch {
		case errors.Is(err, rbac.ErrNotFound):
			writeProblem(w, http.StatusNotFound, "")
			return
		case err != nil:
			a.Log.Error("resolve permissions", "err", err, "user_id", userID, "department_id", deptID)
			writeProblem(w, http.StatusInternalServerError, "")
			return
		case perms.Empty():
			writeProblem(w, http.StatusNotFound, "")
			return
		case limited.Empty() || (perm != "" && !limited.Has(perm)):
			if perm == "" || perms.Has(perm) {
				writeProblem(w, http.StatusForbidden, "the API token's scopes don't allow this")
				return
			}
			writeProblem(w, http.StatusForbidden, "")
			return
		}
		ctx := context.WithValue(r.Context(), scopeKey{}, Scope{UserID: userID, DepartmentID: deptID, Perms: limited})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Global wraps an instance-wide handler (user management, departments,
// auth providers) and requires perm from the caller's global roles.
// Unlike Department it answers 403, since these routes don't name a
// resource whose existence could leak.
func (a *Authz) Global(perm rbac.Permission, next http.Handler) http.Handler {
	if !perm.Known() {
		panic("api: Global needs a known permission, got " + string(perm))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, ok := a.User(r)
		if !ok {
			writeProblem(w, http.StatusUnauthorized, "")
			return
		}
		perms, err := a.Resolver.GlobalPermissionsFor(r.Context(), userID)
		p, _ := PrincipalFrom(r.Context())
		switch {
		case errors.Is(err, rbac.ErrNotFound):
			writeProblem(w, http.StatusUnauthorized, "")
			return
		case err != nil:
			a.Log.Error("resolve global permissions", "err", err, "user_id", userID)
			writeProblem(w, http.StatusInternalServerError, "")
			return
		case !perms.Has(perm):
			writeProblem(w, http.StatusForbidden, "")
			return
		case !p.limit(perms).Has(perm):
			writeProblem(w, http.StatusForbidden, "the API token's scopes don't allow this")
			return
		}
		next.ServeHTTP(w, r)
	})
}
