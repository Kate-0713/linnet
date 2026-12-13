-- Gauges read at scrape time. Departments are labelled by slug; archived
-- departments are left out.

-- name: TicketsByStatus :many
SELECT d.slug, t.status, count(*) AS n
FROM tickets t JOIN departments d ON d.id = t.department_id
WHERE d.archived_at IS NULL
GROUP BY d.slug, t.status;

-- name: UnassignedOpen :many
SELECT d.slug, count(t.id) AS n
FROM departments d LEFT JOIN tickets t
  ON t.department_id = d.id AND t.assignee_id IS NULL AND t.status IN ('new', 'open')
WHERE d.archived_at IS NULL
GROUP BY d.slug;

-- name: SLABreachedOpen :many
-- Breached timers on tickets that aren't resolved or closed.
SELECT d.slug, s.kind, count(*) AS n
FROM sla_timers s
JOIN tickets t ON t.id = s.ticket_id
JOIN departments d ON d.id = s.department_id
WHERE s.breached_at IS NOT NULL AND t.status NOT IN ('resolved', 'closed') AND d.archived_at IS NULL
GROUP BY d.slug, s.kind;

-- name: OutboxDeliveries :many
SELECT sink,
       CAST(CASE WHEN delivered_at IS NOT NULL THEN 'delivered'
                 WHEN failed_at IS NOT NULL THEN 'failed'
                 ELSE 'pending' END AS TEXT) AS state,
       count(*) AS n
FROM outbox_deliveries
GROUP BY sink, state;

-- name: OldestPendingDelivery :one
SELECT CAST(coalesce(min(created_at), '') AS TEXT) FROM outbox_deliveries WHERE delivered_at IS NULL AND failed_at IS NULL;

-- name: InboundErrors :many
-- Mailboxes and alert sources whose last check or request failed.
SELECT d.slug, CAST('mailbox' AS TEXT) AS kind, count(*) AS n
FROM mailboxes m JOIN departments d ON d.id = m.department_id
WHERE m.active AND m.last_error <> '' AND d.archived_at IS NULL GROUP BY d.slug
UNION ALL
SELECT d.slug, 'alert_source', count(*)
FROM alert_sources a JOIN departments d ON d.id = a.department_id
WHERE a.active AND a.last_error <> '' AND d.archived_at IS NULL GROUP BY d.slug;

-- name: AlertsFiring :many
SELECT d.slug, count(*) AS n
FROM alerts a JOIN departments d ON d.id = a.department_id
WHERE a.state = 'firing' AND d.archived_at IS NULL
GROUP BY d.slug;

-- name: ActiveUsers :one
SELECT count(*) FROM users WHERE active;

-- name: ActiveSessions :one
SELECT count(*) FROM sessions WHERE expires_at > @now;


-- name: BackupState :one
SELECT s.enabled,
       CAST(coalesce((SELECT max(finished_at) FROM backup_runs WHERE ok = 1), '') AS TEXT) AS last_success,
       CAST(coalesce((SELECT ok FROM backup_runs WHERE finished_at IS NOT NULL ORDER BY started_at DESC LIMIT 1), -1) AS INTEGER) AS last_ok
FROM backup_schedule s WHERE s.id = 1;
