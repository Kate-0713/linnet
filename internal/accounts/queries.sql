-- name: ListUsers :many
-- Cursor pagination by ID (UUIDv7, so creation order).
SELECT u.id, u.username, u.display_name, u.email, u.active, u.created_at,
       (u.mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local')::boolean AS is_local,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local' AND i.password_hash IS NOT NULL)::boolean AS has_password,
       COALESCE((SELECT array_agg(p.name ORDER BY p.position, p.name) FROM identities i
                 JOIN auth_providers p ON p.id = i.auth_provider_id
                 WHERE i.user_id = u.id), '{}')::text[] AS providers
FROM users u
WHERE (sqlc.narg(after)::uuid IS NULL OR u.id > sqlc.narg(after)::uuid)
  -- @pattern is a LIKE pattern with the caller's wildcards escaped.
  AND (sqlc.narg(pattern)::text IS NULL
       OR u.username ILIKE sqlc.narg(pattern)::text
       OR u.display_name ILIKE sqlc.narg(pattern)::text
       OR u.email ILIKE sqlc.narg(pattern)::text)
ORDER BY u.id
LIMIT @max_rows;

-- name: GetUser :one
SELECT u.id, u.username, u.display_name, u.email, u.active, u.created_at,
       (u.mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local')::boolean AS is_local,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local' AND i.password_hash IS NOT NULL)::boolean AS has_password,
       COALESCE((SELECT array_agg(p.name ORDER BY p.position, p.name) FROM identities i
                 JOIN auth_providers p ON p.id = i.auth_provider_id
                 WHERE i.user_id = u.id), '{}')::text[] AS providers
FROM users u
WHERE u.id = @id;

-- name: LockUser :one
SELECT u.id, u.username, u.active,
       (u.mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local')::boolean AS is_local,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local' AND i.password_hash IS NOT NULL)::boolean AS has_password,
       EXISTS (SELECT 1 FROM user_global_roles g JOIN roles r ON r.id = g.role_id
               WHERE g.user_id = u.id AND r.key = 'system.admin')::boolean AS is_system_admin
FROM users u
WHERE u.id = @id
FOR UPDATE OF u;

-- name: InsertUser :exec
INSERT INTO users (id, username, email, display_name) VALUES (@id, @username, @email, @display_name);

-- name: InsertLocalIdentityNoPassword :exec
INSERT INTO identities (id, user_id, provider, subject)
VALUES (@id, @user_id::uuid, 'local', (@user_id::uuid)::text);

-- name: DeleteUnusedTokens :exec
DELETE FROM account_tokens WHERE user_id = @user_id AND used_at IS NULL;

-- name: InsertToken :exec
INSERT INTO account_tokens (id, token_hash, user_id, kind, created_by, expires_at)
VALUES (@id, @token_hash, @user_id, @kind, @created_by, @expires_at);

-- name: LockToken :one
SELECT t.id, t.user_id, t.kind, t.expires_at, t.used_at,
       u.username, u.display_name, u.active
FROM account_tokens t
JOIN users u ON u.id = t.user_id
WHERE t.token_hash = @token_hash
FOR UPDATE OF t;

-- name: GetToken :one
SELECT t.kind, t.expires_at, t.used_at, u.username, u.display_name, u.active
FROM account_tokens t
JOIN users u ON u.id = t.user_id
WHERE t.token_hash = @token_hash;

-- name: ConsumeToken :exec
UPDATE account_tokens SET used_at = @now::timestamptz WHERE id = @id;

-- name: SetLocalPassword :execrows
-- Also clears any lockout: the admin-issued link proves who this is.
UPDATE identities
SET password_hash = @password_hash, failed_attempts = 0, locked_until = NULL
WHERE user_id = @user_id AND provider = 'local';

-- name: SetUserActive :exec
UPDATE users SET active = @active WHERE id = @id;

-- name: ClearMFA :exec
UPDATE users SET mfa_secret = NULL, mfa_enabled_at = NULL, mfa_last_step = NULL WHERE id = @id;

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = @user_id;

-- name: EndUserSessions :exec
-- Ends every session and pending MFA login for the user.
WITH s AS (DELETE FROM sessions WHERE sessions.user_id = @user_id)
DELETE FROM mfa_challenges WHERE mfa_challenges.user_id = @user_id;

-- name: AdminGuardLock :exec
-- Serialises changes that could remove the last active system admin.
SELECT pg_advisory_xact_lock(@key::bigint);

-- name: CountOtherActiveSystemAdmins :one
SELECT count(DISTINCT u.id)
FROM users u
JOIN user_global_roles g ON g.user_id = u.id
JOIN roles r ON r.id = g.role_id
WHERE r.key = 'system.admin' AND u.active AND u.id <> @user_id;

-- name: DeleteExpiredTokens :execrows
DELETE FROM account_tokens WHERE expires_at <= @now OR used_at IS NOT NULL;
