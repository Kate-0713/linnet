-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- The outbox (ADR 15). These queries serve the dispatcher, which works
-- across departments; anything listing outbox rows for a person must
-- filter by department_id (ADR 3).

-- name: InsertEvent :exec
INSERT INTO outbox_events (id, department_id, type, visibility, payload, created_at)
VALUES (@id, @department_id, @type, @visibility, @payload, @created_at);

-- name: PendingEvents :many
SELECT id, department_id, type, visibility, payload, created_at
FROM outbox_events
WHERE dispatched_at IS NULL
ORDER BY id
LIMIT @max_rows;

-- name: GetEvent :one
SELECT id, department_id, type, visibility, payload, created_at
FROM outbox_events
WHERE id = @id;

-- name: MarkDispatched :exec
UPDATE outbox_events SET dispatched_at = @dispatched_at WHERE id = @id AND dispatched_at IS NULL;

-- name: InsertDelivery :exec
INSERT INTO outbox_deliveries (id, event_id, department_id, sink, target, next_attempt_at, expires_at)
VALUES (@id, @event_id, @department_id, @sink, @target, @next_attempt_at, @expires_at)
ON CONFLICT (event_id, sink, target) DO NOTHING;

-- name: DueDeliveries :many
SELECT id, event_id, sink, target, attempts, expires_at
FROM outbox_deliveries
WHERE delivered_at IS NULL AND failed_at IS NULL AND next_attempt_at <= @now
ORDER BY next_attempt_at, id
LIMIT @max_rows;

-- name: ClaimDelivery :execrows
-- Counts the attempt and leases the delivery: if the process dies while
-- delivering, it's retried once the lease runs out.
UPDATE outbox_deliveries
SET attempts = attempts + 1, next_attempt_at = @lease_until
WHERE id = @id AND delivered_at IS NULL AND failed_at IS NULL AND next_attempt_at <= @now;

-- name: MarkDelivered :exec
UPDATE outbox_deliveries SET delivered_at = @delivered_at, last_error = NULL WHERE id = @id;

-- name: MarkRetry :exec
UPDATE outbox_deliveries SET next_attempt_at = @next_attempt_at, last_error = @last_error WHERE id = @id;

-- name: MarkFailed :exec
UPDATE outbox_deliveries SET failed_at = @failed_at, last_error = @last_error WHERE id = @id;

-- name: PruneEvents :execrows
-- Events past retention whose deliveries have all finished. Deliveries go
-- with them (ON DELETE CASCADE).
DELETE FROM outbox_events
WHERE outbox_events.created_at < CAST(@before AS time_text) AND outbox_events.dispatched_at IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM outbox_deliveries d
      WHERE d.event_id = outbox_events.id AND d.delivered_at IS NULL AND d.failed_at IS NULL);

-- name: CountDeliveries :one
-- Pending and failed delivery counts, for logs and metrics.
SELECT
    CAST(coalesce(sum(delivered_at IS NULL AND failed_at IS NULL), 0) AS INTEGER) AS pending,
    CAST(coalesce(sum(failed_at IS NOT NULL), 0) AS INTEGER) AS failed
FROM outbox_deliveries;
