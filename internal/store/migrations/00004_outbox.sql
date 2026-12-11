-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Transactional outbox (ADR 15).
--
-- outbox_events are written in the same transaction as the change they
-- describe. The dispatcher fans each one out to one outbox_deliveries row
-- per target, then delivers and retries per target.

-- +goose Up
CREATE TABLE outbox_events (
    id            TEXT NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    -- e.g. ticket.created, sla.breached: ^[a-z]+(\.[a-z_]+)+$
    type          TEXT NOT NULL CHECK (
                      type GLOB '[a-z]*.[a-z_]*'
                      AND type NOT GLOB '*[^a-z_.]*'
                      AND type NOT GLOB '*.' AND type NOT GLOB '*..*'),
    -- Internal events only ever reach targets marked internal.
    visibility    TEXT NOT NULL CHECK (visibility IN ('public', 'internal')),
    -- The full envelope sent to targets, snapshotted at commit time.
    payload       TEXT NOT NULL CHECK (json_valid(payload) AND json_type(payload) = 'object'),
    -- Set once fanned out to targets (possibly none).
    dispatched_at TEXT CHECK (dispatched_at GLOB '????-??-??T??:??:??.??????Z'),
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;
-- Undispatched events, oldest first. UUIDv7 IDs sort by creation time.
CREATE INDEX outbox_events_pending_idx ON outbox_events (id) WHERE dispatched_at IS NULL;
CREATE INDEX outbox_events_created_idx ON outbox_events (created_at);
CREATE INDEX outbox_events_dept_idx ON outbox_events (department_id, id);

-- The payload and type never change once written; only dispatched_at
-- (and updated_at, kept by its trigger) may.
-- +goose StatementBegin
CREATE TRIGGER outbox_events_immutable BEFORE UPDATE OF id, department_id, type, visibility, payload, created_at ON outbox_events
BEGIN
    SELECT RAISE(ABORT, 'outbox_events are immutable');
END;
-- +goose StatementEnd

CREATE TABLE outbox_deliveries (
    id              TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    event_id        TEXT    NOT NULL REFERENCES outbox_events (id) ON DELETE CASCADE,
    -- Copied from the event, so a department's deliveries can be listed
    -- without a join and scoped like every other table (ADR 3).
    department_id   TEXT    NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    -- The sink (webhook, matrix, email) and the target within it.
    sink            TEXT    NOT NULL CHECK (sink <> '' AND sink NOT GLOB '*[^a-z_]*'),
    target          TEXT    NOT NULL CHECK (length(target) BETWEEN 1 AND 200),
    attempts        INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TEXT    NOT NULL CHECK (next_attempt_at GLOB '????-??-??T??:??:??.??????Z'),
    -- No retries after this: the spec's 24 hours from the event.
    expires_at      TEXT    NOT NULL CHECK (expires_at GLOB '????-??-??T??:??:??.??????Z'),
    last_error      TEXT    CHECK (length(last_error) <= 1000),
    delivered_at    TEXT    CHECK (delivered_at GLOB '????-??-??T??:??:??.??????Z'),
    failed_at       TEXT    CHECK (failed_at GLOB '????-??-??T??:??:??.??????Z'),
    created_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                            CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                            CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    CONSTRAINT outbox_deliveries_once UNIQUE (event_id, sink, target),
    CONSTRAINT outbox_deliveries_one_outcome CHECK (delivered_at IS NULL OR failed_at IS NULL)
) STRICT;
-- Due deliveries.
CREATE INDEX outbox_deliveries_due_idx ON outbox_deliveries (next_attempt_at)
    WHERE delivered_at IS NULL AND failed_at IS NULL;
CREATE INDEX outbox_deliveries_dept_idx ON outbox_deliveries (department_id, id);

-- A delivery's department is its event's. (A composite foreign key would
-- need a UNIQUE (id, department_id) on outbox_events; this is simpler.)
-- +goose StatementBegin
CREATE TRIGGER outbox_deliveries_same_department BEFORE INSERT ON outbox_deliveries
WHEN NEW.department_id IS NOT (SELECT department_id FROM outbox_events WHERE id = NEW.event_id)
BEGIN
    SELECT RAISE(ABORT, 'FOREIGN KEY constraint failed: delivery department differs from its event');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER outbox_events_set_updated_at AFTER UPDATE ON outbox_events
BEGIN
    UPDATE outbox_events SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER outbox_deliveries_set_updated_at AFTER UPDATE ON outbox_deliveries
BEGIN
    UPDATE outbox_deliveries SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE outbox_deliveries;
DROP TABLE outbox_events;
