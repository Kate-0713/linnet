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

-- name: EmailSettings :one
SELECT smtp_host, smtp_port, smtp_security, smtp_username, smtp_password,
       email_from_name, email_from_address
FROM instance_settings WHERE id = 1;

-- name: SetEmailSettings :exec
UPDATE instance_settings
SET smtp_host = @smtp_host, smtp_port = @smtp_port, smtp_security = @smtp_security,
    smtp_username = @smtp_username, email_from_name = @email_from_name,
    email_from_address = @email_from_address
WHERE id = 1;

-- name: SetSMTPPassword :exec
UPDATE instance_settings SET smtp_password = @smtp_password WHERE id = 1;

-- name: DepartmentEmail :one
SELECT email_enabled, email_from_name, email_from_address, slug, name, auto_close_days
FROM departments WHERE id = @id AND archived_at IS NULL;

-- name: SetDepartmentEmail :exec
UPDATE departments
SET email_enabled = @email_enabled, email_from_name = @email_from_name,
    email_from_address = @email_from_address
WHERE id = @id;

-- name: EmailRecipient :one
-- A requester who may still get mail about a department's tickets: an
-- active account with an address and a membership in the department.
SELECT u.email, u.display_name FROM users u
WHERE u.id = @user_id AND u.active AND u.email IS NOT NULL
  AND EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id AND m.department_id = @department_id);

-- name: UserEmail :one
SELECT email FROM users WHERE id = @id AND active;

-- name: DepartmentMailbox :one
-- The address replies go to when email-to-ticket is on (ADR 25).
SELECT address FROM mailboxes WHERE department_id = @department_id AND active;

-- name: ApproverRecipient :one
-- An approver's address. Whether they may still approve is the changes
-- service's to say: they needn't be a member (a system admin isn't).
SELECT email, display_name FROM users WHERE id = @user_id AND active AND email IS NOT NULL;
