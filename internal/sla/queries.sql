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
