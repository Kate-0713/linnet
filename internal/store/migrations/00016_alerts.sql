-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Inbound alert webhooks (v2 step 7; ADR 26): monitoring tools open and
-- update tickets, one ticket per alert key.

-- +goose Up
CREATE TABLE alert_sources (
    id               TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id    TEXT    NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    name             TEXT    NOT NULL CHECK (trim(name) <> '' AND length(name) <= 100),
    -- How to read the payload.
    format           TEXT    NOT NULL CHECK (format IN ('generic', 'grafana', 'uptime_kuma', 'beszel')),
    -- SHA-256 of the token in the source's URL; the token is shown once.
    token_hash       BLOB    NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    -- Tickets are raised with this account as the requester.
    requester_id     TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- 1 high, 2 medium, 3 low (as tickets).
    impact           INTEGER NOT NULL DEFAULT 2 CHECK (impact BETWEEN 1 AND 3),
    urgency          INTEGER NOT NULL DEFAULT 2 CHECK (urgency BETWEEN 1 AND 3),
    active           INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    last_received_at TEXT    CHECK (last_received_at GLOB '????-??-??T??:??:??.??????Z'),
    last_error       TEXT    NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
    created_at       TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                             CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at       TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                             CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (id, department_id)
) STRICT;
CREATE UNIQUE INDEX alert_sources_dept_name_key ON alert_sources (department_id, lower(name));

-- +goose StatementBegin
CREATE TRIGGER alert_sources_set_updated_at AFTER UPDATE OF name, format, token_hash, requester_id, impact, urgency, active ON alert_sources
BEGIN
    UPDATE alert_sources SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- One row per alert a source has sent: its current ticket and state.
CREATE TABLE alerts (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    source_id     TEXT    NOT NULL,
    department_id TEXT    NOT NULL,
    alert_key     TEXT    NOT NULL CHECK (length(alert_key) BETWEEN 1 AND 200),
    -- The ticket the alert updates while it isn't closed.
    ticket_id     TEXT    NOT NULL,
    state         TEXT    NOT NULL CHECK (state IN ('firing', 'resolved')),
    -- Notifications received for the current ticket (repeats included).
    count         INTEGER NOT NULL DEFAULT 1 CHECK (count > 0),
    opened_at     TEXT    NOT NULL CHECK (opened_at GLOB '????-??-??T??:??:??.??????Z'),
    last_seen_at  TEXT    NOT NULL CHECK (last_seen_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (source_id, alert_key),
    CONSTRAINT alerts_source_fk FOREIGN KEY (source_id, department_id)
        REFERENCES alert_sources (id, department_id) ON DELETE CASCADE,
    CONSTRAINT alerts_ticket_fk FOREIGN KEY (ticket_id, department_id)
        REFERENCES tickets (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX alerts_source_seen_idx ON alerts (source_id, last_seen_at);
CREATE INDEX alerts_source_opened_idx ON alerts (source_id, opened_at);
CREATE INDEX alerts_ticket_idx ON alerts (ticket_id);

-- +goose Down
DROP TABLE alerts;
DROP TABLE alert_sources;
