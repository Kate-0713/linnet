-- name: GetPermissionInputs :one
-- Everything needed to resolve a user's permissions in one department, in
-- one round trip. No row means the user or the department does not exist.
SELECT
    u.active                                AS user_active,
    (d.archived_at IS NOT NULL)::boolean    AS department_archived,
    COALESCE((
        SELECT r.permissions
        FROM memberships m
        JOIN roles r ON r.id = m.role_id
        WHERE m.user_id = u.id AND m.department_id = d.id
    ), '{}')::text[]                        AS department_permissions,
    COALESCE((
        SELECT array_agg(DISTINCT p ORDER BY p)
        FROM user_global_roles g
        JOIN roles r ON r.id = g.role_id
        CROSS JOIN LATERAL unnest(r.permissions) AS p
        WHERE g.user_id = u.id
    ), '{}')::text[]                        AS global_permissions
FROM users u
CROSS JOIN departments d
WHERE u.id = @user_id AND d.id = @department_id;

-- name: InsertBuiltinRole :exec
-- Creates a built-in role on first start; an existing one is left to
-- MergeBuiltinRole.
INSERT INTO roles (id, key, name, scope, permissions, builtin_baseline, built_in)
VALUES (@id, @key::text, @name, @scope, @permissions, @permissions, true)
ON CONFLICT (key) DO NOTHING;

-- name: LockBuiltinRole :one
SELECT id, permissions, builtin_baseline
FROM roles
WHERE key = @key::text
FOR UPDATE;

-- name: SetBuiltinRolePermissions :exec
UPDATE roles
SET permissions = @permissions, builtin_baseline = @baseline
WHERE id = @id;

-- name: LockRole :one
SELECT id, key, scope, built_in
FROM roles
WHERE id = @id
FOR UPDATE;

-- name: UpdateRole :exec
UPDATE roles
SET name = @name, permissions = @permissions
WHERE id = @id;

-- name: DeleteCustomRole :execrows
DELETE FROM roles
WHERE id = @id AND NOT built_in;

-- name: RoleIsBuiltin :one
SELECT built_in FROM roles WHERE id = @id;
