// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package metrics

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/metrics/metricsdb"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
)

func TestHistogramAndLabels(t *testing.T) {
	r := New("v1.2.3")
	r.Observe("GET", "/api/v1/tickets", 200, 3*time.Millisecond)
	r.Observe("GET", "/api/v1/tickets", 200, 300*time.Millisecond)
	r.Observe("GET", "/api/v1/tickets", 200, 20*time.Second)
	r.Observe("BREW", "", 404, time.Millisecond)
	var b strings.Builder
	w := &writer{w: &b}
	r.http(w)
	out := b.String()
	for _, want := range []string{
		`linnet_http_requests_total{method="GET",route="/api/v1/tickets",code="200"} 3`,
		`linnet_http_requests_total{method="other",route="unmatched",code="404"} 1`,
		`linnet_http_request_duration_seconds_bucket{route="/api/v1/tickets",le="0.005"} 1`,
		`linnet_http_request_duration_seconds_bucket{route="/api/v1/tickets",le="0.25"} 1`,
		`linnet_http_request_duration_seconds_bucket{route="/api/v1/tickets",le="0.5"} 2`,
		`linnet_http_request_duration_seconds_bucket{route="/api/v1/tickets",le="10"} 2`,
		`linnet_http_request_duration_seconds_bucket{route="/api/v1/tickets",le="+Inf"} 3`,
		`linnet_http_request_duration_seconds_count{route="/api/v1/tickets"} 3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	b.Reset()
	w.line("x", 1.5, "a", "q\"uo\\te\nnl")
	if got := b.String(); got != "x{a=\"q\\\"uo\\\\te\\nnl\"} 1.5\n" {
		t.Errorf("escaping %q", got)
	}
}

func TestGauges(t *testing.T) {
	ctx := context.Background()
	db := storetest.New(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	it, old := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'Old', 'old', 'OLD')`, it, old)
	exec(`UPDATE departments SET archived_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE id = ?`, old)
	u := uuid.Must(uuid.NewV7())
	exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'u', 'u')`, u)
	for i, st := range []string{"new", "new", "open", "closed"} {
		for _, d := range []uuid.UUID{it, old} {
			closed := any(nil)
			if st == "closed" {
				closed = "2026-12-01T00:00:00.000000Z"
			}
			exec(`INSERT INTO tickets (id, department_id, number, title, requester_id, status, impact, urgency, priority, resolved_at, closed_at)
				VALUES (?, ?, ?, 't', ?, ?, 2, 2, 3, ?, ?)`, uuid.Must(uuid.NewV7()), d, i+1, u, st, closed, closed)
		}
	}
	var b strings.Builder
	err := New("v").Write(ctx, &b, metricsdb.New(db), db.Size)
	if err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		`linnet_tickets{department="it",status="new"} 2`,
		`linnet_tickets{department="it",status="closed"} 1`,
		`linnet_tickets_unassigned{department="it"} 3`,
		`linnet_users_active 1`,
		`linnet_outbox_oldest_pending_seconds 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, `department="old"`) {
		t.Error("archived department in metrics")
	}
}
