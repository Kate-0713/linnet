-- name: ListProviders :many
SELECT p.*, (SELECT count(*) FROM identities i WHERE i.auth_provider_id = p.id) AS identity_count
FROM auth_providers p
ORDER BY p.position, lower(p.name);

-- name: GetProvider :one
SELECT p.*, (SELECT count(*) FROM identities i WHERE i.auth_provider_id = p.id) AS identity_count
FROM auth_providers p
WHERE p.id = @id;

-- name: EnabledProviders :many
SELECT * FROM auth_providers WHERE enabled AND kind = @kind ORDER BY position, lower(name);

-- name: InsertProvider :exec
INSERT INTO auth_providers (id, kind, name, enabled, config, secret, link_by_username, position)
VALUES (@id, @kind, @name, @enabled, @config, @secret, @link_by_username, @position);

-- name: UpdateProvider :exec
UPDATE auth_providers
SET name = @name, enabled = @enabled, config = @config, secret = @secret,
    link_by_username = @link_by_username, position = @position
WHERE id = @id;

-- name: DeleteProvider :execrows
DELETE FROM auth_providers WHERE id = @id;
