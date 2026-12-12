-- name: InsertDepartment :exec
INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (@id, @name, @slug, @ticket_prefix);

-- name: GetDepartment :one
SELECT d.id, d.name, d.slug, d.ticket_prefix, d.auto_close_days, d.archived_at, d.created_at, d.business_calendar_id,
       CAST(EXISTS (SELECT 1 FROM ticket_counters c WHERE c.department_id = d.id) AS BOOLEAN) AS has_tickets
FROM departments d
WHERE d.id = @id;

-- name: LockDepartment :one
SELECT d.id, d.name, d.slug, d.ticket_prefix, d.auto_close_days, d.archived_at, d.business_calendar_id,
       CAST(EXISTS (SELECT 1 FROM ticket_counters c WHERE c.department_id = d.id) AS BOOLEAN) AS has_tickets
FROM departments d
WHERE d.id = @id;

-- name: ListAllDepartments :many
SELECT id, name, slug, ticket_prefix, auto_close_days, archived_at, created_at, business_calendar_id
FROM departments
WHERE CAST(@include_archived AS BOOLEAN) OR archived_at IS NULL
ORDER BY name;

-- name: UpdateDepartment :exec
UPDATE departments
SET name = @name, slug = @slug, ticket_prefix = @ticket_prefix, auto_close_days = @auto_close_days,
    business_calendar_id = @business_calendar_id
WHERE id = @id;

-- name: SetDepartmentArchived :exec
UPDATE departments SET archived_at = sqlc.narg(archived_at) WHERE id = @id;

-- name: ListMembers :many
SELECT u.id AS user_id, u.username, u.display_name, u.active,
       r.id AS role_id, r.name AS role_name, r.key AS role_key, m.source, m.created_at
FROM memberships m
JOIN users u ON u.id = m.user_id
JOIN roles r ON r.id = m.role_id
WHERE m.department_id = @department_id
  -- Keyset pagination by user name, which is unique ignoring case.
  AND (CAST(sqlc.narg(after) AS TEXT) IS NULL OR lower(u.username) > CAST(sqlc.narg(after) AS TEXT))
ORDER BY lower(u.username)
LIMIT @max_rows;

-- name: FindUserByUsername :one
SELECT id, username, active FROM users WHERE lower(username) = lower(CAST(@username AS TEXT));

-- name: GetRoleScope :one
SELECT scope, name FROM roles WHERE id = @id;

-- name: GetMembership :one
SELECT role_id, source FROM memberships WHERE user_id = @user_id AND department_id = @department_id;

-- name: InsertMembership :exec
INSERT INTO memberships (user_id, department_id, role_id, source)
VALUES (@user_id, @department_id, @role_id, 'manual');

-- name: UpdateMembership :execrows
-- A manual change takes the membership over from group sync.
UPDATE memberships SET role_id = @role_id, source = 'manual'
WHERE user_id = @user_id AND department_id = @department_id;

-- name: DeleteMembership :execrows
DELETE FROM memberships WHERE user_id = @user_id AND department_id = @department_id;

-- name: ListCategories :many
SELECT id, name, archived_at FROM categories
WHERE department_id = @department_id AND (CAST(@include_archived AS BOOLEAN) OR archived_at IS NULL)
ORDER BY lower(name);

-- name: InsertCategory :exec
INSERT INTO categories (id, department_id, name) VALUES (@id, @department_id, @name);

-- name: UpdateCategory :execrows
UPDATE categories SET name = @name, archived_at = sqlc.narg(archived_at)
WHERE id = @id AND department_id = @department_id;

-- name: GetCategory :one
SELECT id, name, archived_at FROM categories WHERE id = @id AND department_id = @department_id;

-- name: ListGroupMappings :many
SELECT g.id, g.auth_provider_id, p.name AS provider_name, g.group_name, g.role_id, r.name AS role_name, g.precedence
FROM group_mappings g
JOIN auth_providers p ON p.id = g.auth_provider_id
JOIN roles r ON r.id = g.role_id
WHERE g.department_id = @department_id
ORDER BY p.name, g.precedence DESC;

-- name: AuthProviderExists :one
SELECT CAST(EXISTS (SELECT 1 FROM auth_providers WHERE id = @id) AS BOOLEAN);

-- name: InsertGroupMapping :exec
INSERT INTO group_mappings (id, department_id, auth_provider_id, group_name, role_id, precedence)
VALUES (@id, @department_id, @auth_provider_id, @group_name, @role_id, @precedence);

-- name: GetGroupMapping :one
SELECT id, auth_provider_id, group_name, role_id, precedence FROM group_mappings
WHERE id = @id AND department_id = @department_id;

-- name: UpdateGroupMapping :exec
UPDATE group_mappings SET group_name = @group_name, role_id = @role_id, precedence = @precedence
WHERE id = @id AND department_id = @department_id;

-- name: DeleteGroupMapping :execrows
DELETE FROM group_mappings WHERE id = @id AND department_id = @department_id;

-- name: ListMappingProviders :many
-- The providers a department admin can map groups from: names only.
SELECT id, name, kind, enabled FROM auth_providers ORDER BY position, name;

-- name: LockProviderMappings :many
SELECT id FROM group_mappings
WHERE department_id = @department_id AND auth_provider_id = @auth_provider_id
ORDER BY id;

-- name: SetMappingPrecedence :exec
UPDATE group_mappings SET precedence = @precedence WHERE id = @id AND department_id = @department_id;

-- name: ListTags :many
SELECT id, name, colour, archived_at FROM tags
WHERE department_id = @department_id AND (CAST(@include_archived AS BOOLEAN) OR archived_at IS NULL)
ORDER BY lower(name);

-- name: InsertTag :exec
INSERT INTO tags (id, department_id, name, colour) VALUES (@id, @department_id, @name, @colour);

-- name: UpdateTag :execrows
UPDATE tags SET name = @name, colour = @colour, archived_at = sqlc.narg(archived_at)
WHERE id = @id AND department_id = @department_id;

-- name: GetTag :one
SELECT id, name, colour, archived_at FROM tags WHERE id = @id AND department_id = @department_id;
