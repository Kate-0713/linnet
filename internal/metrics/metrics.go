// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package metrics serves Prometheus metrics at /metrics (ADR 27): request
// counts and latencies kept in memory, and gauges read from the database
// at scrape time. The text format is written directly, with no client
// library.
package metrics

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kate-0713/linnet/internal/metrics/metricsdb"
)

// Buckets for request durations, in seconds.
var buckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

type reqKey struct{ method, route, code string }

type histo struct {
	counts []uint64 // per bucket, not cumulative; the last is +Inf
	sum    float64
	n      uint64
}

// Registry keeps the in-memory metrics.
type Registry struct {
	version string
	start   time.Time

	mu       sync.Mutex
	requests map[reqKey]uint64
	latency  map[string]*histo // by route
}

// New returns a Registry for this build.
func New(version string) *Registry {
	return &Registry{version: version, start: time.Now(), requests: map[reqKey]uint64{}, latency: map[string]*histo{}}
}

// Observe records one request. route is the matched pattern without its
// method ("/api/v1/tickets/{n}"), so label values stay few.
func (r *Registry) Observe(method, route string, code int, d time.Duration) {
	if route == "" {
		route = "unmatched"
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default:
		method = "other"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests[reqKey{method, route, strconv.Itoa(code)}]++
	h := r.latency[route]
	if h == nil {
		h = &histo{counts: make([]uint64, len(buckets)+1)}
		r.latency[route] = h
	}
	s := d.Seconds()
	i, _ := slices.BinarySearch(buckets, s)
	h.counts[i]++
	h.sum += s
	h.n++
}

// Write writes every metric in the Prometheus text format (0.0.4).
func (r *Registry) Write(ctx context.Context, w io.Writer, q *metricsdb.Queries, dbSize func(context.Context) (int64, error)) error {
	b := &writer{w: w}
	r.process(b)
	r.http(b)
	if err := gauges(ctx, b, q, dbSize); err != nil {
		return err
	}
	return b.err
}

func (r *Registry) process(b *writer) {
	b.help("linnet_build_info", "gauge", "The running build.")
	b.line("linnet_build_info", 1, "version", r.version, "goversion", runtime.Version())
	b.help("process_start_time_seconds", "gauge", "When the process started, in Unix seconds.")
	b.line("process_start_time_seconds", float64(r.start.UnixNano())/1e9)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.help("go_goroutines", "gauge", "Goroutines.")
	b.line("go_goroutines", float64(runtime.NumGoroutine()))
	b.help("go_memstats_heap_alloc_bytes", "gauge", "Heap bytes in use.")
	b.line("go_memstats_heap_alloc_bytes", float64(ms.HeapAlloc))
	b.help("go_memstats_sys_bytes", "gauge", "Bytes obtained from the system.")
	b.line("go_memstats_sys_bytes", float64(ms.Sys))
	b.help("go_gc_cycles_total", "counter", "Completed GC cycles.")
	b.line("go_gc_cycles_total", float64(ms.NumGC))
	if rss, ok := residentBytes(); ok {
		b.help("process_resident_memory_bytes", "gauge", "Resident memory (the spec's 150 MB idle target).")
		b.line("process_resident_memory_bytes", float64(rss))
	}
}

// residentBytes reads the RSS on Linux; elsewhere it's left out.
func residentBytes() (int64, bool) {
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(raw))
	if len(f) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return pages * int64(os.Getpagesize()), true
}

func (r *Registry) http(b *writer) {
	r.mu.Lock()
	keys := make([]reqKey, 0, len(r.requests))
	for k := range r.requests {
		keys = append(keys, k)
	}
	counts := make(map[reqKey]uint64, len(r.requests))
	for k, v := range r.requests {
		counts[k] = v
	}
	routes := make([]string, 0, len(r.latency))
	lat := make(map[string]histo, len(r.latency))
	for k, h := range r.latency {
		routes = append(routes, k)
		lat[k] = histo{counts: slices.Clone(h.counts), sum: h.sum, n: h.n}
	}
	r.mu.Unlock()

	slices.SortFunc(keys, func(a, b reqKey) int {
		return strings.Compare(a.route+" "+a.method+" "+a.code, b.route+" "+b.method+" "+b.code)
	})
	b.help("linnet_http_requests_total", "counter", "HTTP requests to the API, by matched route and status code.")
	for _, k := range keys {
		b.line("linnet_http_requests_total", float64(counts[k]), "method", k.method, "route", k.route, "code", k.code)
	}
	slices.Sort(routes)
	b.help("linnet_http_request_duration_seconds", "histogram", "API request durations, by matched route.")
	for _, route := range routes {
		h := lat[route]
		var cum uint64
		for i, le := range buckets {
			cum += h.counts[i]
			b.line("linnet_http_request_duration_seconds_bucket", float64(cum), "route", route, "le", formatFloat(le))
		}
		b.line("linnet_http_request_duration_seconds_bucket", float64(h.n), "route", route, "le", "+Inf")
		b.line("linnet_http_request_duration_seconds_sum", h.sum, "route", route)
		b.line("linnet_http_request_duration_seconds_count", float64(h.n), "route", route)
	}
}

func gauges(ctx context.Context, b *writer, q *metricsdb.Queries, dbSize func(context.Context) (int64, error)) error {
	tickets, err := q.TicketsByStatus(ctx)
	if err != nil {
		return fmt.Errorf("tickets: %w", err)
	}
	b.help("linnet_tickets", "gauge", "Tickets, by department and status.")
	for _, t := range tickets {
		b.line("linnet_tickets", float64(t.N), "department", t.Slug, "status", t.Status)
	}
	un, err := q.UnassignedOpen(ctx)
	if err != nil {
		return fmt.Errorf("unassigned: %w", err)
	}
	b.help("linnet_tickets_unassigned", "gauge", "New or open tickets with nobody assigned.")
	for _, t := range un {
		b.line("linnet_tickets_unassigned", float64(t.N), "department", t.Slug)
	}
	sla, err := q.SLABreachedOpen(ctx)
	if err != nil {
		return fmt.Errorf("sla: %w", err)
	}
	b.help("linnet_sla_breached", "gauge", "Unresolved tickets past an SLA target, by department and timer.")
	for _, t := range sla {
		b.line("linnet_sla_breached", float64(t.N), "department", t.Slug, "kind", t.Kind)
	}
	out, err := q.OutboxDeliveries(ctx)
	if err != nil {
		return fmt.Errorf("outbox: %w", err)
	}
	b.help("linnet_outbox_deliveries", "gauge", "Notification deliveries kept in the outbox, by sink and state.")
	for _, t := range out {
		b.line("linnet_outbox_deliveries", float64(t.N), "sink", t.Sink, "state", t.State)
	}
	oldest, err := q.OldestPendingDelivery(ctx)
	if err != nil {
		return fmt.Errorf("outbox age: %w", err)
	}
	age := 0.0
	if ts, err := time.Parse(time.RFC3339Nano, oldest); err == nil {
		age = math.Max(0, time.Since(ts).Seconds())
	}
	b.help("linnet_outbox_oldest_pending_seconds", "gauge", "Age of the oldest undelivered notification (0: none).")
	b.line("linnet_outbox_oldest_pending_seconds", age)
	inb, err := q.InboundErrors(ctx)
	if err != nil {
		return fmt.Errorf("inbound: %w", err)
	}
	b.help("linnet_inbound_errors", "gauge", "Active mailboxes and alert sources whose last check or request failed.")
	for _, t := range inb {
		b.line("linnet_inbound_errors", float64(t.N), "department", t.Slug, "kind", t.Kind)
	}
	firing, err := q.AlertsFiring(ctx)
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	b.help("linnet_alerts_firing", "gauge", "Monitoring alerts currently firing.")
	for _, t := range firing {
		b.line("linnet_alerts_firing", float64(t.N), "department", t.Slug)
	}
	users, err := q.ActiveUsers(ctx)
	if err != nil {
		return fmt.Errorf("users: %w", err)
	}
	b.help("linnet_users_active", "gauge", "Active accounts.")
	b.line("linnet_users_active", float64(users))
	sess, err := q.ActiveSessions(ctx, time.Now())
	if err != nil {
		return fmt.Errorf("sessions: %w", err)
	}
	b.help("linnet_sessions_active", "gauge", "Signed-in sessions that haven't expired.")
	b.line("linnet_sessions_active", float64(sess))
	bs, err := q.BackupState(ctx)
	if err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	b.help("linnet_backup_scheduled", "gauge", "Whether scheduled backups are on.")
	b.line("linnet_backup_scheduled", boolFloat(bs.Enabled))
	last := 0.0
	if ts, err := time.Parse(time.RFC3339Nano, bs.LastSuccess); err == nil {
		last = float64(ts.Unix())
	}
	b.help("linnet_backup_last_success_timestamp_seconds", "gauge", "When the last successful scheduled or manual backup finished (0: never).")
	b.line("linnet_backup_last_success_timestamp_seconds", last)
	if bs.LastOk >= 0 {
		b.help("linnet_backup_last_run_ok", "gauge", "Whether the last backup run reached every destination.")
		b.line("linnet_backup_last_run_ok", float64(bs.LastOk))
	}
	size, err := dbSize(ctx)
	if err != nil {
		return fmt.Errorf("database size: %w", err)
	}
	b.help("linnet_database_size_bytes", "gauge", "The SQLite database's size, without its WAL.")
	b.line("linnet_database_size_bytes", float64(size))
	return nil
}

// writer writes the text format, keeping the first error.
type writer struct {
	w   io.Writer
	err error
}

func (b *writer) help(name, typ, help string) {
	b.printf("# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

// line writes a sample; labels are name, value pairs.
func (b *writer) line(name string, v float64, labels ...string) {
	var sb strings.Builder
	sb.WriteString(name)
	if len(labels) > 0 {
		sb.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(labels[i] + `="` + escape(labels[i+1]) + `"`)
		}
		sb.WriteByte('}')
	}
	b.printf("%s %s\n", sb.String(), formatFloat(v))
}

func (b *writer) printf(format string, a ...any) {
	if b.err == nil {
		_, b.err = fmt.Fprintf(b.w, format, a...)
	}
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func escape(s string) string { return labelEscaper.Replace(s) }

func formatFloat(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case v == math.Trunc(v) && math.Abs(v) < 1e15:
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// Handler serves /metrics to a request with the scrape token. With no
// token set up, it's a 404, as if the endpoint didn't exist.
type Handler struct {
	Registry *Registry
	Queries  *metricsdb.Queries
	DBSize   func(context.Context) (int64, error)
	// Check reports whether tok is the scrape token, and whether metrics
	// are on at all.
	Check func(ctx context.Context, tok string) (ok, enabled bool, err error)
	Log   *slog.Logger
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	ok, enabled, err := h.Check(r.Context(), strings.TrimSpace(tok))
	switch {
	case err != nil:
		h.Log.Error("metrics: check token", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	case !enabled:
		http.NotFound(w, r)
		return
	case !ok:
		w.Header().Set("WWW-Authenticate", `Bearer realm="linnet-metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var sb strings.Builder
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := h.Registry.Write(ctx, &sb, h.Queries, h.DBSize); err != nil {
		h.Log.Error("metrics: collect", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	_, _ = io.WriteString(w, sb.String())
}

func boolFloat(v bool) float64 {
	if v {
		return 1
	}
	return 0
}
