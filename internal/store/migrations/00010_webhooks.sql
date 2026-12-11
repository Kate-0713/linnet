-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Webhooks (v2 step 4; ADR 17): department-scoped targets for the outbox.

-- +goose Up
CREATE TABLE webhooks (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT    NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    name          TEXT    NOT NULL CHECK (trim(name) <> '' AND length(name) <= 100),
    -- generic: signed JSON POSTs. matrix arrives with the Matrix sender.
    kind          TEXT    NOT NULL DEFAULT 'generic' CHECK (kind IN ('generic', 'matrix')),
    url           TEXT    NOT NULL CHECK (length(url) BETWEEN 8 AND 2000
                                          AND (url GLOB 'https://*' OR url GLOB 'http://*')),
    -- The signing secret, sealed with secretbox (context "webhook:<id>").
    secret        BLOB    NOT NULL CHECK (length(secret) > 0),
    -- Event types it wants: ["ticket.created", …].
    events        TEXT    NOT NULL CHECK (json_valid(events) AND json_type(events) = 'array' AND json_array_length(events) > 0),
    -- Internal webhooks also get internal events (notes, tags, SLAs); the
    -- outbox enforces it (ADR 15). Requester-facing channels stay public.
    internal      INTEGER NOT NULL DEFAULT 0 CHECK (internal IN (0, 1)),
    active        INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (id, department_id)
) STRICT;
CREATE UNIQUE INDEX webhooks_dept_name_key ON webhooks (department_id, lower(name));

-- +goose StatementBegin
CREATE TRIGGER webhooks_set_updated_at AFTER UPDATE ON webhooks
BEGIN
    UPDATE webhooks SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- Private networks webhooks may reach (CIDRs). Loopback, private, link-local
-- and other special addresses are refused unless listed here (SSRF).
-- Expand only.
ALTER TABLE instance_settings ADD COLUMN private_destinations TEXT NOT NULL DEFAULT '[]'
    CHECK (json_valid(private_destinations) AND json_type(private_destinations) = 'array');

-- +goose Down
ALTER TABLE instance_settings DROP COLUMN private_destinations;
DROP TABLE webhooks;
