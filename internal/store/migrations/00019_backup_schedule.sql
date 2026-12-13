-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Scheduled backups (ADR 30): set up by system admins, written to a
-- directory on the server and/or an S3-compatible bucket.

-- +goose Up
CREATE TABLE backup_schedule (
    id              INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled         INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    -- daily, or weekly on weekday (0 Sunday … 6 Saturday), at time_of_day
    -- (HH:MM) in the instance time zone.
    frequency       TEXT    NOT NULL DEFAULT 'daily' CHECK (frequency IN ('daily', 'weekly')),
    weekday         INTEGER NOT NULL DEFAULT 0 CHECK (weekday BETWEEN 0 AND 6),
    time_of_day     TEXT    NOT NULL DEFAULT '02:15' CHECK (time_of_day GLOB '[0-2][0-9]:[0-5][0-9]'),
    -- Archives kept at each destination; older ones are deleted.
    keep            INTEGER NOT NULL DEFAULT 14 CHECK (keep BETWEEN 1 AND 365),
    -- A directory on the server.
    dir_enabled     INTEGER NOT NULL DEFAULT 0 CHECK (dir_enabled IN (0, 1)),
    dir             TEXT    NOT NULL DEFAULT '' CHECK (length(dir) <= 1000),
    dir_encrypt     INTEGER NOT NULL DEFAULT 1 CHECK (dir_encrypt IN (0, 1)),
    -- An S3-compatible bucket; always encrypted.
    s3_enabled      INTEGER NOT NULL DEFAULT 0 CHECK (s3_enabled IN (0, 1)),
    s3_endpoint     TEXT    NOT NULL DEFAULT '' CHECK (length(s3_endpoint) <= 300),
    s3_region       TEXT    NOT NULL DEFAULT '' CHECK (length(s3_region) <= 100),
    s3_bucket       TEXT    NOT NULL DEFAULT '' CHECK (length(s3_bucket) <= 100),
    s3_prefix       TEXT    NOT NULL DEFAULT '' CHECK (length(s3_prefix) <= 300),
    s3_access_key   TEXT    NOT NULL DEFAULT '' CHECK (length(s3_access_key) <= 300),
    -- Sealed with secretbox (context "backup:s3").
    s3_secret_key   BLOB,
    -- The scheduled time the last scheduled run was for, so a time is run
    -- once, and one missed while Linnet was down is caught up.
    last_scheduled_at  TEXT    CHECK (last_scheduled_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                            CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;
INSERT INTO backup_schedule (id) VALUES (1);

-- +goose StatementBegin
CREATE TRIGGER backup_schedule_set_updated_at AFTER UPDATE OF enabled, frequency, weekday, time_of_day, keep, dir_enabled, dir, dir_encrypt, s3_enabled, s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key, s3_secret_key ON backup_schedule
BEGIN
    UPDATE backup_schedule SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- Runs, newest kept: for the admin page and metrics.
CREATE TABLE backup_runs (
    id          TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    trigger     TEXT    NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    started_at  TEXT    NOT NULL CHECK (started_at GLOB '????-??-??T??:??:??.??????Z'),
    finished_at TEXT    CHECK (finished_at GLOB '????-??-??T??:??:??.??????Z'),
    ok          INTEGER NOT NULL DEFAULT 0 CHECK (ok IN (0, 1)),
    file        TEXT    NOT NULL DEFAULT '' CHECK (length(file) <= 300),
    size        INTEGER NOT NULL DEFAULT 0 CHECK (size >= 0),
    -- One line per destination: what happened there.
    detail      TEXT    NOT NULL DEFAULT '' CHECK (length(detail) <= 2000)
) STRICT;
CREATE INDEX backup_runs_started_idx ON backup_runs (started_at);

-- +goose Down
DROP TABLE backup_runs;
DROP TABLE backup_schedule;
