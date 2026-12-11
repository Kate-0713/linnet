-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Business calendars (v2 step 3, ADR 16): the hours SLA clocks count.
-- Instance-wide, managed by system admins; a department picks one (none:
-- round the clock), and SLA policies may name their own.

-- +goose Up
CREATE TABLE business_calendars (
    id         TEXT NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    name       TEXT NOT NULL CHECK (trim(name) <> '' AND length(name) <= 100),
    -- IANA zone; hours are wall-clock times there.
    timezone   TEXT NOT NULL CHECK (timezone <> '' AND length(timezone) <= 64),
    -- Seven arrays (Sunday first) of [start, end] minutes from midnight,
    -- e.g. [[], [[540, 1050]], …]. Validated by internal/calendar.
    hours      TEXT NOT NULL CHECK (json_valid(hours) AND json_type(hours) = 'array' AND json_array_length(hours) = 7),
    -- Built-in holiday regions: ["england-and-wales"].
    regions    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(regions) AND json_type(regions) = 'array'),
    -- The organisation's own closures: [{"date": "2026-06-12", "name": "…"}];
    -- a date "--12-24" repeats every year.
    dates      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(dates) AND json_type(dates) = 'array'),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;
CREATE UNIQUE INDEX business_calendars_name_key ON business_calendars (lower(name));

-- +goose StatementBegin
CREATE TRIGGER business_calendars_set_updated_at AFTER UPDATE ON business_calendars
BEGIN
    UPDATE business_calendars SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- Expand only: a nullable column, NULL meaning round the clock.
ALTER TABLE departments ADD COLUMN business_calendar_id TEXT REFERENCES business_calendars (id) ON DELETE RESTRICT;
CREATE INDEX departments_calendar_idx ON departments (business_calendar_id) WHERE business_calendar_id IS NOT NULL;

-- +goose Down
DROP INDEX departments_calendar_idx;
ALTER TABLE departments DROP COLUMN business_calendar_id;
DROP TABLE business_calendars;
