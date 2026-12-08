// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
)

type fakeResolver struct {
	perms rbac.Set
	err   error
	calls int
}

func (f *fakeResolver) PermissionsFor(context.Context, uuid.UUID, uuid.UUID) (rbac.Set, error) {
	f.calls++
	return f.perms, f.err
}

func (f *fakeResolver) GlobalPermissionsFor(context.Context, uuid.UUID) (rbac.Set, error) {
	f.calls++
	return f.perms, f.err
}

func TestAuthzDepartment(t *testing.T) {
	user, dept := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	requester := rbac.NewSet(rbac.TicketCreate, rbac.TicketReadOwn, rbac.TicketReplyOwn)
	technician := rbac.NewSet(rbac.TicketNote, rbac.TicketReply, rbac.TicketAssign)

	tests := []struct {
		name       string
		authed     bool
		deptPath   string
		perms      rbac.Set
		resErr     error
		require    rbac.Permission
		wantStatus int
		wantCalls  int
	}{
		{"unauthenticated", false, dept.String(), technician, nil, rbac.TicketRead, http.StatusUnauthorized, 0},
		{"malformed department id", true, "not-a-uuid", technician, nil, rbac.TicketRead, http.StatusNotFound, 0},
		{"unknown department", true, dept.String(), rbac.Set{}, rbac.ErrNotFound, rbac.TicketRead, http.StatusNotFound, 1},
		{"no access looks like not found", true, dept.String(), rbac.Set{}, nil, rbac.TicketReadOwn, http.StatusNotFound, 1},
		{"resolver failure fails closed", true, dept.String(), technician, errors.New("db down"), rbac.TicketRead, http.StatusInternalServerError, 1},
		{"requester cannot write notes", true, dept.String(), requester, nil, rbac.TicketNote, http.StatusForbidden, 1},
		{"requester cannot read internal", true, dept.String(), requester, nil, rbac.TicketReadInternal, http.StatusForbidden, 1},
		{"requester cannot read all tickets", true, dept.String(), requester, nil, rbac.TicketRead, http.StatusForbidden, 1},
		{"requester can raise tickets", true, dept.String(), requester, nil, rbac.TicketCreate, http.StatusOK, 1},
		{"technician can write notes", true, dept.String(), technician, nil, rbac.TicketNote, http.StatusOK, 1},
		{"implied permission is honoured", true, dept.String(), technician, nil, rbac.TicketReadInternal, http.StatusOK, 1},
		{"technician is not department admin", true, dept.String(), technician, nil, rbac.DeptAdmin, http.StatusForbidden, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := &fakeResolver{perms: tt.perms, err: tt.resErr}
			a := &Authz{
				Resolver: res,
				User:     func(*http.Request) (uuid.UUID, bool) { return user, tt.authed },
				Log:      slog.New(slog.DiscardHandler),
			}
			var got Scope
			var reached bool
			mux := http.NewServeMux()
			mux.Handle("GET /api/v1/departments/{dept}/x", a.Department(tt.require, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached = true
				got, _ = ScopeFrom(r.Context())
			})))

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/departments/"+tt.deptPath+"/x", nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if res.calls != tt.wantCalls {
				t.Errorf("resolver called %d times, want %d", res.calls, tt.wantCalls)
			}
			if reached != (tt.wantStatus == http.StatusOK) {
				t.Fatalf("handler reached = %v with status %d", reached, rec.Code)
			}
			if !reached {
				var p Problem
				if err := json.NewDecoder(rec.Body).Decode(&p); err != nil || p.Status != tt.wantStatus || p.Detail != "" {
					t.Errorf("bad problem body %+v (err %v)", p, err)
				}
				if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
					t.Errorf("Content-Type = %q", ct)
				}
				return
			}
			if got.UserID != user || got.DepartmentID != dept || !slices.Equal(got.Perms.List(), tt.perms.List()) {
				t.Errorf("scope = %+v", got)
			}
		})
	}
}

func TestAuthzDepartmentRejectsBadPermissionAtRegistration(t *testing.T) {
	for _, p := range []rbac.Permission{"ticket.raed", rbac.SystemAdmin, ""} {
		t.Run(string(p), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("Department(%q) did not panic", p)
				}
			}()
			(&Authz{}).Department(p, http.NotFoundHandler())
		})
	}
}

func TestScopeFromEmptyContext(t *testing.T) {
	if _, ok := ScopeFrom(context.Background()); ok {
		t.Error("ScopeFrom on empty context reported a scope")
	}
}

func TestAuthzGlobal(t *testing.T) {
	user := uuid.Must(uuid.NewV7())
	tests := []struct {
		name   string
		authed bool
		perms  rbac.Set
		resErr error
		want   int
	}{
		{"unauthenticated", false, rbac.NewSet(rbac.SystemAdmin), nil, http.StatusUnauthorized},
		{"deleted user", true, rbac.Set{}, rbac.ErrNotFound, http.StatusUnauthorized},
		{"resolver failure fails closed", true, rbac.NewSet(rbac.SystemAdmin), errors.New("db down"), http.StatusInternalServerError},
		{"no global roles", true, rbac.Set{}, nil, http.StatusForbidden},
		{"auditor is not an admin", true, rbac.NewSet(rbac.TicketRead, rbac.TicketReadInternal), nil, http.StatusForbidden},
		{"system admin", true, rbac.NewSet(rbac.SystemAdmin), nil, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &Authz{
				Resolver: &fakeResolver{perms: tt.perms, err: tt.resErr},
				User:     func(*http.Request) (uuid.UUID, bool) { return user, tt.authed },
				Log:      slog.New(slog.DiscardHandler),
			}
			rec := httptest.NewRecorder()
			a.Global(rbac.SystemAdmin, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
				ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/users", nil))
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestAuthzDepartmentAny(t *testing.T) {
	user, dept := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name  string
		perms rbac.Set
		want  int
	}{
		{"no access", rbac.Set{}, http.StatusNotFound},
		{"department admin with no ticket permissions", rbac.NewSet(rbac.DeptAdmin), http.StatusOK},
		{"requester", rbac.NewSet(rbac.TicketReadOwn), http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &Authz{Resolver: &fakeResolver{perms: tt.perms}, Log: slog.New(slog.DiscardHandler),
				User: func(*http.Request) (uuid.UUID, bool) { return user, true }}
			mux := http.NewServeMux()
			mux.Handle("GET /d/{dept}", a.DepartmentAny(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/d/"+dept.String(), nil))
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}
