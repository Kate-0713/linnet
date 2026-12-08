-- name: InsertEntry :exec
INSERT INTO audit_log (id, actor_id, actor_username, action, target_type, target_id, details, ip)
VALUES (@id, @actor_id, @actor_username, @action, @target_type, @target_id, @details, @ip);
