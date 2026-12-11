-- Webhooks are department-scoped: every query a person can reach takes
-- department_id. The sink's lookups act for the system.

-- name: ListWebhooks :many
SELECT * FROM webhooks WHERE department_id = @department_id ORDER BY lower(name);

-- name: GetWebhook :one
SELECT * FROM webhooks WHERE id = @id AND department_id = @department_id;

-- name: InsertWebhook :exec
INSERT INTO webhooks (id, department_id, name, kind, url, matrix_room, secret, events, internal, active)
VALUES (@id, @department_id, @name, @kind, @url, @matrix_room, @secret, @events, @internal, @active);

-- name: UpdateWebhook :exec
UPDATE webhooks SET name = @name, url = @url, matrix_room = @matrix_room, events = @events, internal = @internal, active = @active
WHERE id = @id AND department_id = @department_id;

-- name: SetWebhookSecret :exec
UPDATE webhooks SET secret = @secret WHERE id = @id AND department_id = @department_id;

-- name: DeleteWebhook :execrows
DELETE FROM webhooks WHERE id = @id AND department_id = @department_id;

-- name: RouteWebhooks :many
-- Active webhooks of a department that want an event type. (events is a
-- JSON array of validated type names, so the quoted name is an exact
-- element match; sqlc can't type json_each.)
SELECT id, internal FROM webhooks
WHERE department_id = @department_id AND active AND kind = @kind
  AND instr(events, '"' || CAST(@event_type AS TEXT) || '"') > 0;

-- name: WebhookByID :one
-- For delivery: the sink knows only the target ID.
SELECT * FROM webhooks WHERE id = @id;

-- name: WebhookDeliveries :many
-- A webhook's recent deliveries, newest first.
SELECT d.id, d.attempts, d.next_attempt_at, d.last_error, d.delivered_at, d.failed_at, d.created_at,
       e.type AS event_type, e.id AS event_id
FROM outbox_deliveries d
JOIN outbox_events e ON e.id = d.event_id
WHERE d.department_id = @department_id AND d.sink = @sink AND d.target = @target
ORDER BY d.id DESC
LIMIT 50;

-- name: DepartmentSlug :one
-- For links in Matrix messages.
SELECT slug FROM departments WHERE id = @id;
