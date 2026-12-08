// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakePinger struct{ err error }

func (f fakePinger) Ping(context.Context) error { return f.err }

func TestHealthEndpoints(t *testing.T) {
	secret := errors.New("dial tcp 10.0.0.5:5432: connection refused")
	tests := []struct {
		name       string
		method     string
		path       string
		dbErr      error
		wantStatus int
		wantBody   string
	}{
		{"healthz ok", http.MethodGet, "/healthz", nil, http.StatusOK, "ok\n"},
		{"healthz ignores db", http.MethodGet, "/healthz", secret, http.StatusOK, "ok\n"},
		{"readyz ok", http.MethodGet, "/readyz", nil, http.StatusOK, "ok\n"},
		{"readyz db down hides detail", http.MethodGet, "/readyz", secret, http.StatusServiceUnavailable, "database unavailable\n"},
		{"healthz wrong method", http.MethodPost, "/healthz", nil, http.StatusMethodNotAllowed, ""},
		{"unknown path", http.MethodGet, "/nope", nil, http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHandler(Deps{DB: fakePinger{tt.dbErr}, Log: slog.New(slog.DiscardHandler)})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			body, _ := io.ReadAll(rec.Body)
			if tt.wantBody != "" && string(body) != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
			if strings.Contains(string(body), "10.0.0.5") {
				t.Error("response leaks internal error detail")
			}
			for _, h := range []string{"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
				if rec.Header().Get(h) == "" {
					t.Errorf("missing security header %s", h)
				}
			}
		})
	}
}
