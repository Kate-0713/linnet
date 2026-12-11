// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/outbox/outboxdb"
)

// DB is what the Dispatcher needs: queries plus transactions.
type DB interface {
	outboxdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Config tunes the Dispatcher. Zero values take the defaults (ADR 15).
type Config struct {
	PollInterval   time.Duration // 2s: how often to look for work
	BatchSize      int           // 100: events or deliveries per pass
	Workers        int           // 4: deliveries attempted in parallel
	AttemptTimeout time.Duration // 30s: per delivery attempt
	Lease          time.Duration // 2m: how long a claimed delivery is held; > AttemptTimeout
	BaseBackoff    time.Duration // 30s: delay after the first failure, doubling
	MaxBackoff     time.Duration // 1h: cap on the delay
	MaxAge         time.Duration // 24h: give up this long after the event
	Retention      time.Duration // 30 days: keep finished events this long
	PruneInterval  time.Duration // 1h

	// For tests.
	Now    func() time.Time
	Jitter func() float64 // in [-1, 1); scales the backoff by ±20%
}

func (c Config) withDefaults() Config {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.PollInterval, 2*time.Second)
	def(&c.AttemptTimeout, 30*time.Second)
	def(&c.Lease, 2*time.Minute)
	def(&c.BaseBackoff, 30*time.Second)
	def(&c.MaxBackoff, time.Hour)
	def(&c.MaxAge, 24*time.Hour)
	def(&c.Retention, 30*24*time.Hour)
	def(&c.PruneInterval, time.Hour)
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.Lease <= c.AttemptTimeout {
		c.Lease = 2 * c.AttemptTimeout
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Jitter == nil {
		c.Jitter = func() float64 { return rand.Float64()*2 - 1 } //nolint:gosec // retry jitter, not a secret
	}
	return c
}

// Dispatcher fans published events out to sinks and delivers them. Run
// exactly one per database; the instance lock already guarantees one
// process.
type Dispatcher struct {
	db    DB
	q     *outboxdb.Queries
	cfg   Config
	log   *slog.Logger
	sinks map[string]Sink

	mu        sync.Mutex
	lastPrune time.Time
}

// NewDispatcher returns a Dispatcher with no sinks. log may be nil.
func NewDispatcher(db DB, cfg Config, log *slog.Logger) *Dispatcher {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Dispatcher{db: db, q: outboxdb.New(db), cfg: cfg.withDefaults(), log: log, sinks: map[string]Sink{}}
}

// Register adds a sink. Call it before Run; it panics on a bad or
// duplicate kind, which is a programming error.
func (d *Dispatcher) Register(s Sink) {
	k := s.Kind()
	if !kindRE.MatchString(k) {
		panic(fmt.Sprintf("outbox: bad sink kind %q", k))
	}
	if _, dup := d.sinks[k]; dup {
		panic(fmt.Sprintf("outbox: sink %q registered twice", k))
	}
	d.sinks[k] = s
}

// Result counts what one pass did.
type Result struct {
	Dispatched int // events fanned out
	Delivered  int
	Retrying   int
	Failed     int // gave up
	Pruned     int64
}

func (r Result) busy() bool {
	return r.Dispatched+r.Delivered+r.Retrying+r.Failed > 0 || r.Pruned > 0
}

// Run works until ctx ends: a pass straight away, then every PollInterval.
func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(d.cfg.PollInterval)
	defer t.Stop()
	for {
		res, err := d.RunOnce(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			d.log.Warn("outbox", "err", err)
		case res.Failed > 0 || res.Pruned > 0:
			d.log.Info("outbox", "dispatched", res.Dispatched, "delivered", res.Delivered,
				"retrying", res.Retrying, "failed", res.Failed, "pruned", res.Pruned)
		case res.busy():
			d.log.Debug("outbox", "dispatched", res.Dispatched, "delivered", res.Delivered, "retrying", res.Retrying)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce fans out pending events, delivers what's due, and prunes if a
// PruneInterval has passed since the last prune. It returns the first
// error but still attempts every step.
func (d *Dispatcher) RunOnce(ctx context.Context) (Result, error) {
	var res Result
	var errs []error
	n, err := d.FanOut(ctx)
	res.Dispatched = n
	errs = append(errs, err)

	dr, err := d.Deliver(ctx)
	res.Delivered, res.Retrying, res.Failed = dr.Delivered, dr.Retrying, dr.Failed
	errs = append(errs, err)

	d.mu.Lock()
	due := d.cfg.Now().Sub(d.lastPrune) >= d.cfg.PruneInterval
	d.mu.Unlock()
	if due {
		pruned, err := d.Prune(ctx)
		res.Pruned = pruned
		errs = append(errs, err)
		if err == nil {
			d.mu.Lock()
			d.lastPrune = d.cfg.Now()
			d.mu.Unlock()
		}
	}
	return res, errors.Join(errs...)
}

// FanOut creates a delivery for every target that wants each pending
// event, and marks the events dispatched. An internal event gets no
// delivery for a non-internal target.
func (d *Dispatcher) FanOut(ctx context.Context) (int, error) {
	rows, err := d.q.PendingEvents(ctx, int64(d.cfg.BatchSize))
	if err != nil {
		return 0, fmt.Errorf("pending events: %w", err)
	}
	n := 0
	for _, r := range rows {
		ev := eventFrom(r.ID, r.Type, r.DepartmentID, r.Visibility, r.CreatedAt, r.Payload)
		type delivery struct {
			sink string
			r    Route
		}
		var ds []delivery
		for kind, s := range d.sinks {
			routes, err := s.Routes(ctx, ev)
			if err != nil {
				// Configuration couldn't be read: leave the event pending
				// and try the whole pass again later.
				return n, fmt.Errorf("route %s via %s: %w", ev.ID, kind, err)
			}
			for _, rt := range routes {
				if rt.Target == "" || len(rt.Target) > maxTargetLen {
					d.log.Error("outbox: sink returned a bad target; skipped", "sink", kind, "target", rt.Target)
					continue
				}
				if !allowed(ev, rt) {
					continue
				}
				ds = append(ds, delivery{kind, rt})
			}
		}
		now := d.cfg.Now()
		err := d.db.InTx(ctx, func(tx *sql.Tx) error {
			q := d.q.WithTx(tx)
			for _, x := range ds {
				if err := q.InsertDelivery(ctx, outboxdb.InsertDeliveryParams{
					ID: uuid.Must(uuid.NewV7()), EventID: ev.ID, DepartmentID: ev.DepartmentID,
					Sink: x.sink, Target: x.r.Target,
					NextAttemptAt: now, ExpiresAt: ev.CreatedAt.Add(d.cfg.MaxAge),
				}); err != nil {
					return fmt.Errorf("insert delivery: %w", err)
				}
			}
			return q.MarkDispatched(ctx, outboxdb.MarkDispatchedParams{DispatchedAt: &now, ID: ev.ID})
		})
		if err != nil {
			return n, fmt.Errorf("dispatch %s: %w", ev.ID, err)
		}
		n++
	}
	return n, nil
}

// allowed is the visibility rule: internal events only go to internal
// targets.
func allowed(e Event, r Route) bool {
	return e.Visibility == Public || r.Internal
}

// Deliver attempts every due delivery, up to Workers at a time, and
// records each outcome.
func (d *Dispatcher) Deliver(ctx context.Context) (Result, error) {
	now := d.cfg.Now()
	due, err := d.q.DueDeliveries(ctx, outboxdb.DueDeliveriesParams{Now: now, MaxRows: int64(d.cfg.BatchSize)})
	if err != nil {
		return Result{}, fmt.Errorf("due deliveries: %w", err)
	}
	if len(due) == 0 {
		return Result{}, nil
	}
	// Claim them all in one short transaction, then deliver outside it.
	var claimed []outboxdb.DueDeliveriesRow
	err = d.db.InTx(ctx, func(tx *sql.Tx) error {
		q := d.q.WithTx(tx)
		for _, r := range due {
			n, err := q.ClaimDelivery(ctx, outboxdb.ClaimDeliveryParams{ID: r.ID, Now: now, LeaseUntil: now.Add(d.cfg.Lease)})
			if err != nil {
				return err
			}
			if n == 1 {
				r.Attempts++
				claimed = append(claimed, r)
			}
		}
		return nil
	})
	if err != nil {
		return Result{}, fmt.Errorf("claim deliveries: %w", err)
	}

	var (
		mu   sync.Mutex
		res  Result
		errs []error
		wg   sync.WaitGroup
		sem  = make(chan struct{}, d.cfg.Workers)
	)
	for _, r := range claimed {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			out, err := d.attempt(ctx, r)
			mu.Lock()
			defer mu.Unlock()
			switch out {
			case delivered:
				res.Delivered++
			case retrying:
				res.Retrying++
			case failed:
				res.Failed++
			}
			if err != nil {
				errs = append(errs, err)
			}
		}()
	}
	wg.Wait()
	return res, errors.Join(errs...)
}

type outcome int

const (
	unrecorded outcome = iota
	delivered
	retrying
	failed
)

// attempt makes one delivery attempt and records the outcome. Its error
// is only for failures to record; delivery errors go in last_error.
func (d *Dispatcher) attempt(ctx context.Context, r outboxdb.DueDeliveriesRow) (outcome, error) {
	if d.cfg.Now().After(r.ExpiresAt) {
		return d.fail(ctx, r, errors.New("expired before it could be delivered"))
	}
	row, err := d.q.GetEvent(ctx, r.EventID)
	if err != nil {
		return d.retry(ctx, r, fmt.Errorf("load event: %w", err))
	}
	ev := eventFrom(row.ID, row.Type, row.DepartmentID, row.Visibility, row.CreatedAt, row.Payload)
	sink, ok := d.sinks[r.Sink]
	if !ok {
		return d.fail(ctx, r, fmt.Errorf("no %q sink is registered", r.Sink))
	}
	route, err := sink.Lookup(ctx, r.Target)
	switch {
	case errors.Is(err, ErrGone):
		return d.fail(ctx, r, errors.New("target removed or disabled"))
	case err != nil:
		return d.retry(ctx, r, fmt.Errorf("look up target: %w", err))
	case !allowed(ev, route):
		// The target was internal at fan-out and isn't now.
		return d.fail(ctx, r, errors.New("internal event; target is no longer internal"))
	}

	actx, cancel := context.WithTimeout(ctx, d.cfg.AttemptTimeout)
	err = deliverSafely(actx, sink, r.Target, ev)
	cancel()
	switch {
	case err == nil:
		now := d.cfg.Now()
		if err := d.q.MarkDelivered(ctx, outboxdb.MarkDeliveredParams{DeliveredAt: &now, ID: r.ID}); err != nil {
			return unrecorded, fmt.Errorf("record delivery %s: %w", r.ID, err)
		}
		return delivered, nil
	case ctx.Err() != nil:
		// Shutting down: leave it leased; it's retried after the lease.
		return unrecorded, nil
	case IsPermanent(err):
		return d.fail(ctx, r, err)
	default:
		return d.retry(ctx, r, err)
	}
}

// deliverSafely turns a panicking sink into an error, so one bad sink
// can't take the server down.
func deliverSafely(ctx context.Context, s Sink, target string, e Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("sink panicked: %v", p)
		}
	}()
	return s.Deliver(ctx, target, e)
}

func (d *Dispatcher) retry(ctx context.Context, r outboxdb.DueDeliveriesRow, cause error) (outcome, error) {
	next := d.cfg.Now().Add(d.backoff(r.Attempts))
	if next.After(r.ExpiresAt) {
		return d.fail(ctx, r, fmt.Errorf("gave up after %d attempts: %w", r.Attempts, cause))
	}
	msg := errText(cause)
	if err := d.q.MarkRetry(ctx, outboxdb.MarkRetryParams{NextAttemptAt: next, LastError: &msg, ID: r.ID}); err != nil {
		return unrecorded, fmt.Errorf("record retry %s: %w", r.ID, err)
	}
	return retrying, nil
}

func (d *Dispatcher) fail(ctx context.Context, r outboxdb.DueDeliveriesRow, cause error) (outcome, error) {
	now := d.cfg.Now()
	msg := errText(cause)
	if err := d.q.MarkFailed(ctx, outboxdb.MarkFailedParams{FailedAt: &now, LastError: &msg, ID: r.ID}); err != nil {
		return unrecorded, fmt.Errorf("record failure %s: %w", r.ID, err)
	}
	d.log.Warn("outbox: delivery failed", "delivery", r.ID, "event", r.EventID, "sink", r.Sink,
		"target", r.Target, "attempts", r.Attempts, "err", msg)
	return failed, nil
}

// backoff is the delay after the nth failed attempt (n >= 1):
// BaseBackoff doubling, capped at MaxBackoff, ±20% jitter.
func (d *Dispatcher) backoff(n int64) time.Duration {
	if n < 1 {
		n = 1
	}
	b := float64(d.cfg.BaseBackoff) * math.Pow(2, float64(n-1))
	b = math.Min(b, float64(d.cfg.MaxBackoff))
	j := d.cfg.Jitter()
	return time.Duration(b * (1 + 0.2*j))
}

// errText fits an error into last_error (at most 1000 characters).
func errText(err error) string {
	s := err.Error()
	if utf8.RuneCountInString(s) <= 1000 {
		return s
	}
	r := []rune(s)
	return string(r[:997]) + "..."
}

// Prune deletes events older than Retention whose deliveries have all
// finished.
func (d *Dispatcher) Prune(ctx context.Context) (int64, error) {
	n, err := d.q.PruneEvents(ctx, d.cfg.Now().Add(-d.cfg.Retention))
	if err != nil {
		return 0, fmt.Errorf("prune outbox: %w", err)
	}
	return n, nil
}

// Stats counts deliveries still pending and those that gave up (still
// within retention).
type Stats struct {
	Pending, Failed int64
}

// Stats returns the current delivery counts.
func (d *Dispatcher) Stats(ctx context.Context) (Stats, error) {
	r, err := d.q.CountDeliveries(ctx)
	if err != nil {
		return Stats{}, err
	}
	return Stats{Pending: r.Pending, Failed: r.Failed}, nil
}

func eventFrom(id uuid.UUID, typ string, dept uuid.UUID, vis string, created time.Time, payload []byte) Event {
	return Event{
		ID: id, Type: typ, DepartmentID: dept, Visibility: Visibility(vis), CreatedAt: created,
		Payload: json.RawMessage(payload),
	}
}
