-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- SLA timers (v2 step 3, slice 3; ADR 16): one response and one resolution
-- clock per ticket, counting business time from when it was raised.
--
-- A timer is running (resumed_at set: counting since then), paused
-- (neither set: a waiting status) or stopped (stopped_at set: met,
-- resolved or closed). elapsed_ms is the business time counted before
-- resumed_at, or in total once paused or stopped. due_at and warn_at are
-- when a running timer reaches 100% and 80% of its target; the minute job
-- looks only at those.

-- +goose Up
CREATE TABLE sla_timers (
    ticket_id     TEXT    NOT NULL,
    department_id TEXT    NOT NULL,
    kind          TEXT    NOT NULL CHECK (kind IN ('response', 'resolution')),
    -- Business minutes, from the ticket's SLA policy; NULL: no target.
    target_mins   INTEGER CHECK (target_mins BETWEEN 1 AND 525600),
    elapsed_ms    INTEGER NOT NULL DEFAULT 0 CHECK (elapsed_ms >= 0),
    resumed_at    TEXT    CHECK (resumed_at GLOB '????-??-??T??:??:??.??????Z'),
    stopped_at    TEXT    CHECK (stopped_at GLOB '????-??-??T??:??:??.??????Z'),
    due_at        TEXT    CHECK (due_at GLOB '????-??-??T??:??:??.??????Z'),
    warn_at       TEXT    CHECK (warn_at GLOB '????-??-??T??:??:??.??????Z'),
    warned_at     TEXT    CHECK (warned_at GLOB '????-??-??T??:??:??.??????Z'),
    breached_at   TEXT    CHECK (breached_at GLOB '????-??-??T??:??:??.??????Z'),
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (ticket_id, kind),
    CONSTRAINT sla_timers_ticket_fk FOREIGN KEY (ticket_id, department_id)
        REFERENCES tickets (id, department_id) ON DELETE CASCADE,
    CONSTRAINT sla_timers_one_state CHECK (resumed_at IS NULL OR stopped_at IS NULL),
    -- Deadlines exist only for running timers with a target.
    CONSTRAINT sla_timers_deadlines CHECK (
        (due_at IS NULL AND warn_at IS NULL) OR (resumed_at IS NOT NULL AND target_mins IS NOT NULL))
) STRICT;
-- The minute job: running timers whose warning or breach is due.
CREATE INDEX sla_timers_due_idx ON sla_timers (due_at) WHERE due_at IS NOT NULL AND breached_at IS NULL;
CREATE INDEX sla_timers_warn_idx ON sla_timers (warn_at) WHERE warn_at IS NOT NULL AND warned_at IS NULL;
CREATE INDEX sla_timers_running_idx ON sla_timers (department_id) WHERE resumed_at IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER sla_timers_set_updated_at AFTER UPDATE ON sla_timers
BEGIN
    UPDATE sla_timers SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE sla_timers;
