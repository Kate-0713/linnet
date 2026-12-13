-- Idempotency keys belong to a user: every query takes user_id.

-- name: ReserveKey :execrows
-- Claims a key for a first request. 0 rows: someone already has it.
-- created_at comes from the service's clock, the one expiry is judged by.
INSERT INTO idempotency_keys (user_id, key, method, path, request_hash, created_at)
VALUES (@user_id, @key, @method, @path, @request_hash, @created_at)
ON CONFLICT (user_id, key) DO NOTHING;

-- name: GetKey :one
SELECT method, path, request_hash, status, replayable, content_type, location, body, created_at
FROM idempotency_keys WHERE user_id = @user_id AND key = @key;

-- name: FinishKey :exec
UPDATE idempotency_keys
SET status = @status, replayable = @replayable, content_type = @content_type,
    location = @location, body = @body, request_hash = @request_hash
WHERE user_id = @user_id AND key = @key AND status = 0;

-- name: ReleaseKey :exec
-- After a server error, or a request that failed before it was handled:
-- the key may be used again.
DELETE FROM idempotency_keys WHERE user_id = @user_id AND key = @key AND status = 0;

-- name: DeleteExpiredKeys :execrows
DELETE FROM idempotency_keys WHERE created_at < @before;
