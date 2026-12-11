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
