-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Usernames: every account signs in with a username, whatever its source.
--
-- users.username is unique across all accounts (case-insensitive), so a
-- username always means one person. A directory login whose username belongs
-- to a different account is refused, never merged: accounts are linked by
-- an admin.
--
-- Local identities stop carrying the login name: their subject becomes the
-- user ID, so users.username is the single source of truth and renaming a
-- user can't leave a stale login behind.

-- +goose Up
ALTER TABLE users ADD COLUMN username text;

-- Backfill (pre-release data only): the local part of the old login, cleaned
-- to the username format, with a numeric suffix on clashes.
WITH base AS (
    SELECT u.id,
           COALESCE(NULLIF(regexp_replace(regexp_replace(split_part(i.subject, '@', 1),
                    '[^A-Za-z0-9._-]', '', 'g'), '^[^A-Za-z0-9]+', ''), ''), 'user') AS b
    FROM users u
    LEFT JOIN identities i ON i.user_id = u.id AND i.provider = 'local'
), numbered AS (
    SELECT id, left(b, 56) AS b, row_number() OVER (PARTITION BY lower(left(b, 56)) ORDER BY id) AS rn
    FROM base
)
UPDATE users u
SET username = CASE WHEN n.rn = 1 THEN n.b ELSE n.b || '-' || n.rn END
FROM numbered n
WHERE n.id = u.id;

ALTER TABLE users ALTER COLUMN username SET NOT NULL;
ALTER TABLE users ADD CONSTRAINT users_username_format
    CHECK (username ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$');
CREATE UNIQUE INDEX users_username_lower_key ON users (lower(username));

UPDATE identities SET subject = user_id::text WHERE provider = 'local';

-- +goose Down
UPDATE identities i SET subject = lower(u.username)
FROM users u
WHERE u.id = i.user_id AND i.provider = 'local';
ALTER TABLE users DROP COLUMN username;
