-- name: GetSettings :one
SELECT timezone, updated_at FROM instance_settings WHERE id = 1;

-- name: SetTimezone :exec
UPDATE instance_settings SET timezone = @timezone WHERE id = 1;
