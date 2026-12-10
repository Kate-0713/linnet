-- name: ListUsers :many
-- Cursor pagination by ID (UUIDv7, so creation order).
SELECT u.id, u.username, u.display_name, u.email, u.active, u.created_at,
       CAST(u.mfa_enabled_at IS NOT NULL AS BOOLEAN) AS mfa_enabled,
       CAST(EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local') AS BOOLEAN) AS is_local,
       CAST(EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local' AND i.password_hash IS NOT NULL) AS BOOLEAN) AS has_password,
       CAST(COALESCE((SELECT json_group_array(name) FROM (
                          SELECT p.name FROM identities i
                          JOIN auth_providers p ON p.id = i.auth_provider_id
                          WHERE i.user_id = u.id
                          ORDER BY p.position, p.name)), '[]') AS text_list) AS providers
FROM users u
WHERE (CAST(sqlc.narg(after) AS uuid_text) IS NULL OR u.id > CAST(sqlc.narg(after) AS uuid_text))
  -- A substring match ignoring case. casefold() folds beyond ASCII,
  -- which lower() and LIKE don't, and instr() needs no wildcard escaping.
  AND (CAST(sqlc.narg(search) AS TEXT) IS NULL
       OR instr(casefold(u.username), casefold(CAST(sqlc.narg(search) AS TEXT))) > 0
       OR instr(casefold(u.display_name), casefold(CAST(sqlc.narg(search) AS TEXT))) > 0
       OR instr(casefold(u.email), casefold(CAST(sqlc.narg(search) AS TEXT))) > 0)
ORDER BY u.id
LIMIT @max_rows;

-- name: GetUser :one
SELECT u.id, u.username, u.display_name, u.email, u.active, u.created_at,
       CAST(u.mfa_enabled_at IS NOT NULL AS BOOLEAN) AS mfa_enabled,
       CAST(EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local') AS BOOLEAN) AS is_local,
       CAST(EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local' AND i.password_hash IS NOT NULL) AS BOOLEAN) AS has_password,
       CAST(COALESCE((SELECT json_group_array(name) FROM (
                          SELECT p.name FROM identities i
                          JOIN auth_providers p ON p.id = i.auth_provider_id
                          WHERE i.user_id = u.id
                          ORDER BY p.position, p.name)), '[]') AS text_list) AS providers
FROM users u
WHERE u.id = @id;

-- name: LockUser :one
SELECT u.id, u.username, u.active,
       CAST(u.mfa_enabled_at IS NOT NULL AS BOOLEAN) AS mfa_enabled,
       CAST(EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local') AS BOOLEAN) AS is_local,
       CAST(EXISTS (SELECT 1 FROM identities i WHERE i.user_id = u.id AND i.provider = 'local' AND i.password_hash IS NOT NULL) AS BOOLEAN) AS has_password,
       CAST(EXISTS (SELECT 1 FROM user_global_roles g JOIN roles r ON r.id = g.role_id
               WHERE g.user_id = u.id AND r.key = 'system.admin') AS BOOLEAN) AS is_system_admin
FROM users u
WHERE u.id = @id;

-- name: InsertUser :exec
INSERT INTO users (id, username, email, display_name) VALUES (@id, @username, @email, @display_name);

-- name: InsertLocalIdentityNoPassword :exec
INSERT INTO identities (id, user_id, provider, subject)
VALUES (@id, CAST(@user_id AS uuid_text), 'local', CAST(@user_id AS uuid_text));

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
WHERE t.token_hash = @token_hash;

-- name: GetToken :one
SELECT t.kind, t.expires_at, t.used_at, u.username, u.display_name, u.active
FROM account_tokens t
JOIN users u ON u.id = t.user_id
WHERE t.token_hash = @token_hash;

-- name: ConsumeToken :exec
UPDATE account_tokens SET used_at = CAST(@now AS time_text) WHERE id = @id;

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
-- Ends every session for the user. Call EndUserChallenges with it.
DELETE FROM sessions WHERE user_id = @user_id;

-- name: EndUserChallenges :exec
-- Ends every pending MFA login for the user.
DELETE FROM mfa_challenges WHERE user_id = @user_id;

-- name: CountOtherActiveSystemAdmins :one
SELECT count(DISTINCT u.id)
FROM users u
JOIN user_global_roles g ON g.user_id = u.id
JOIN roles r ON r.id = g.role_id
WHERE r.key = 'system.admin' AND u.active AND u.id <> @user_id;

-- name: DeleteExpiredTokens :execrows
DELETE FROM account_tokens WHERE expires_at <= @now OR used_at IS NOT NULL;
