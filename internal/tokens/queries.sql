-- API tokens belong to one user: every query a person can reach takes
-- user_id. Authenticate looks up by hash.

-- name: ListTokens :many
SELECT id, user_id, name, prefix, scopes, expires_at, last_used_at, last_used_ip, created_at
FROM api_tokens WHERE user_id = @user_id ORDER BY created_at DESC;

-- name: CountTokens :one
SELECT count(*) FROM api_tokens WHERE user_id = @user_id;

-- name: InsertToken :exec
INSERT INTO api_tokens (id, user_id, name, prefix, hash, scopes, expires_at)
VALUES (@id, @user_id, @name, @prefix, @hash, @scopes, @expires_at);

-- name: DeleteToken :execrows
DELETE FROM api_tokens WHERE id = @id AND user_id = @user_id;

-- name: TokenByHash :one
SELECT t.id, t.user_id, t.name, t.scopes, t.expires_at, t.last_used_at, u.username, u.active
FROM api_tokens t JOIN users u ON u.id = t.user_id
WHERE t.hash = @hash;

-- name: TouchToken :exec
-- At most once a minute per token: SQLite has one writer.
UPDATE api_tokens SET last_used_at = @now, last_used_ip = @ip
WHERE id = @id AND (last_used_at IS NULL OR last_used_at < @stale_before);

-- name: DeleteExpiredTokens :execrows
DELETE FROM api_tokens WHERE expires_at IS NOT NULL AND expires_at < @before;
