// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/notify/notifydb"
	"github.com/kate-0713/linnet/internal/outbox"
)

// SinkKind is the webhook sink's name in outbox deliveries.
const SinkKind = "webhook"

// Sink returns the outbox sink for generic webhooks.
func (s *Service) Sink() outbox.Sink { return webhookSink{s} }

type webhookSink struct{ s *Service }

func (webhookSink) Kind() string { return SinkKind }

// Routes: the department's active generic webhooks that want this type.
func (k webhookSink) Routes(ctx context.Context, e outbox.Event) ([]outbox.Route, error) {
	rows, err := k.s.q.RouteWebhooks(ctx, notifydb.RouteWebhooksParams{DepartmentID: e.DepartmentID, Kind: "generic", EventType: e.Type})
	if err != nil {
		return nil, err
	}
	out := make([]outbox.Route, len(rows))
	for i, r := range rows {
		out[i] = outbox.Route{Target: r.ID.String(), Internal: r.Internal}
	}
	return out, nil
}

func (k webhookSink) load(ctx context.Context, target string) (notifydb.Webhook, error) {
	id, err := uuid.Parse(target)
	if err != nil {
		return notifydb.Webhook{}, outbox.ErrGone
	}
	w, err := k.s.q.WebhookByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !w.Active) {
		return notifydb.Webhook{}, outbox.ErrGone
	}
	return w, err
}

// Lookup: gone once deleted or deactivated; Internal as it is now.
func (k webhookSink) Lookup(ctx context.Context, target string) (outbox.Route, error) {
	w, err := k.load(ctx, target)
	if err != nil {
		return outbox.Route{}, err
	}
	return outbox.Route{Target: target, Internal: w.Internal}, nil
}

// Deliver POSTs the event's envelope, signed.
func (k webhookSink) Deliver(ctx context.Context, target string, e outbox.Event) error {
	w, err := k.load(ctx, target)
	if err != nil {
		return err
	}
	if w.DepartmentID != e.DepartmentID {
		return outbox.Permanent(errors.New("webhook belongs to another department")) // defence in depth
	}
	_, err = k.s.post(ctx, w, e.ID, e.Type, e.Payload)
	return err
}
