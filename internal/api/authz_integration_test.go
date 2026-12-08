// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/database"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/testutil/pgtest"
)

// The middleware against real Postgres: department isolation end to end.
func TestAuthzDepartmentIsolation(t *testing.T) {
	t.Parallel()
	pool := pgtest.New(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	if err := database.Migrate(ctx, pool, log); err != nil {
		t.Fatal(err)
	}
	store := rbac.NewStore(pool)
	if err := store.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}

	id := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	it, clientA, tech, client := id(), id(), id(), id()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES ($1, 'IT', 'it', 'IT'), ($2, 'Side work – Client A', 'client-a', 'CA')`, []any{it, clientA}},
		{`INSERT INTO users (id, username, display_name) VALUES ($1, 'tech', 'Tech'), ($2, 'client', 'Client')`, []any{tech, client}},
		{`INSERT INTO memberships (user_id, department_id, role_id) SELECT $1, $2, id FROM roles WHERE key = 'technician'`, []any{tech, it}},
		{`INSERT INTO memberships (user_id, department_id, role_id) SELECT $1, $2, id FROM roles WHERE key = 'requester'`, []any{client, clientA}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	tests := []struct {
		name string
		user uuid.UUID
		dept uuid.UUID
		perm rbac.Permission
		want int
	}{
		{"tech works IT tickets", tech, it, rbac.TicketNote, http.StatusOK},
		{"tech cannot see client department", tech, clientA, rbac.TicketReadOwn, http.StatusNotFound},
		{"client raises tickets in own department", client, clientA, rbac.TicketCreate, http.StatusOK},
		{"client cannot read internal notes", client, clientA, rbac.TicketReadInternal, http.StatusForbidden},
		{"client cannot see IT", client, it, rbac.TicketReadOwn, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &Authz{Resolver: store, Log: log, User: func(*http.Request) (uuid.UUID, bool) { return tt.user, true }}
			mux := http.NewServeMux()
			mux.Handle("GET /d/{dept}", a.Department(tt.perm, ok))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/d/"+tt.dept.String(), nil))
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}
