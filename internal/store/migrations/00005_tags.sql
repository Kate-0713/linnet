-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Tags (v2 step 2): per-department tag sets, many-to-many with tickets.
--
-- Tags are staff-only: like internal notes, they never reach requesters.
-- The rule is enforced in the tickets package (queries and the outbox),
-- not here.

-- +goose Up
CREATE TABLE tags (
    id            TEXT PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    -- No commas or double quotes: tag:a,b and tag:"on hold" must parse.
    name          TEXT NOT NULL CHECK (trim(name) <> '' AND length(name) <= 50 AND name NOT GLOB '*[,"]*'),
    -- A palette key, themed by the UI.
    colour        TEXT NOT NULL DEFAULT 'grey'
                       CHECK (colour IN ('grey', 'red', 'orange', 'yellow', 'green', 'teal', 'blue', 'purple', 'pink')),
    -- Archived tags stay on tickets (and in SLA policies) but can't be
    -- added. There is no delete.
    archived_at   TEXT CHECK (archived_at GLOB '????-??-??T??:??:??.??????Z'),
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (id, department_id)
) STRICT;
CREATE UNIQUE INDEX tags_dept_name_key ON tags (department_id, lower(name));

CREATE TABLE ticket_tags (
    ticket_id     TEXT NOT NULL,
    department_id TEXT NOT NULL,
    tag_id        TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (ticket_id, tag_id),
    -- Both in the same department (ADR 3).
    CONSTRAINT ticket_tags_ticket_fk FOREIGN KEY (ticket_id, department_id)
        REFERENCES tickets (id, department_id) ON DELETE CASCADE,
    CONSTRAINT ticket_tags_tag_fk FOREIGN KEY (tag_id, department_id)
        REFERENCES tags (id, department_id) ON DELETE RESTRICT
) STRICT;
-- tag:<name> filters: the tickets with a tag.
CREATE INDEX ticket_tags_tag_idx ON ticket_tags (department_id, tag_id, ticket_id);

-- +goose StatementBegin
CREATE TRIGGER tags_set_updated_at AFTER UPDATE ON tags
BEGIN
    UPDATE tags SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER ticket_tags_set_updated_at AFTER UPDATE ON ticket_tags
BEGIN
    UPDATE ticket_tags SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE ticket_tags;
DROP TABLE tags;
