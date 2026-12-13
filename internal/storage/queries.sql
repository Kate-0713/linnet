-- name: Get :one
SELECT * FROM attachment_storage WHERE id = 1;

-- name: SaveS3 :exec
UPDATE attachment_storage
SET s3_endpoint = @s3_endpoint, s3_region = @s3_region, s3_bucket = @s3_bucket, s3_prefix = @s3_prefix,
    s3_access_key = @s3_access_key
WHERE id = 1;

-- name: SetSecret :exec
UPDATE attachment_storage SET s3_secret_key = @s3_secret_key WHERE id = 1;

-- name: StartMove :exec
UPDATE attachment_storage
SET move_state = 'moving', move_to = @move_to, move_done = 0, move_total = @move_total, move_missing = 0,
    move_error = '', move_started_at = @now, move_finished_at = NULL
WHERE id = 1;

-- name: MoveProgress :exec
UPDATE attachment_storage SET move_done = @move_done, move_missing = @move_missing, move_total = @move_total WHERE id = 1;

-- name: FinishMove :exec
-- The store switches in the same statement the move is recorded done.
UPDATE attachment_storage
SET backend = move_to, move_state = 'done', move_done = @move_done, move_missing = @move_missing, move_finished_at = @now
WHERE id = 1 AND move_state = 'moving';

-- name: FailMove :exec
UPDATE attachment_storage SET move_state = 'failed', move_error = @move_error, move_finished_at = @now
WHERE id = 1 AND move_state = 'moving';

-- name: AttachmentIDs :many
-- Every file Linnet should have, oldest first (IDs are UUIDv7).
SELECT id FROM attachments ORDER BY id;
