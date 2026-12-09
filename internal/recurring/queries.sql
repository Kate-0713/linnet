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
SELECT EXISTS (SELECT 1 FROM recurring_schedules WHERE template_id = @template_id);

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
-- One due schedule, locked. SKIP LOCKED lets several instances share the
-- work without running a schedule twice. Archived departments' schedules
-- wait (and catch up once if the department is restored).
SELECT s.id, s.department_id, s.rrule, s.timezone, s.starts_at, s.next_run_at, s.skip_if_open,
       t.id AS template_id, t.title, t.description_md, t.impact, t.urgency, t.priority,
       t.category_id, t.assignee_id, t.requester_id, t.due_after_hours
FROM recurring_schedules s
JOIN ticket_templates t ON t.id = s.template_id
JOIN departments d ON d.id = s.department_id
WHERE s.active AND s.next_run_at <= @now::timestamptz AND d.archived_at IS NULL
  AND NOT (s.id = ANY(@exclude::uuid[]))
ORDER BY s.next_run_at
LIMIT 1
FOR UPDATE OF s SKIP LOCKED;

-- name: ScheduleHasOpenTicket :one
SELECT EXISTS (
    SELECT 1 FROM tickets
    WHERE schedule_id = @schedule_id AND status NOT IN ('resolved', 'closed')
);

-- name: AdvanceSchedule :exec
UPDATE recurring_schedules
SET next_run_at = @next_run_at, active = @active, last_run_at = @last_run_at,
    last_result = @last_result, last_ticket_id = COALESCE(@last_ticket_id, last_ticket_id)
WHERE id = @id;

-- name: DeactivateSchedule :exec
UPDATE recurring_schedules SET active = false, next_run_at = NULL WHERE id = @id;
