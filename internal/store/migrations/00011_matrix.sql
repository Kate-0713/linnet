-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Matrix rooms (v2 step 4; ADR 18) are webhooks of kind 'matrix': url is
-- the homeserver's base URL, secret the bot's sealed access token, and
-- matrix_room the room to post in. Expand only.

-- +goose Up
ALTER TABLE webhooks ADD COLUMN matrix_room TEXT
    CHECK (matrix_room IS NULL OR (length(matrix_room) BETWEEN 2 AND 255 AND matrix_room GLOB '!*'
                               AND matrix_room NOT GLOB '*[ /' || char(9, 10, 13) || ']*'));

-- A Matrix row needs a room and an https homeserver; a generic one has no room.
-- +goose StatementBegin
CREATE TRIGGER webhooks_kind_insert BEFORE INSERT ON webhooks
WHEN (NEW.kind = 'matrix') <> (NEW.matrix_room IS NOT NULL)
  OR (NEW.kind = 'matrix' AND NEW.url NOT GLOB 'https://*')
BEGIN
    SELECT RAISE(ABORT, 'CHECK constraint failed: webhooks kind and matrix_room');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER webhooks_kind_update BEFORE UPDATE OF kind, matrix_room, url ON webhooks
WHEN (NEW.kind = 'matrix') <> (NEW.matrix_room IS NOT NULL)
  OR (NEW.kind = 'matrix' AND NEW.url NOT GLOB 'https://*')
BEGIN
    SELECT RAISE(ABORT, 'CHECK constraint failed: webhooks kind and matrix_room');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER webhooks_kind_update;
DROP TRIGGER webhooks_kind_insert;
ALTER TABLE webhooks DROP COLUMN matrix_room;
