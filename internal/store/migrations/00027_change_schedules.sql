-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Recurring standard changes (v3 step 6; ADR 39). Their own table: adding a
-- second kind of template to recurring_schedules would mean rebuilding a
-- table that tickets refer to.

-- +goose Up

CREATE TABLE change_schedules (
    id                 TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id      TEXT    NOT NULL,
    change_template_id TEXT    NOT NULL,
    -- RFC 5545 RRULE without DTSTART; starts_at and timezone anchor it. The
    -- occurrences are planned starts.
    rrule              TEXT    NOT NULL CHECK (rrule <> '' AND length(rrule) <= 500),
    timezone           TEXT    NOT NULL CHECK (timezone <> ''),
    starts_at          TEXT    NOT NULL CHECK (starts_at GLOB '????-??-??T??:??:??.??????Z'),
    -- How far ahead of its planned start a change is raised.
    lead_minutes       INTEGER NOT NULL CHECK (lead_minutes BETWEEN 0 AND 43200),
    -- The next planned start, and when to raise its change.
    next_planned_at    TEXT    CHECK (next_planned_at GLOB '????-??-??T??:??:??.??????Z'),
    next_run_at        TEXT    CHECK (next_run_at GLOB '????-??-??T??:??:??.??????Z'),
    -- The latest planned start dealt with: never raised a second time.
    last_planned_at    TEXT    CHECK (last_planned_at GLOB '????-??-??T??:??:??.??????Z'),
    last_run_at        TEXT    CHECK (last_run_at GLOB '????-??-??T??:??:??.??????Z'),
    last_result        TEXT    CHECK (last_result IN ('created', 'missed')),
    last_change_id     TEXT    REFERENCES changes (id) ON DELETE SET NULL,
    active             INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    -- Who last saved the schedule: its changes are raised in their name.
    raised_by          TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at         TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                               CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at         TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                               CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    CHECK (NOT active OR next_run_at IS NOT NULL),
    CHECK ((next_run_at IS NULL) = (next_planned_at IS NULL)),
    FOREIGN KEY (change_template_id, department_id)
        REFERENCES change_templates (id, department_id) ON DELETE RESTRICT
) STRICT;
CREATE INDEX change_schedules_due_idx ON change_schedules (next_run_at) WHERE active;
CREATE INDEX change_schedules_template_idx ON change_schedules (change_template_id);
-- +goose StatementBegin
CREATE TRIGGER change_schedules_set_updated_at AFTER UPDATE ON change_schedules
BEGIN
    UPDATE change_schedules SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE change_schedules;
