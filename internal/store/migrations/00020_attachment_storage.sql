-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Where attachments are kept (ADR 31): the data directory, or an
-- S3-compatible bucket, encrypted by Linnet. System admins move them.

-- +goose Up
CREATE TABLE attachment_storage (
    id               INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    backend          TEXT    NOT NULL DEFAULT 'fs' CHECK (backend IN ('fs', 's3')),
    s3_endpoint      TEXT    NOT NULL DEFAULT '' CHECK (length(s3_endpoint) <= 300),
    s3_region        TEXT    NOT NULL DEFAULT '' CHECK (length(s3_region) <= 100),
    s3_bucket        TEXT    NOT NULL DEFAULT '' CHECK (length(s3_bucket) <= 100),
    s3_prefix        TEXT    NOT NULL DEFAULT '' CHECK (length(s3_prefix) <= 300),
    s3_access_key    TEXT    NOT NULL DEFAULT '' CHECK (length(s3_access_key) <= 300),
    -- Sealed with secretbox (context "attachments:s3").
    s3_secret_key    BLOB,
    -- A move between stores: copying, or how the last one ended.
    move_state       TEXT    NOT NULL DEFAULT 'idle' CHECK (move_state IN ('idle', 'moving', 'failed', 'done')),
    move_to          TEXT    NOT NULL DEFAULT '' CHECK (move_to IN ('', 'fs', 's3')),
    move_done        INTEGER NOT NULL DEFAULT 0 CHECK (move_done >= 0),
    move_total       INTEGER NOT NULL DEFAULT 0 CHECK (move_total >= 0),
    move_missing     INTEGER NOT NULL DEFAULT 0 CHECK (move_missing >= 0),
    move_error       TEXT    NOT NULL DEFAULT '' CHECK (length(move_error) <= 500),
    move_started_at  TEXT    CHECK (move_started_at GLOB '????-??-??T??:??:??.??????Z'),
    move_finished_at TEXT    CHECK (move_finished_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at       TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                             CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;
INSERT INTO attachment_storage (id) VALUES (1);

-- +goose StatementBegin
CREATE TRIGGER attachment_storage_set_updated_at AFTER UPDATE OF backend, s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key, s3_secret_key ON attachment_storage
BEGIN
    UPDATE attachment_storage SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE attachment_storage;
