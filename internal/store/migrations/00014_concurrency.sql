-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Optimistic concurrency and safe retries (v2 step 5; ADR 22).

-- +goose Up

-- A ticket's version goes up by one with every change to its row: its
-- ETag, so an update can say "only if nobody changed it since I looked".
-- (updated_at has millisecond precision, so it can't be the version.)
ALTER TABLE tickets ADD COLUMN version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1);

DROP TRIGGER tickets_set_updated_at;
-- +goose StatementBegin
CREATE TRIGGER tickets_set_updated_at AFTER UPDATE ON tickets
BEGIN
    UPDATE tickets SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'), version = OLD.version + 1
    WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

DROP VIEW ticket_details;
CREATE VIEW ticket_details AS
SELECT t.id, t.department_id, t.number, t.title, t.description_md,
       t.requester_id, t.assignee_id, t.status, t.impact, t.urgency,
       t.priority, t.priority_overridden, t.due_at, t.resolved_at, t.closed_at,
       t.created_at, t.updated_at,
       d.ticket_prefix,
       ru.username      AS requester_username,
       ru.display_name  AS requester_display_name,
       au.username      AS assignee_username,
       au.display_name  AS assignee_display_name,
       t.category_id,
       c.name           AS category_name,
       t.template_id, t.schedule_id, t.catch_up,
       t.version
FROM tickets t
JOIN departments d ON d.id = t.department_id
JOIN users ru ON ru.id = t.requester_id
LEFT JOIN users au ON au.id = t.assignee_id
LEFT JOIN categories c ON c.id = t.category_id;

-- Idempotency-Key: the response to a POST, kept for 24 hours so a retry
-- with the same key gets the same answer instead of doing it twice. Keys
-- belong to a user, so one user can't replay another's response.
CREATE TABLE idempotency_keys (
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key          TEXT    NOT NULL CHECK (length(key) BETWEEN 1 AND 255),
    method       TEXT    NOT NULL CHECK (method IN ('POST')),
    path         TEXT    NOT NULL CHECK (length(path) <= 2000),
    -- SHA-256 of the request body: the same key with a different request
    -- is refused, not replayed.
    request_hash BLOB    NOT NULL CHECK (length(request_hash) = 32),
    -- 0 while the first request is running.
    status       INTEGER NOT NULL DEFAULT 0 CHECK (status = 0 OR status BETWEEN 200 AND 499),
    -- false: the response can't be replayed (it held a secret, or was too
    -- big to keep); a retry is refused.
    replayable   INTEGER NOT NULL DEFAULT 1 CHECK (replayable IN (0, 1)),
    content_type TEXT    NOT NULL DEFAULT '',
    location     TEXT    NOT NULL DEFAULT '',
    body         BLOB,
    created_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                         CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (user_id, key)
) STRICT;
CREATE INDEX idempotency_keys_created_idx ON idempotency_keys (created_at);

-- +goose Down
DROP TABLE idempotency_keys;
DROP VIEW ticket_details;
CREATE VIEW ticket_details AS
SELECT t.id, t.department_id, t.number, t.title, t.description_md,
       t.requester_id, t.assignee_id, t.status, t.impact, t.urgency,
       t.priority, t.priority_overridden, t.due_at, t.resolved_at, t.closed_at,
       t.created_at, t.updated_at,
       d.ticket_prefix,
       ru.username      AS requester_username,
       ru.display_name  AS requester_display_name,
       au.username      AS assignee_username,
       au.display_name  AS assignee_display_name,
       t.category_id,
       c.name           AS category_name,
       t.template_id, t.schedule_id, t.catch_up
FROM tickets t
JOIN departments d ON d.id = t.department_id
JOIN users ru ON ru.id = t.requester_id
LEFT JOIN users au ON au.id = t.assignee_id
LEFT JOIN categories c ON c.id = t.category_id;
DROP TRIGGER tickets_set_updated_at;
-- +goose StatementBegin
CREATE TRIGGER tickets_set_updated_at AFTER UPDATE ON tickets
BEGIN
    UPDATE tickets SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
ALTER TABLE tickets DROP COLUMN version;
