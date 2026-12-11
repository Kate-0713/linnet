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

// Sink names in outbox deliveries.
const (
	SinkKind   = "webhook"
	MatrixSink = "matrix"
)

func sinkFor(kind string) string {
	if kind == KindMatrix {
		return MatrixSink
	}
	return SinkKind
}

// Sinks returns the outbox sinks: generic webhooks and Matrix rooms.
func (s *Service) Sinks() []outbox.Sink {
	return []outbox.Sink{webhookSink{s, KindGeneric}, webhookSink{s, KindMatrix}}
}

type webhookSink struct {
	s    *Service
	kind string
}

func (k webhookSink) Kind() string { return sinkFor(k.kind) }

// Routes: the department's active webhooks of this kind that want the type.
func (k webhookSink) Routes(ctx context.Context, e outbox.Event) ([]outbox.Route, error) {
	rows, err := k.s.q.RouteWebhooks(ctx, notifydb.RouteWebhooksParams{DepartmentID: e.DepartmentID, Kind: k.kind, EventType: e.Type})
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
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!w.Active || w.Kind != k.kind)) {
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

// Deliver sends the event: a signed POST, or a Matrix notice.
func (k webhookSink) Deliver(ctx context.Context, target string, e outbox.Event) error {
	w, err := k.load(ctx, target)
	if err != nil {
		return err
	}
	if w.DepartmentID != e.DepartmentID {
		return outbox.Permanent(errors.New("webhook belongs to another department")) // defence in depth
	}
	if k.kind == KindMatrix {
		return k.s.deliverMatrix(ctx, w, e)
	}
	_, err = k.s.post(ctx, w, e.ID, e.Type, e.Payload)
	return err
}
