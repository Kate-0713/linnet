// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package notify sends outbox events to the outside world: webhooks now,
// Matrix and email next (ADR 15, ADR 17).
package notify

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/notify/notifydb"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/validate"
)

// ErrNotFound means no such webhook in the department.
var ErrNotFound = errors.New("notify: not found")

// Event types a webhook can subscribe to.
var EventTypes = []string{
	"ticket.created", "ticket.updated", "ticket.assigned", "ticket.message_added",
	"sla.warning", "sla.breached",
}

// internalOnly are event types that are always internal, so a public
// webhook would never receive them.
var internalOnly = []string{"sla.warning", "sla.breached"}

// MaxWebhooks bounds a department's webhooks.
const MaxWebhooks = 20

// DB is what the service needs: queries plus transactions.
type DB interface {
	notifydb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service manages webhooks and sends to them.
type Service struct {
	db    DB
	q     *notifydb.Queries
	box   *secretbox.Box
	allow AllowList
	now   func() time.Time
}

// NewService returns a Service. allow gives the private networks webhooks
// may reach; now may be nil for the real clock.
func NewService(db DB, box *secretbox.Box, allow AllowList, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: notifydb.New(db), box: box, allow: allow, now: now}
}

// Webhook is a department's webhook. The secret is never returned except
// once, when made or rotated.
type Webhook struct {
	ID       uuid.UUID
	Name     string
	URL      string
	Events   []string
	Internal bool
	Active   bool
}

// WebhookInput is a new webhook or changes (nil: unchanged).
type WebhookInput struct {
	Name     *string
	URL      *string
	Events   *[]string
	Internal *bool
	Active   *bool
}

func toWebhook(r notifydb.Webhook) Webhook {
	return Webhook{ID: r.ID, Name: r.Name, URL: r.Url, Events: []string(r.Events), Internal: r.Internal, Active: r.Active}
}

func (s *Service) check(ctx context.Context, w *Webhook) error {
	f := validate.FieldErrors{}
	w.Name = strings.TrimSpace(w.Name)
	if !validate.NonBlank(w.Name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	w.URL = strings.TrimSpace(w.URL)
	u, err := url.Parse(w.URL)
	switch {
	case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Hostname() == "":
		f.Add("url", "must be an http:// or https:// address")
	case u.User != nil:
		f.Add("url", "can't contain a user name or password")
	case len(w.URL) > 2000:
		f.Add("url", "is too long")
	case u.Fragment != "":
		f.Add("url", "can't have a #fragment")
	default:
		allow, err := s.allow(ctx)
		if err != nil {
			return err
		}
		if !literalAllowed(u.Hostname(), allow) {
			f.Add("url", "is on a private or special network; a system admin can allow it under General settings")
		}
	}
	w.Events = dedupe(w.Events)
	if len(w.Events) == 0 {
		f.Add("events", "choose at least one event")
	}
	for _, e := range w.Events {
		if !slices.Contains(EventTypes, e) {
			f.Add("events", "unknown event "+e)
			break
		}
		if slices.Contains(internalOnly, e) && !w.Internal {
			f.Add("events", "SLA events are internal: only an internal webhook can receive them")
			break
		}
	}
	return f.Err()
}

func dedupe(xs []string) []string {
	out := []string{}
	for _, x := range xs {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func boxContext(id uuid.UUID) string { return "webhook:" + id.String() }

var nameUnique = validate.FieldErrors{"name": "is already used in this department"}

// Webhooks lists a department's webhooks.
func (s *Service) Webhooks(ctx context.Context, dept uuid.UUID) ([]Webhook, error) {
	rows, err := s.q.ListWebhooks(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list webhooks: %w", err)
	}
	out := make([]Webhook, len(rows))
	for i, r := range rows {
		out[i] = toWebhook(r)
	}
	return out, nil
}

// GetWebhook returns one of a department's webhooks.
func (s *Service) GetWebhook(ctx context.Context, dept, id uuid.UUID) (Webhook, error) {
	r, err := s.q.GetWebhook(ctx, notifydb.GetWebhookParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return Webhook{}, ErrNotFound
	}
	if err != nil {
		return Webhook{}, fmt.Errorf("get webhook: %w", err)
	}
	return toWebhook(r), nil
}

// CreateWebhook adds a webhook and returns its new signing secret, the
// only time it's shown.
func (s *Service) CreateWebhook(ctx context.Context, actor audit.Actor, dept uuid.UUID, in WebhookInput) (Webhook, string, error) {
	w := Webhook{ID: uuid.Must(uuid.NewV7()), Active: true}
	apply(&w, in)
	if err := s.check(ctx, &w); err != nil {
		return Webhook{}, "", err
	}
	secret := newSecret()
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		existing, err := q.ListWebhooks(ctx, dept)
		if err != nil {
			return err
		}
		if len(existing) >= MaxWebhooks {
			return validate.FieldErrors{"name": fmt.Sprintf("a department can have at most %d webhooks", MaxWebhooks)}
		}
		if err := q.InsertWebhook(ctx, notifydb.InsertWebhookParams{
			ID: w.ID, DepartmentID: dept, Name: w.Name, Kind: "generic", Url: w.URL,
			Secret: s.box.Seal([]byte(secret), boxContext(w.ID)), Events: store.StringList(w.Events),
			Internal: w.Internal, Active: w.Active,
		}); err != nil {
			if store.UniqueTarget(err) == "webhooks_dept_name_key" {
				return nameUnique
			}
			return fmt.Errorf("save webhook: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "webhook.created", TargetType: "department", TargetID: dept,
			Details: map[string]any{"webhook_id": w.ID, "name": w.Name, "url": redact(w.URL), "events": w.Events, "internal": w.Internal},
		})
	})
	if err != nil {
		return Webhook{}, "", err
	}
	return w, secret, nil
}

func apply(w *Webhook, in WebhookInput) {
	if in.Name != nil {
		w.Name = *in.Name
	}
	if in.URL != nil {
		w.URL = *in.URL
	}
	if in.Events != nil {
		w.Events = *in.Events
	}
	if in.Internal != nil {
		w.Internal = *in.Internal
	}
	if in.Active != nil {
		w.Active = *in.Active
	}
}

// redact drops the query string from a URL for logs: it may hold a token.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.RawQuery = ""
	return u.String()
}

// UpdateWebhook changes a webhook. Deliveries already queued keep going
// to it; the outbox re-checks internal/public before each attempt.
func (s *Service) UpdateWebhook(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, in WebhookInput) (Webhook, error) {
	var out Webhook
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.GetWebhook(ctx, notifydb.GetWebhookParams{ID: id, DepartmentID: dept})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load webhook: %w", err)
		}
		w := toWebhook(r)
		apply(&w, in)
		if err := s.check(ctx, &w); err != nil {
			return err
		}
		if err := q.UpdateWebhook(ctx, notifydb.UpdateWebhookParams{
			ID: id, DepartmentID: dept, Name: w.Name, Url: w.URL, Events: store.StringList(w.Events),
			Internal: w.Internal, Active: w.Active,
		}); err != nil {
			if store.UniqueTarget(err) == "webhooks_dept_name_key" {
				return nameUnique
			}
			return fmt.Errorf("save webhook: %w", err)
		}
		out = w
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "webhook.updated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"webhook_id": id, "name": w.Name, "url": redact(w.URL), "events": w.Events, "internal": w.Internal, "active": w.Active},
		})
	})
	return out, err
}

// RotateSecret gives a webhook a new signing secret and returns it.
func (s *Service) RotateSecret(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) (string, error) {
	secret := newSecret()
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.GetWebhook(ctx, notifydb.GetWebhookParams{ID: id, DepartmentID: dept}); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if err := q.SetWebhookSecret(ctx, notifydb.SetWebhookSecretParams{ID: id, DepartmentID: dept, Secret: s.box.Seal([]byte(secret), boxContext(id))}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "webhook.secret_rotated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"webhook_id": id},
		})
	})
	return secret, err
}

// DeleteWebhook removes a webhook. Queued deliveries to it fail as "gone".
func (s *Service) DeleteWebhook(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.DeleteWebhook(ctx, notifydb.DeleteWebhookParams{ID: id, DepartmentID: dept})
		if err != nil {
			return fmt.Errorf("delete webhook: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "webhook.deleted", TargetType: "department", TargetID: dept,
			Details: map[string]any{"webhook_id": id},
		})
	})
}

// Delivery is one attempt record, for the webhook's log.
type Delivery struct {
	EventID     uuid.UUID
	EventType   string
	Attempts    int
	State       string // pending, delivered, failed
	LastError   string
	CreatedAt   time.Time
	FinishedAt  *time.Time
	NextAttempt *time.Time
}

// Deliveries lists a webhook's recent deliveries.
func (s *Service) Deliveries(ctx context.Context, dept, id uuid.UUID) ([]Delivery, error) {
	if _, err := s.GetWebhook(ctx, dept, id); err != nil {
		return nil, err
	}
	rows, err := s.q.WebhookDeliveries(ctx, notifydb.WebhookDeliveriesParams{DepartmentID: dept, Sink: SinkKind, Target: id.String()})
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	out := make([]Delivery, len(rows))
	for i, r := range rows {
		d := Delivery{EventID: r.EventID, EventType: r.EventType, Attempts: int(r.Attempts), CreatedAt: r.CreatedAt}
		if r.LastError != nil {
			d.LastError = *r.LastError
		}
		switch {
		case r.DeliveredAt != nil:
			d.State, d.FinishedAt = "delivered", r.DeliveredAt
		case r.FailedAt != nil:
			d.State, d.FinishedAt = "failed", r.FailedAt
		default:
			d.State = "pending"
			n := r.NextAttemptAt
			d.NextAttempt = &n
		}
		out[i] = d
	}
	return out, nil
}

// Test sends a webhook.test event now, outside the outbox, and reports
// what happened.
func (s *Service) Test(ctx context.Context, dept, id uuid.UUID) (int, error) {
	r, err := s.q.GetWebhook(ctx, notifydb.GetWebhookParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	evID := uuid.Must(uuid.NewV7())
	body, _ := json.Marshal(map[string]any{
		"version": outbox.Version, "id": evID, "type": "webhook.test",
		"occurred_at": store.FormatTime(s.now()), "department_id": dept, "visibility": "public",
		"data": map[string]any{"webhook": map[string]any{"id": r.ID, "name": r.Name}},
	})
	return s.post(ctx, r, evID, "webhook.test", body)
}

// post sends one signed request and returns the HTTP status.
func (s *Service) post(ctx context.Context, w notifydb.Webhook, eventID uuid.UUID, eventType string, body []byte) (int, error) {
	secret, err := s.box.Open(w.Secret, boxContext(w.ID))
	if err != nil {
		return 0, outbox.Permanent(fmt.Errorf("can't read the webhook's secret: %w", err))
	}
	allow, err := s.allow(ctx)
	if err != nil {
		return 0, err
	}
	ts := s.now().Unix()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.Url, bytes.NewReader(body))
	if err != nil {
		return 0, outbox.Permanent(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Linnet-Webhook/1")
	req.Header.Set("X-Linnet-Event", eventType)
	req.Header.Set("X-Linnet-Delivery", eventID.String())
	req.Header.Set("X-Linnet-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-Signature", Sign(secret, ts, body))
	resp, err := newClient(allow).Do(req)
	if err != nil {
		if errors.Is(err, ErrBlocked) {
			return 0, outbox.Permanent(err)
		}
		return 0, err
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseRead))
	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		return c, nil
	case c >= 300 && c < 400:
		return c, outbox.Permanent(fmt.Errorf("HTTP %d: redirects aren't followed; use the final address", c))
	case c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500:
		return c, fmt.Errorf("HTTP %d: %s", c, short(snippet))
	default:
		return c, outbox.Permanent(fmt.Errorf("HTTP %d: %s", c, short(snippet)))
	}
}

func short(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
