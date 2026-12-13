-- name: ListTemplates :many
SELECT * FROM ticket_templates WHERE department_id = @department_id ORDER BY lower(name);

-- name: GetTemplate :one
SELECT * FROM ticket_templates WHERE id = @id AND department_id = @department_id;

-- name: InsertTemplate :exec
INSERT INTO ticket_templates (id, department_id, name, title, description_md, impact, urgency, priority,
                              category_id, assignee_id, requester_id, due_after_hours)
VALUES (@id, @department_id, @name, @title, @description_md, @impact, @urgency, @priority,
        @category_id, @assignee_id, @requester_id, @due_after_hours);

-- name: UpdateTemplate :exec
UPDATE ticket_templates
SET name = @name, title = @title, description_md = @description_md, impact = @impact, urgency = @urgency,
    priority = @priority, category_id = @category_id, assignee_id = @assignee_id,
    requester_id = @requester_id, due_after_hours = @due_after_hours
WHERE id = @id AND department_id = @department_id;

-- name: DeleteTemplate :execrows
DELETE FROM ticket_templates WHERE id = @id AND department_id = @department_id;

-- name: TemplateHasSchedules :one
SELECT CAST(EXISTS (SELECT 1 FROM recurring_schedules WHERE template_id = @template_id) AS BOOLEAN);

-- name: GetCategory :one
SELECT id, archived_at FROM categories WHERE id = @id AND department_id = @department_id;

-- name: ListSchedules :many
SELECT s.*, t.name AS template_name, lt.number AS last_ticket_number
FROM recurring_schedules s
JOIN ticket_templates t ON t.id = s.template_id
LEFT JOIN tickets lt ON lt.id = s.last_ticket_id
WHERE s.department_id = @department_id
ORDER BY t.name, s.id;

-- name: GetSchedule :one
SELECT s.*, t.name AS template_name, lt.number AS last_ticket_number
FROM recurring_schedules s
JOIN ticket_templates t ON t.id = s.template_id
LEFT JOIN tickets lt ON lt.id = s.last_ticket_id
WHERE s.id = @id AND s.department_id = @department_id;

-- name: InsertSchedule :exec
INSERT INTO recurring_schedules (id, department_id, template_id, rrule, timezone, starts_at, next_run_at,
                                 active, skip_if_open)
VALUES (@id, @department_id, @template_id, @rrule, @timezone, @starts_at, @next_run_at, @active, @skip_if_open);

-- name: UpdateSchedule :exec
UPDATE recurring_schedules
SET template_id = @template_id, rrule = @rrule, timezone = @timezone, starts_at = @starts_at,
    next_run_at = @next_run_at, active = @active, skip_if_open = @skip_if_open
WHERE id = @id AND department_id = @department_id;

-- name: DeleteSchedule :execrows
DELETE FROM recurring_schedules WHERE id = @id AND department_id = @department_id;

-- name: LockDueSchedule :one
-- One due schedule. Linnet runs as one process (ADR 14) and the run is a
-- write transaction, so no row lock is needed. Archived departments'
-- schedules wait (and catch up once if the department is restored).
-- @exclude must not be empty: sqlc renders an empty slice as NULL, and
-- NOT IN (NULL) matches nothing.
SELECT s.id, s.department_id, s.rrule, s.timezone, s.starts_at, s.next_run_at, s.skip_if_open,
       t.id AS template_id, t.title, t.description_md, t.impact, t.urgency, t.priority,
       t.category_id, t.assignee_id, t.requester_id, t.due_after_hours
FROM recurring_schedules s
JOIN ticket_templates t ON t.id = s.template_id
JOIN departments d ON d.id = s.department_id
WHERE s.active AND s.next_run_at <= CAST(@now AS time_text) AND d.archived_at IS NULL
  AND s.id NOT IN (sqlc.slice(exclude))
ORDER BY s.next_run_at
LIMIT 1;

-- name: ScheduleHasOpenTicket :one
SELECT CAST(EXISTS (
    SELECT 1 FROM tickets
    WHERE schedule_id = @schedule_id AND status NOT IN ('resolved', 'closed')
) AS BOOLEAN);

-- name: AdvanceSchedule :exec
UPDATE recurring_schedules
SET next_run_at = @next_run_at, active = @active, last_run_at = @last_run_at,
    last_result = @last_result, last_ticket_id = COALESCE(CAST(sqlc.narg(last_ticket_id) AS uuid_text), last_ticket_id)
WHERE id = @id;

-- name: DeactivateSchedule :exec
UPDATE recurring_schedules SET active = 0, next_run_at = NULL WHERE id = @id;

-- name: TemplateTags :many
-- Tags are staff-only: return them only to callers with
-- ticket.read_internal (and to the scheduler).
SELECT tt.template_id, tt.tag_id
FROM ticket_template_tags tt
JOIN tags g ON g.id = tt.tag_id
WHERE tt.department_id = @department_id AND tt.template_id IN (sqlc.slice(template_ids))
ORDER BY lower(g.name);

-- name: ActiveTagIDs :many
SELECT id FROM tags
WHERE department_id = @department_id AND archived_at IS NULL AND id IN (sqlc.slice(ids));

-- name: ClearTemplateTags :exec
DELETE FROM ticket_template_tags WHERE template_id = @template_id AND department_id = @department_id;

-- name: AddTemplateTag :exec
INSERT INTO ticket_template_tags (template_id, department_id, tag_id) VALUES (@template_id, @department_id, @tag_id);

-- Recurring standard changes (ADR 39).

-- name: ListChangeSchedules :many
SELECT sqlc.embed(s), t.name AS template_name, t.status AS template_status,
       u.display_name AS raised_by_name, c.number AS last_change_number
FROM change_schedules s
JOIN change_templates t ON t.id = s.change_template_id AND t.department_id = s.department_id
JOIN users u ON u.id = s.raised_by
LEFT JOIN changes c ON c.id = s.last_change_id AND c.department_id = s.department_id
WHERE s.department_id = @department_id
ORDER BY t.name, s.id;

-- name: GetChangeSchedule :one
SELECT sqlc.embed(s), t.name AS template_name, t.status AS template_status,
       u.display_name AS raised_by_name, c.number AS last_change_number
FROM change_schedules s
JOIN change_templates t ON t.id = s.change_template_id AND t.department_id = s.department_id
JOIN users u ON u.id = s.raised_by
LEFT JOIN changes c ON c.id = s.last_change_id AND c.department_id = s.department_id
WHERE s.id = @id AND s.department_id = @department_id;

-- name: ScheduleChangeTemplate :one
SELECT status FROM change_templates WHERE id = @id AND department_id = @department_id;

-- name: InsertChangeSchedule :exec
INSERT INTO change_schedules (id, department_id, change_template_id, rrule, timezone, starts_at, lead_minutes,
                              next_planned_at, next_run_at, active, raised_by)
VALUES (@id, @department_id, @change_template_id, @rrule, @timezone, @starts_at, @lead_minutes,
        @next_planned_at, @next_run_at, @active, @raised_by);

-- name: UpdateChangeSchedule :exec
UPDATE change_schedules
SET change_template_id = @change_template_id, rrule = @rrule, timezone = @timezone, starts_at = @starts_at,
    lead_minutes = @lead_minutes, next_planned_at = @next_planned_at, next_run_at = @next_run_at,
    active = @active, raised_by = @raised_by
WHERE id = @id AND department_id = @department_id;

-- name: DeleteChangeSchedule :execrows
DELETE FROM change_schedules WHERE id = @id AND department_id = @department_id;

-- name: LockDueChangeSchedule :one
-- As LockDueSchedule. @exclude must not be empty.
SELECT sqlc.embed(s), t.status AS template_status, t.duration_minutes
FROM change_schedules s
JOIN change_templates t ON t.id = s.change_template_id AND t.department_id = s.department_id
JOIN departments d ON d.id = s.department_id
WHERE s.active AND s.next_run_at <= CAST(@now AS time_text) AND d.archived_at IS NULL
  AND s.id NOT IN (sqlc.slice(exclude))
ORDER BY s.next_run_at
LIMIT 1;

-- name: AdvanceChangeSchedule :exec
UPDATE change_schedules
SET next_planned_at = @next_planned_at, next_run_at = @next_run_at, active = @active,
    last_planned_at = @last_planned_at, last_run_at = @last_run_at, last_result = @last_result,
    last_change_id = COALESCE(CAST(sqlc.narg(last_change_id) AS uuid_text), last_change_id)
WHERE id = @id;

-- name: DeactivateChangeSchedule :exec
UPDATE change_schedules SET active = 0, next_run_at = NULL, next_planned_at = NULL WHERE id = @id;
