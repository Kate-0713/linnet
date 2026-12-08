-- name: LockLocalLogin :one
-- Locks the identity row so concurrent guesses are counted one at a time.
SELECT i.id AS identity_id, i.user_id, i.password_hash, i.failed_attempts, i.locked_until, u.active
FROM identities i
JOIN users u ON u.id = i.user_id
WHERE i.provider = 'local' AND lower(i.subject) = lower(@login::text)
FOR UPDATE OF i;

-- name: RecordLoginFailure :exec
UPDATE identities
SET failed_attempts = @failed_attempts, locked_until = sqlc.narg(locked_until)
WHERE id = @id;

-- name: RecordLoginSuccess :exec
UPDATE identities
SET failed_attempts = 0,
    locked_until    = NULL,
    last_login_at   = @now::timestamptz,
    password_hash   = COALESCE(sqlc.narg(new_hash), password_hash)
WHERE id = @id;

-- name: CreateSession :exec
INSERT INTO sessions (id, token_hash, user_id, csrf_token, last_seen_at, expires_at, user_agent, ip)
VALUES (@id, @token_hash, @user_id, @csrf_token, @now, @expires_at, @user_agent, @ip);

-- name: GetSession :one
SELECT s.id, s.user_id, s.csrf_token, s.last_seen_at, s.expires_at,
       u.email, u.display_name, u.active
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = @token_hash;

-- name: TouchSession :exec
-- Updates last_seen_at at most once per interval to avoid a write per request.
UPDATE sessions SET last_seen_at = @now
WHERE id = @id AND last_seen_at < @stale_before;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = @id;

-- name: DeleteSessionByToken :exec
DELETE FROM sessions WHERE token_hash = @token_hash;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= @now OR last_seen_at <= @idle_cutoff;

-- name: AnyUsers :one
SELECT EXISTS (SELECT 1 FROM users) AS any;

-- name: SetupLock :exec
-- Serialises setup attempts across replicas for the rest of the transaction.
SELECT pg_advisory_xact_lock(@key::bigint);

-- name: InsertUser :exec
INSERT INTO users (id, email, display_name) VALUES (@id, @email, @display_name);

-- name: InsertLocalIdentity :exec
INSERT INTO identities (id, user_id, provider, subject, password_hash)
VALUES (@id, @user_id, 'local', @subject, @password_hash);

-- name: GrantGlobalRole :execrows
INSERT INTO user_global_roles (user_id, role_id)
SELECT @user_id, id FROM roles WHERE key = @role_key::text AND scope = 'global';

-- name: InsertDepartment :exec
INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (@id, @name, @slug, @ticket_prefix);
