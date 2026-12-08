-- Every query takes department_id: tickets are only ever read or written
-- within the caller's resolved department scope (ADR 3).

-- name: NextTicketNumber :one
INSERT INTO ticket_counters (department_id, last_number) VALUES (@department_id, 1)
ON CONFLICT (department_id) DO UPDATE SET last_number = ticket_counters.last_number + 1
RETURNING last_number;

-- name: InsertTicket :exec
INSERT INTO tickets (id, department_id, number, title, description_md, requester_id, assignee_id,
                     status, impact, urgency, priority, priority_overridden, due_at, category_id)
VALUES (@id, @department_id, @number, @title, @description_md, @requester_id, @assignee_id,
        @status, @impact, @urgency, @priority, @priority_overridden, @due_at, @category_id);

-- name: GetTicket :one
-- only_requester restricts the lookup to the caller's own tickets for
-- callers without ticket.read.
SELECT * FROM ticket_details
WHERE department_id = @department_id AND number = @number
  AND (sqlc.narg(only_requester)::uuid IS NULL OR requester_id = sqlc.narg(only_requester)::uuid);

-- name: LockTicket :one
SELECT * FROM tickets
WHERE department_id = @department_id AND number = @number
  AND (sqlc.narg(only_requester)::uuid IS NULL OR requester_id = sqlc.narg(only_requester)::uuid)
FOR UPDATE;

-- name: ListTickets :many
-- Newest first, cursor by ID (UUIDv7).
SELECT * FROM ticket_details
WHERE department_id = @department_id
  AND (sqlc.narg(only_requester)::uuid IS NULL OR requester_id = sqlc.narg(only_requester)::uuid)
  AND (cardinality(@statuses::text[]) = 0 OR status = ANY(@statuses::text[]))
  AND (sqlc.narg(assignee)::uuid IS NULL OR assignee_id = sqlc.narg(assignee)::uuid)
  AND (NOT @unassigned::boolean OR assignee_id IS NULL)
  AND (sqlc.narg(requester)::uuid IS NULL OR requester_id = sqlc.narg(requester)::uuid)
  AND (sqlc.narg(category)::uuid IS NULL OR category_id = sqlc.narg(category)::uuid)
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT @max_rows;

-- name: UpdateTicket :exec
UPDATE tickets
SET title = @title, description_md = @description_md, assignee_id = @assignee_id, status = @status,
    impact = @impact, urgency = @urgency, priority = @priority, priority_overridden = @priority_overridden,
    due_at = @due_at, resolved_at = @resolved_at, closed_at = @closed_at, category_id = @category_id
WHERE id = @id AND department_id = @department_id;

-- name: InsertMessage :exec
INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility)
VALUES (@id, @ticket_id, @department_id, @author_id, @body_md, @visibility);

-- name: ListMessages :many
-- Internal notes are excluded unless include_internal: the one place the
-- filter lives, so no handler can forget it.
SELECT m.id, m.author_id, m.body_md, m.visibility, m.created_at,
       u.username AS author_username, u.display_name AS author_display_name
FROM messages m
JOIN users u ON u.id = m.author_id
WHERE m.department_id = @department_id AND m.ticket_id = @ticket_id
  AND (@include_internal::boolean OR m.visibility = 'public')
ORDER BY m.id;

-- name: InsertEvent :exec
INSERT INTO ticket_events (id, ticket_id, department_id, actor_id, type, visibility, before, after)
VALUES (@id, @ticket_id, @department_id, @actor_id, @type, @visibility, @before, @after);

-- name: ListEvents :many
SELECT e.id, e.actor_id, e.type, e.visibility, e.before, e.after, e.created_at,
       u.username AS actor_username, u.display_name AS actor_display_name
FROM ticket_events e
LEFT JOIN users u ON u.id = e.actor_id
WHERE e.department_id = @department_id AND e.ticket_id = @ticket_id
  AND (@include_internal::boolean OR e.visibility = 'public')
ORDER BY e.id;

-- name: CloseResolved :many
-- The auto-close job. Runs across departments by design: it acts for the
-- system, not for a caller. Each department sets its own period.
UPDATE tickets t
SET status = 'closed', closed_at = @now::timestamptz
FROM departments d
WHERE d.id = t.department_id
  AND t.status = 'resolved'
  AND t.resolved_at + d.auto_close_days * interval '1 day' <= @now::timestamptz
RETURNING t.id, t.department_id;

-- name: GetCategory :one
SELECT id, name, archived_at FROM categories WHERE id = @id AND department_id = @department_id;

-- name: GetPerson :one
SELECT id, username, display_name FROM users WHERE id = @id;
