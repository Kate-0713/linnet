-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Personal API tokens (v2 step 5; ADR 20). Stored hashed only: SHA-256 of
-- the whole token, which is 32 random bytes, so a fast hash is enough.

-- +goose Up
CREATE TABLE api_tokens (
    id           TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL CHECK (trim(name) <> '' AND length(name) <= 100),
    -- The first characters of the token, to tell tokens apart in lists.
    prefix       TEXT    NOT NULL CHECK (length(prefix) BETWEEN 8 AND 16),
    hash         BLOB    NOT NULL UNIQUE CHECK (length(hash) = 32),
    -- ["tickets:read", …]: what the token may do, at most; the owner's live
    -- permissions still apply on every request.
    scopes       TEXT    NOT NULL CHECK (json_valid(scopes) AND json_type(scopes) = 'array' AND json_array_length(scopes) > 0),
    expires_at   TEXT    CHECK (expires_at GLOB '????-??-??T??:??:??.??????Z'),
    last_used_at TEXT    CHECK (last_used_at GLOB '????-??-??T??:??:??.??????Z'),
    last_used_ip TEXT    NOT NULL DEFAULT '' CHECK (length(last_used_ip) <= 64),
    created_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                         CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                         CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;
CREATE INDEX api_tokens_user_idx ON api_tokens (user_id);
CREATE UNIQUE INDEX api_tokens_user_name_key ON api_tokens (user_id, lower(name));

-- +goose StatementBegin
CREATE TRIGGER api_tokens_set_updated_at AFTER UPDATE OF name, scopes, expires_at ON api_tokens
BEGIN
    UPDATE api_tokens SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE api_tokens;
