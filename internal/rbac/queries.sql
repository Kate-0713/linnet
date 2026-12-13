-- name: GetPermissionInputs :one
-- Everything needed to resolve a user's permissions in one department, in
-- one round trip. No row means the user or the department does not exist.
SELECT
    u.active                                AS user_active,
    CAST(d.archived_at IS NOT NULL AS BOOLEAN)    AS department_archived,
    CAST(COALESCE((
        SELECT r.permissions
        FROM memberships m
        JOIN roles r ON r.id = m.role_id
        WHERE m.user_id = u.id AND m.department_id = d.id
    ), '[]') AS text_list)                  AS department_permissions,
    CAST(COALESCE((
        -- An ORDER BY in the subquery stops SQLite flattening it into
        -- the aggregate, so the array comes out sorted.
        SELECT json_group_array(perm) FROM (
            SELECT DISTINCT p.value AS perm
            FROM user_global_roles g
            JOIN roles r ON r.id = g.role_id, json_each(r.permissions) AS p
            WHERE g.user_id = u.id
            ORDER BY perm
        )
    ), '[]') AS text_list)                  AS global_permissions
FROM users u
CROSS JOIN departments d
WHERE u.id = @user_id AND d.id = @department_id;

-- name: InsertBuiltinRole :exec
-- Creates a built-in role on first start; an existing one is left to
-- MergeBuiltinRole.
INSERT INTO roles (id, key, name, scope, permissions, builtin_baseline, built_in, require_mfa)
VALUES (@id, CAST(@key AS TEXT), @name, @scope, @permissions, @permissions, 1, @require_mfa)
ON CONFLICT (key) DO NOTHING;

-- name: LockBuiltinRole :one
SELECT id, permissions, builtin_baseline
FROM roles
WHERE key = CAST(@key AS TEXT);

-- name: SetBuiltinRolePermissions :exec
UPDATE roles
SET permissions = @permissions, builtin_baseline = @baseline
WHERE id = @id;

-- name: LockRole :one
SELECT id, key, scope, built_in
FROM roles
WHERE id = @id;

-- name: UpdateRole :exec
UPDATE roles
SET name = @name, permissions = @permissions
WHERE id = @id;

-- name: DeleteCustomRole :execrows
DELETE FROM roles
WHERE id = @id AND NOT built_in;

-- name: RoleIsBuiltin :one
SELECT built_in FROM roles WHERE id = @id;

-- name: SetRoleRequireMFA :execrows
-- Allowed on every role, including locked built-ins: it is a security
-- policy, not part of the role's permissions.
UPDATE roles SET require_mfa = @require_mfa WHERE id = @id;

-- name: GetGlobalPermissionInputs :one
SELECT u.active,
       CAST(COALESCE((
           SELECT json_group_array(perm) FROM (
               SELECT DISTINCT p.value AS perm
               FROM user_global_roles g
               JOIN roles r ON r.id = g.role_id, json_each(r.permissions) AS p
               WHERE g.user_id = u.id
               ORDER BY perm
           )
       ), '[]') AS text_list) AS global_permissions
FROM users u
WHERE u.id = @user_id;

-- name: ListDepartmentsFor :many
-- Departments a user can open: every active department for holders of a
-- global role with any permission, otherwise those they're a member of.
SELECT d.id, d.name, d.slug, d.ticket_prefix
FROM departments d
JOIN users u ON u.id = @user_id
WHERE u.active
  AND d.archived_at IS NULL
  AND (EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id AND m.department_id = d.id)
    OR EXISTS (SELECT 1 FROM user_global_roles g JOIN roles r ON r.id = g.role_id
               WHERE g.user_id = u.id AND json_array_length(r.permissions) > 0))
ORDER BY d.name;

-- name: ListRoles :many
SELECT id, key, name, scope, permissions, built_in, require_mfa, reviewed_permissions FROM roles ORDER BY scope, name;

-- name: InsertCustomRole :exec
INSERT INTO roles (id, name, scope, permissions, require_mfa, reviewed_permissions)
VALUES (@id, @name, @scope, @permissions, @require_mfa, @reviewed_permissions);

-- name: GetRole :one
SELECT id, key, name, scope, permissions, built_in, require_mfa, reviewed_permissions FROM roles WHERE id = @id;

-- name: LockUserActive :one
SELECT active FROM users WHERE id = @id;

-- name: GrantGlobalRole :execrows
INSERT INTO user_global_roles (user_id, role_id) VALUES (@user_id, @role_id)
ON CONFLICT DO NOTHING;

-- name: RevokeGlobalRole :execrows
DELETE FROM user_global_roles WHERE user_id = @user_id AND role_id = @role_id;

-- name: CountOtherActiveSystemAdmins :one
SELECT count(DISTINCT u.id)
FROM users u
JOIN user_global_roles g ON g.user_id = u.id
JOIN roles r ON r.id = g.role_id
WHERE r.key = 'system.admin' AND u.active AND u.id <> @user_id;

-- name: ListGlobalRoleGrants :many
SELECT g.user_id, r.id AS role_id, r.key, r.name
FROM user_global_roles g
JOIN roles r ON r.id = g.role_id
WHERE g.user_id IN (sqlc.slice(user_ids))
ORDER BY r.name;

-- name: SetRoleReview :exec
UPDATE roles
SET permissions = @permissions, reviewed_permissions = @reviewed_permissions
WHERE id = @id AND NOT built_in;
