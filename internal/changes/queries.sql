-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Every query filters by department_id.

-- name: NextChangeNumber :one
INSERT INTO change_counters (department_id, last_number) VALUES (@department_id, 1)
ON CONFLICT (department_id) DO UPDATE SET last_number = change_counters.last_number + 1
RETURNING last_number;

-- name: InsertChange :exec
INSERT INTO changes (id, department_id, number, title, type, risk, implementation_md, rollback_md,
                     planned_start_at, planned_end_at, raised_by)
VALUES (@id, @department_id, @number, @title, @type, @risk, @implementation_md, @rollback_md,
        @planned_start_at, @planned_end_at, @raised_by);

-- name: GetChange :one
SELECT sqlc.embed(c), d.ticket_prefix, u.display_name AS raised_by_name,
       CAST(COALESCE(s.display_name, '') AS TEXT) AS started_by_name
FROM changes c
JOIN departments d ON d.id = c.department_id
JOIN users u ON u.id = c.raised_by
LEFT JOIN users s ON s.id = c.started_by
WHERE c.department_id = @department_id AND c.number = @number;

-- name: UpdateChange :exec
UPDATE changes
SET title = @title, type = @type, risk = @risk, status = @status,
    implementation_md = @implementation_md, rollback_md = @rollback_md,
    planned_start_at = @planned_start_at, planned_end_at = @planned_end_at,
    started_by = @started_by, started_at = @started_at, finished_at = @finished_at,
    reviewed_at = @reviewed_at, plan_version = @plan_version
WHERE id = @id AND department_id = @department_id;

-- name: InsertEvent :exec
INSERT INTO change_events (id, change_id, department_id, actor_id, type, before, after)
VALUES (@id, @change_id, @department_id, @actor_id, @type, @before, @after);

-- name: ListEvents :many
SELECT e.id, e.type, e.before, e.after, e.created_at, e.actor_id, u.display_name AS actor_name
FROM change_events e
JOIN users u ON u.id = e.actor_id
WHERE e.change_id = @change_id AND e.department_id = @department_id AND e.id > CAST(@after_id AS TEXT)
ORDER BY e.id
LIMIT @max_rows;

-- name: LinkTicket :one
-- only_requester limits it to that person's own tickets.
SELECT id FROM tickets
WHERE department_id = @department_id AND number = @number
  AND (sqlc.narg(only_requester) IS NULL OR requester_id = sqlc.narg(only_requester));

-- name: ListLinks :many
SELECT t.number, t.title, t.status, d.ticket_prefix
FROM change_ticket_links l
JOIN tickets t ON t.id = l.ticket_id AND t.department_id = l.department_id
JOIN departments d ON d.id = t.department_id
WHERE l.change_id = @change_id AND l.department_id = @department_id
  AND (sqlc.narg(only_requester) IS NULL OR t.requester_id = sqlc.narg(only_requester))
ORDER BY t.number;

-- name: CountLinks :one
SELECT count(*) FROM change_ticket_links
WHERE change_id = @change_id AND department_id = @department_id;

-- name: InsertLink :execrows
INSERT INTO change_ticket_links (change_id, ticket_id, department_id, created_by)
VALUES (@change_id, @ticket_id, @department_id, @created_by)
ON CONFLICT (change_id, ticket_id) DO NOTHING;

-- name: DeleteLink :execrows
DELETE FROM change_ticket_links
WHERE change_id = @change_id AND ticket_id = @ticket_id AND department_id = @department_id;

-- name: InsertFile :exec
INSERT INTO attachments (id, department_id, change_id, uploader_id, filename, content_type, size_bytes, sha256)
VALUES (@id, @department_id, @change_id, @uploader_id, @filename, @content_type, @size_bytes, @sha256);

-- name: ListFiles :many
SELECT id, filename, content_type, size_bytes, sha256, created_at
FROM attachments
WHERE change_id = @change_id AND department_id = @department_id
ORDER BY id;

-- name: GetFile :one
SELECT id, filename, content_type, size_bytes, sha256, created_at
FROM attachments
WHERE id = @id AND change_id = @change_id AND department_id = @department_id;

-- name: DeleteFile :execrows
DELETE FROM attachments
WHERE id = @id AND change_id = @change_id AND department_id = @department_id;

-- name: ListApprovals :many
SELECT a.approver_id, u.display_name AS approver_name, a.decision, a.comment, a.plan_version, a.decided_at
FROM change_approvals a
JOIN users u ON u.id = a.approver_id
WHERE a.change_id = @change_id AND a.department_id = @department_id
ORDER BY u.display_name, a.approver_id;

-- name: InsertApproval :exec
INSERT INTO change_approvals (change_id, department_id, approver_id)
VALUES (@change_id, @department_id, @approver_id);

-- name: DeleteApproval :exec
DELETE FROM change_approvals
WHERE change_id = @change_id AND department_id = @department_id AND approver_id = @approver_id;

-- name: SetDecision :execrows
UPDATE change_approvals
SET decision = @decision, comment = @comment, plan_version = @plan_version, decided_at = @decided_at
WHERE change_id = @change_id AND department_id = @department_id AND approver_id = @approver_id
  AND decision IS NULL;

-- name: ResetDecisions :execrows
UPDATE change_approvals
SET decision = NULL, comment = '', plan_version = NULL, decided_at = NULL
WHERE change_id = @change_id AND department_id = @department_id AND decision IS NOT NULL;

-- name: ListApproverCandidates :many
-- Everyone who could possibly approve here: members, and holders of a
-- global role. The service checks each one's permissions.
SELECT u.id, u.display_name
FROM users u
WHERE u.active = 1
  AND (EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id AND m.department_id = @department_id)
       OR EXISTS (SELECT 1 FROM user_global_roles g WHERE g.user_id = u.id))
ORDER BY u.display_name, u.id;

-- name: ListRejecters :many
-- Everyone who has ever rejected a change: they stay on it (ADR 38).
SELECT DISTINCT e.actor_id, u.display_name
FROM change_events e
JOIN users u ON u.id = e.actor_id
WHERE e.change_id = @change_id AND e.department_id = @department_id AND e.type = 'rejected'
ORDER BY u.display_name, e.actor_id;

-- name: GetApprovalNotice :one
-- Where one approver stands, to decide whether to still email them.
SELECT c.type, c.status, c.raised_by, a.decision
FROM change_approvals a
JOIN changes c ON c.id = a.change_id AND c.department_id = a.department_id
WHERE a.change_id = @change_id AND a.department_id = @department_id AND a.approver_id = @approver_id;

-- name: GetActor :one
SELECT u.display_name, d.ticket_prefix
FROM users u, departments d
WHERE u.id = @user_id AND d.id = @department_id;
