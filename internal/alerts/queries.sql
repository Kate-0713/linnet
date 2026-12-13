-- Alert sources belong to a department: every query a person can reach
-- takes department_id. Receiving looks a source up by its token hash.

-- name: ListSources :many
SELECT s.id, s.name, s.format, s.requester_id, u.username AS requester_username, u.display_name AS requester_name,
       s.impact, s.urgency, s.active, s.last_received_at, s.last_error,
       (SELECT count(*) FROM alerts a WHERE a.source_id = s.id AND a.state = 'firing') AS firing
FROM alert_sources s JOIN users u ON u.id = s.requester_id
WHERE s.department_id = @department_id
ORDER BY lower(s.name);

-- name: GetSource :one
SELECT s.id, s.name, s.format, s.requester_id, u.username AS requester_username, u.display_name AS requester_name,
       s.impact, s.urgency, s.active, s.last_received_at, s.last_error,
       (SELECT count(*) FROM alerts a WHERE a.source_id = s.id AND a.state = 'firing') AS firing
FROM alert_sources s JOIN users u ON u.id = s.requester_id
WHERE s.id = @id AND s.department_id = @department_id;

-- name: CountSources :one
SELECT count(*) FROM alert_sources WHERE department_id = @department_id;

-- name: InsertSource :exec
INSERT INTO alert_sources (id, department_id, name, format, token_hash, requester_id, impact, urgency, active)
VALUES (@id, @department_id, @name, @format, @token_hash, @requester_id, @impact, @urgency, @active);

-- name: UpdateSource :execrows
UPDATE alert_sources
SET name = @name, format = @format, requester_id = @requester_id, impact = @impact, urgency = @urgency, active = @active
WHERE id = @id AND department_id = @department_id;

-- name: SetToken :execrows
UPDATE alert_sources SET token_hash = @token_hash WHERE id = @id AND department_id = @department_id;

-- name: DeleteSource :execrows
DELETE FROM alert_sources WHERE id = @id AND department_id = @department_id;

-- name: SourceByToken :one
SELECT s.id, s.department_id, s.name, s.format, s.requester_id, s.impact, s.urgency, s.active,
       d.archived_at IS NOT NULL AS archived
FROM alert_sources s JOIN departments d ON d.id = s.department_id
WHERE s.token_hash = @token_hash;

-- name: SetReceived :exec
UPDATE alert_sources SET last_received_at = @last_received_at, last_error = @last_error WHERE id = @id;

-- name: GetAlert :one
SELECT a.id, a.ticket_id, a.state, a.count, t.status AS ticket_status
FROM alerts a JOIN tickets t ON t.id = a.ticket_id
WHERE a.source_id = @source_id AND a.alert_key = @alert_key;

-- name: UpsertAlert :exec
-- A new alert, or a known one moving to a new ticket.
INSERT INTO alerts (id, source_id, department_id, alert_key, ticket_id, state, count, opened_at, last_seen_at)
VALUES (@id, @source_id, @department_id, @alert_key, @ticket_id, 'firing', 1, @now, @now)
ON CONFLICT (source_id, alert_key) DO UPDATE
SET ticket_id = excluded.ticket_id, state = 'firing', count = 1, opened_at = excluded.opened_at, last_seen_at = excluded.last_seen_at;

-- name: SetAlertState :exec
UPDATE alerts SET state = @state, count = count + 1, last_seen_at = @now WHERE id = @id;

-- name: OpenedSince :one
-- Tickets a source has opened recently, for its rate limit.
SELECT count(*) FROM alerts WHERE source_id = @source_id AND opened_at >= @since;

-- name: RecentAlerts :many
SELECT a.id, a.alert_key, a.state, a.count, a.opened_at, a.last_seen_at,
       t.number AS ticket_number, d.ticket_prefix, t.title AS ticket_title, t.status AS ticket_status
FROM alerts a
JOIN tickets t ON t.id = a.ticket_id
JOIN departments d ON d.id = a.department_id
WHERE a.source_id = @source_id AND a.department_id = @department_id
ORDER BY a.last_seen_at DESC, a.id DESC
LIMIT 50;

-- name: PruneAlerts :execrows
-- Resolved alerts whose ticket is closed, quiet for 90 days.
DELETE FROM alerts
WHERE state = 'resolved' AND last_seen_at < @before
  AND ticket_id IN (SELECT id FROM tickets WHERE status = 'closed');

-- name: RequesterOK :one
-- The requester account: active, and a member of the department.
SELECT CAST(EXISTS (
    SELECT 1 FROM users u JOIN memberships m ON m.user_id = u.id
    WHERE u.id = @user_id AND u.active AND m.department_id = @department_id
) AS BOOLEAN) AS ok;
