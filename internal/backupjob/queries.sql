-- name: GetSchedule :one
SELECT * FROM backup_schedule WHERE id = 1;

-- name: SaveSchedule :exec
UPDATE backup_schedule
SET enabled = @enabled, frequency = @frequency, weekday = @weekday, time_of_day = @time_of_day, keep = @keep,
    dir_enabled = @dir_enabled, dir = @dir, dir_encrypt = @dir_encrypt,
    s3_enabled = @s3_enabled, s3_endpoint = @s3_endpoint, s3_region = @s3_region, s3_bucket = @s3_bucket,
    s3_prefix = @s3_prefix, s3_access_key = @s3_access_key
WHERE id = 1;

-- name: SetS3Secret :exec
UPDATE backup_schedule SET s3_secret_key = @s3_secret_key WHERE id = 1;

-- name: SetLastScheduled :exec
UPDATE backup_schedule SET last_scheduled_at = @last_scheduled_at WHERE id = 1;

-- name: StartRun :exec
INSERT INTO backup_runs (id, trigger, started_at) VALUES (@id, @trigger, @started_at);

-- name: FinishRun :exec
UPDATE backup_runs SET finished_at = @finished_at, ok = @ok, file = @file, size = @size, detail = @detail WHERE id = @id;

-- name: RecentRuns :many
SELECT * FROM backup_runs ORDER BY started_at DESC LIMIT 30;

-- name: LastSuccess :one
SELECT CAST(coalesce(max(finished_at), '') AS TEXT) FROM backup_runs WHERE ok = 1;

-- name: PruneRuns :exec
DELETE FROM backup_runs WHERE id NOT IN (SELECT id FROM backup_runs ORDER BY started_at DESC LIMIT 100);

-- name: AbandonRuns :exec
-- Runs left unfinished by a restart.
UPDATE backup_runs SET finished_at = @now, ok = 0, detail = 'Linnet stopped during the backup'
WHERE finished_at IS NULL;
