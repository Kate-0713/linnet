-- Every query takes department_id: tickets are only ever read or written
-- within the caller's resolved department scope (ADR 3).

-- name: NextTicketNumber :one
INSERT INTO ticket_counters (department_id, last_number) VALUES (@department_id, 1)
ON CONFLICT (department_id) DO UPDATE SET last_number = ticket_counters.last_number + 1
RETURNING last_number;

-- name: InsertTicket :exec
INSERT INTO tickets (id, department_id, number, title, description_md, requester_id, assignee_id,
                     status, impact, urgency, priority, priority_overridden, due_at, category_id,
                     template_id, schedule_id, catch_up)
VALUES (@id, @department_id, @number, @title, @description_md, @requester_id, @assignee_id,
        @status, @impact, @urgency, @priority, @priority_overridden, @due_at, @category_id,
        @template_id, @schedule_id, @catch_up);

-- name: GetTicket :one
-- only_requester restricts the lookup to the caller's own tickets for
-- callers without ticket.read.
SELECT * FROM ticket_details
WHERE department_id = @department_id AND number = @number
  AND (CAST(sqlc.narg(only_requester) AS uuid_text) IS NULL OR requester_id = CAST(sqlc.narg(only_requester) AS uuid_text));

-- name: LockTicket :one
SELECT id, department_id, number, title, description_md, requester_id, assignee_id, status,
       impact, urgency, priority, priority_overridden, due_at, resolved_at, closed_at,
       created_at, updated_at, category_id, sla_policy_id, version
FROM tickets
WHERE department_id = @department_id AND number = @number
  AND (CAST(sqlc.narg(only_requester) AS uuid_text) IS NULL OR requester_id = CAST(sqlc.narg(only_requester) AS uuid_text));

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
  AND (CAST(@include_internal AS BOOLEAN) OR m.visibility = 'public')
  -- Keyset pagination by ID (UUIDv7, so oldest first).
  AND (CAST(sqlc.narg(after) AS uuid_text) IS NULL OR m.id > CAST(sqlc.narg(after) AS uuid_text))
ORDER BY m.id
LIMIT @max_rows;

-- name: InsertEvent :exec
INSERT INTO ticket_events (id, ticket_id, department_id, actor_id, type, visibility, before, after)
VALUES (@id, @ticket_id, @department_id, @actor_id, @type, @visibility, @before, @after);

-- name: ListEvents :many
SELECT e.id, e.actor_id, e.type, e.visibility, e.before, e.after, e.created_at,
       u.username AS actor_username, u.display_name AS actor_display_name
FROM ticket_events e
LEFT JOIN users u ON u.id = e.actor_id
WHERE e.department_id = @department_id AND e.ticket_id = @ticket_id
  AND (CAST(@include_internal AS BOOLEAN) OR e.visibility = 'public')
  AND (CAST(sqlc.narg(after) AS uuid_text) IS NULL OR e.id > CAST(sqlc.narg(after) AS uuid_text))
ORDER BY e.id
LIMIT @max_rows;

-- name: CloseResolved :many
-- The auto-close job. Runs across departments by design: it acts for the
-- system, not for a caller. Each department sets its own period.
UPDATE tickets
SET status = 'closed', closed_at = CAST(@now AS time_text)
WHERE status = 'resolved'
  AND julianday(resolved_at)
      + (SELECT d.auto_close_days FROM departments d WHERE d.id = tickets.department_id)
      <= julianday(CAST(@now AS time_text))
RETURNING id, department_id, number;

-- name: GetCategory :one
SELECT id, name, archived_at FROM categories WHERE id = @id AND department_id = @department_id;

-- name: GetPerson :one
SELECT id, username, display_name FROM users WHERE id = @id;

-- name: ListViews :many
-- Shared views first, then the caller's own.
SELECT id, owner_id, name, query, created_at, updated_at FROM saved_views
WHERE department_id = @department_id AND (owner_id IS NULL OR owner_id = @user_id)
ORDER BY owner_id IS NOT NULL, lower(name);

-- name: GetView :one
SELECT id, owner_id, name, query FROM saved_views
WHERE id = @id AND department_id = @department_id AND (owner_id IS NULL OR owner_id = @user_id);

-- name: InsertView :exec
INSERT INTO saved_views (id, department_id, owner_id, name, query)
VALUES (@id, @department_id, @owner_id, @name, @query);

-- name: UpdateView :exec
UPDATE saved_views SET name = @name, query = @query WHERE id = @id AND department_id = @department_id;

-- name: DeleteView :exec
DELETE FROM saved_views WHERE id = @id AND department_id = @department_id;

-- name: InsertAttachment :exec
INSERT INTO attachments (id, department_id, ticket_id, message_id, uploader_id, filename, content_type, size_bytes, sha256)
VALUES (@id, @department_id, @ticket_id, @message_id, @uploader_id, @filename, @content_type, @size_bytes, @sha256);

-- name: ListAttachments :many
-- Attachments take their message's visibility; the filter mirrors
-- ListMessages so a file on an internal note can't be listed by requesters.
SELECT a.id, a.message_id, a.filename, a.content_type, a.size_bytes, a.created_at
FROM attachments a
JOIN messages m ON m.id = a.message_id
WHERE a.department_id = @department_id AND a.ticket_id = @ticket_id
  AND (CAST(@include_internal AS BOOLEAN) OR m.visibility = 'public')
ORDER BY a.id;

-- name: GetAttachment :one
SELECT a.id, a.message_id, a.filename, a.content_type, a.size_bytes, a.sha256, a.created_at
FROM attachments a
JOIN messages m ON m.id = a.message_id
WHERE a.department_id = @department_id AND a.ticket_id = @ticket_id AND a.id = @id
  AND (CAST(@include_internal AS BOOLEAN) OR m.visibility = 'public');

-- name: ExistingAttachmentIDs :many
SELECT id FROM attachments WHERE id IN (sqlc.slice(ids));

-- name: TicketTags :many
-- Tags are staff-only: call only for callers with ticket.read_internal
-- (or to build internal outbox events).
SELECT tt.ticket_id, g.id, g.name, g.colour, g.archived_at
FROM ticket_tags tt
JOIN tags g ON g.id = tt.tag_id
WHERE tt.department_id = @department_id AND tt.ticket_id IN (sqlc.slice(ticket_ids))
ORDER BY lower(g.name);

-- name: GetTagsByID :many
SELECT id, name, archived_at FROM tags
WHERE department_id = @department_id AND id IN (sqlc.slice(ids));

-- name: AddTicketTag :exec
INSERT INTO ticket_tags (ticket_id, department_id, tag_id) VALUES (@ticket_id, @department_id, @tag_id);

-- name: RemoveTicketTag :exec
DELETE FROM ticket_tags WHERE ticket_id = @ticket_id AND department_id = @department_id AND tag_id = @tag_id;

-- name: SetTicketPolicy :exec
UPDATE tickets SET sla_policy_id = @sla_policy_id WHERE id = @id AND department_id = @department_id;

-- name: TicketPolicies :many
-- SLA policies are staff-only, like tags.
SELECT t.id AS ticket_id, p.id, p.name
FROM tickets t
JOIN sla_policies p ON p.id = t.sla_policy_id
WHERE t.department_id = @department_id AND t.id IN (sqlc.slice(ticket_ids));

-- name: LockTicketByID :one
-- For system changes that track a ticket by ID (alerts, ADR 26).
SELECT id, department_id, number, title, description_md, requester_id, assignee_id, status,
       impact, urgency, priority, priority_overridden, due_at, resolved_at, closed_at,
       created_at, updated_at, category_id, sla_policy_id, version
FROM tickets
WHERE id = @id AND department_id = @department_id;

-- name: TouchedByStaff :one
-- Whether anyone but the requester has worked on a ticket: assigned it,
-- written on it or changed it. System events (no actor) don't count.
SELECT CAST(
    EXISTS (SELECT 1 FROM tickets t WHERE t.id = @id AND t.department_id = @department_id AND t.assignee_id IS NOT NULL)
    OR EXISTS (SELECT 1 FROM messages m JOIN tickets t ON t.id = m.ticket_id
               WHERE m.ticket_id = @id AND m.department_id = @department_id AND m.author_id <> t.requester_id)
    OR EXISTS (SELECT 1 FROM ticket_events e JOIN tickets t ON t.id = e.ticket_id
               WHERE e.ticket_id = @id AND e.department_id = @department_id
                 AND e.actor_id IS NOT NULL AND e.actor_id <> t.requester_id)
AS BOOLEAN) AS touched;
