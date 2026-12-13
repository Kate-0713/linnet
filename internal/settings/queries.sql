-- name: GetSettings :one
SELECT timezone, updated_at FROM instance_settings WHERE id = 1;

-- name: SetTimezone :exec
UPDATE instance_settings SET timezone = @timezone WHERE id = 1;

-- name: PrivateDestinations :one
SELECT private_destinations FROM instance_settings WHERE id = 1;

-- name: SetPrivateDestinations :exec
UPDATE instance_settings SET private_destinations = @private_destinations WHERE id = 1;

-- name: MetricsTokenHash :one
SELECT metrics_token_hash FROM instance_settings WHERE id = 1;

-- name: SetMetricsTokenHash :exec
UPDATE instance_settings SET metrics_token_hash = @metrics_token_hash WHERE id = 1;

-- name: ReleaseCheck :one
SELECT release_check FROM instance_settings WHERE id = 1;

-- name: SetReleaseCheck :exec
UPDATE instance_settings SET release_check = @release_check WHERE id = 1;
