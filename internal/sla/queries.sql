-- Business calendars are instance-wide (not department-scoped): system
-- admins manage them, departments and SLA policies refer to them.

-- name: ListCalendars :many
SELECT c.*, (SELECT count(*) FROM departments d WHERE d.business_calendar_id = c.id) AS departments
FROM business_calendars c
ORDER BY lower(c.name);

-- name: GetCalendar :one
SELECT c.*, (SELECT count(*) FROM departments d WHERE d.business_calendar_id = c.id) AS departments
FROM business_calendars c
WHERE c.id = @id;

-- name: InsertCalendar :exec
INSERT INTO business_calendars (id, name, timezone, hours, regions, dates)
VALUES (@id, @name, @timezone, @hours, @regions, @dates);

-- name: UpdateCalendar :execrows
UPDATE business_calendars
SET name = @name, timezone = @timezone, hours = @hours, regions = @regions, dates = @dates
WHERE id = @id;

-- name: DeleteCalendar :execrows
DELETE FROM business_calendars WHERE id = @id;

-- name: DepartmentCalendarID :one
-- NULL: round the clock.
SELECT business_calendar_id FROM departments WHERE id = @department_id;

-- SLA policies are department-scoped: every query takes department_id.

-- name: ListPolicies :many
SELECT p.*, c.name AS calendar_name
FROM sla_policies p
LEFT JOIN business_calendars c ON c.id = p.calendar_id
WHERE p.department_id = @department_id
ORDER BY p.position, p.id;

-- name: GetPolicy :one
SELECT p.*, c.name AS calendar_name
FROM sla_policies p
LEFT JOIN business_calendars c ON c.id = p.calendar_id
WHERE p.id = @id AND p.department_id = @department_id;

-- name: PolicyCategories :many
SELECT policy_id, category_id FROM sla_policy_categories WHERE department_id = @department_id;

-- name: PolicyTags :many
SELECT policy_id, tag_id FROM sla_policy_tags WHERE department_id = @department_id;

-- name: NextPolicyPosition :one
SELECT CAST(coalesce(max(position) + 1, 0) AS INTEGER) FROM sla_policies WHERE department_id = @department_id;

-- name: InsertPolicy :exec
INSERT INTO sla_policies (id, department_id, name, position, active, priorities, response_mins, resolve_mins, calendar_id)
VALUES (@id, @department_id, @name, @position, @active, @priorities, @response_mins, @resolve_mins, @calendar_id);

-- name: UpdatePolicy :exec
UPDATE sla_policies
SET name = @name, active = @active, priorities = @priorities, response_mins = @response_mins,
    resolve_mins = @resolve_mins, calendar_id = @calendar_id
WHERE id = @id AND department_id = @department_id;

-- name: SetPolicyPosition :exec
UPDATE sla_policies SET position = @position WHERE id = @id AND department_id = @department_id;

-- name: DeletePolicy :execrows
DELETE FROM sla_policies WHERE id = @id AND department_id = @department_id;

-- name: ClearPolicyCategories :exec
DELETE FROM sla_policy_categories WHERE policy_id = @policy_id AND department_id = @department_id;

-- name: ClearPolicyTags :exec
DELETE FROM sla_policy_tags WHERE policy_id = @policy_id AND department_id = @department_id;

-- name: AddPolicyCategory :exec
INSERT INTO sla_policy_categories (policy_id, department_id, category_id) VALUES (@policy_id, @department_id, @category_id);

-- name: AddPolicyTag :exec
INSERT INTO sla_policy_tags (policy_id, department_id, tag_id) VALUES (@policy_id, @department_id, @tag_id);

-- name: CalendarPolicies :one
SELECT count(*) FROM sla_policies WHERE calendar_id = @calendar_id;

-- name: PolicyTickets :one
-- Open tickets using a policy.
SELECT count(*) FROM tickets
WHERE department_id = @department_id AND sla_policy_id = @policy_id AND status NOT IN ('resolved', 'closed');

-- SLA timers: department-scoped like the tickets they belong to.

-- name: TicketTimers :many
SELECT * FROM sla_timers WHERE ticket_id = @ticket_id AND department_id = @department_id ORDER BY kind;

-- name: TimersFor :many
SELECT s.*, t.sla_policy_id
FROM sla_timers s
JOIN tickets t ON t.id = s.ticket_id
WHERE s.department_id = @department_id AND s.ticket_id IN (sqlc.slice(ticket_ids));

-- name: UpsertTimer :exec
INSERT INTO sla_timers (ticket_id, department_id, kind, target_mins, elapsed_ms, resumed_at, stopped_at,
                        due_at, warn_at, warned_at, breached_at)
VALUES (@ticket_id, @department_id, @kind, @target_mins, @elapsed_ms, @resumed_at, @stopped_at,
        @due_at, @warn_at, @warned_at, @breached_at)
ON CONFLICT (ticket_id, kind) DO UPDATE SET
    target_mins = excluded.target_mins, elapsed_ms = excluded.elapsed_ms, resumed_at = excluded.resumed_at,
    stopped_at = excluded.stopped_at, due_at = excluded.due_at, warn_at = excluded.warn_at,
    warned_at = excluded.warned_at, breached_at = excluded.breached_at;

-- name: DueTimers :many
-- Running timers whose warning or breach time has come: the minute job.
-- Across departments by design: it acts for the system.
SELECT * FROM sla_timers
WHERE (due_at IS NOT NULL AND breached_at IS NULL AND due_at <= CAST(@now AS time_text))
   OR (warn_at IS NOT NULL AND warned_at IS NULL AND warn_at <= CAST(@now AS time_text))
ORDER BY ticket_id, kind
LIMIT 500;

-- name: RunningTimers :many
-- For recomputing deadlines after a calendar change. Across departments
-- by design: it acts for the system.
SELECT s.*, t.sla_policy_id
FROM sla_timers s
JOIN tickets t ON t.id = s.ticket_id
WHERE s.resumed_at IS NOT NULL
ORDER BY s.ticket_id, s.kind;

-- name: SetDeadlines :exec
UPDATE sla_timers SET due_at = @due_at, warn_at = @warn_at
WHERE ticket_id = @ticket_id AND kind = @kind AND resumed_at IS NOT NULL;

-- name: TimerTicket :one
-- What the clock needs to know about a ticket.
SELECT t.id, t.department_id, t.status, t.created_at, t.sla_policy_id,
       td.ticket_prefix, t.number, t.title, t.priority, t.assignee_id
FROM tickets t
JOIN ticket_details td ON td.id = t.id
WHERE t.id = @id AND t.department_id = @department_id;

-- name: OpenTicketsWithoutTimers :many
-- Tickets raised before SLA timers existed (or before a restore).
SELECT t.id, t.department_id FROM tickets t
WHERE t.status NOT IN ('resolved', 'closed')
  AND NOT EXISTS (SELECT 1 FROM sla_timers s WHERE s.ticket_id = t.id)
LIMIT 500;
