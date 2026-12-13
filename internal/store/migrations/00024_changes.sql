-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Change requests (v3 step 4; ADR 37).

-- +goose Up

CREATE TABLE change_counters (
    department_id TEXT    NOT NULL PRIMARY KEY REFERENCES departments (id) ON DELETE CASCADE,
    last_number   INTEGER NOT NULL CHECK (last_number >= 0),
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;
-- +goose StatementBegin
CREATE TRIGGER change_counters_set_updated_at AFTER UPDATE ON change_counters
BEGIN
    UPDATE change_counters SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

CREATE TABLE changes (
    id                TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id     TEXT    NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    number            INTEGER NOT NULL CHECK (number > 0),
    title             TEXT    NOT NULL CHECK (trim(title) <> '' AND length(title) <= 300),
    type              TEXT    NOT NULL CHECK (type IN ('standard', 'normal', 'emergency')),
    risk              TEXT    NOT NULL CHECK (risk IN ('low', 'medium', 'high')),
    status            TEXT    NOT NULL DEFAULT 'draft' CHECK (status IN (
                          'draft', 'awaiting_approval', 'scheduled', 'in_progress',
                          'completed', 'failed', 'rolled_back', 'reviewed')),
    implementation_md TEXT    NOT NULL DEFAULT '' CHECK (length(implementation_md) <= 100000),
    rollback_md       TEXT    NOT NULL DEFAULT '' CHECK (length(rollback_md) <= 100000),
    planned_start_at TEXT CHECK (planned_start_at GLOB '????-??-??T??:??:??.??????Z'),
    planned_end_at  TEXT CHECK (planned_end_at GLOB '????-??-??T??:??:??.??????Z'),
    raised_by         TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    started_by        TEXT    REFERENCES users (id) ON DELETE RESTRICT,
    started_at      TEXT CHECK (started_at GLOB '????-??-??T??:??:??.??????Z'),
    finished_at     TEXT CHECK (finished_at GLOB '????-??-??T??:??:??.??????Z'),
    reviewed_at     TEXT CHECK (reviewed_at GLOB '????-??-??T??:??:??.??????Z'),
    -- Goes up with every change to the row: the ETag.
    version           INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    -- Goes up when what an approver would be approving changes.
    plan_version      INTEGER NOT NULL DEFAULT 1 CHECK (plan_version >= 1),
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (department_id, number),
    UNIQUE (id, department_id),
    CHECK ((planned_start_at IS NULL) = (planned_end_at IS NULL)),
    CHECK (planned_end_at > planned_start_at),
    CHECK ((started_by IS NULL) = (started_at IS NULL))
) STRICT;
CREATE INDEX changes_status_idx ON changes (department_id, status);
-- +goose StatementBegin
CREATE TRIGGER changes_set_updated_at AFTER UPDATE ON changes
BEGIN
    UPDATE changes SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'), version = OLD.version + 1
    WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- The audit trail of a change. Rows never change.
CREATE TABLE change_events (
    id            TEXT NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    change_id     TEXT NOT NULL,
    department_id TEXT NOT NULL,
    actor_id      TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    type          TEXT NOT NULL CHECK (type <> '' AND type NOT GLOB '*[^a-z_]*'),
    before        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(before) AND json_type(before) = 'object'),
    after         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(after) AND json_type(after) = 'object'),
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    FOREIGN KEY (change_id, department_id) REFERENCES changes (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX change_events_change_idx ON change_events (change_id, id);
-- +goose StatementBegin
CREATE TRIGGER change_events_no_update BEFORE UPDATE ON change_events
BEGIN
    SELECT RAISE(ABORT, 'change_events is append-only');
END;
-- +goose StatementEnd

CREATE TABLE change_ticket_links (
    change_id     TEXT NOT NULL,
    ticket_id     TEXT NOT NULL,
    department_id TEXT NOT NULL,
    created_by    TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                    CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (change_id, ticket_id),
    FOREIGN KEY (change_id, department_id) REFERENCES changes (id, department_id) ON DELETE CASCADE,
    FOREIGN KEY (ticket_id, department_id) REFERENCES tickets (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX change_ticket_links_ticket_idx ON change_ticket_links (ticket_id);

-- Attachments may also belong to a change. As in migration 22 the table is
-- rebuilt; existing columns keep their meaning, so this is an expand step.
-- Dropping attachments deletes its rows first, which would cascade into
-- kb_revision_files, so those are set aside and put back.
CREATE TABLE kb_revision_files_keep AS SELECT * FROM kb_revision_files;
CREATE TABLE attachments_new (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT    NOT NULL,
    ticket_id     TEXT,
    message_id    TEXT,
    kb_article_id TEXT,
    change_id     TEXT,
    uploader_id   TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- Cleaned original name, for display and Content-Disposition only.
    filename      TEXT    NOT NULL CHECK (length(filename) BETWEEN 1 AND 255),
    -- Canonical type for the extension (not what the client claimed).
    content_type  TEXT    NOT NULL CHECK (content_type <> ''),
    size_bytes    INTEGER NOT NULL CHECK (size_bytes >= 0),
    sha256        BLOB    NOT NULL CHECK (length(sha256) = 32),
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    -- Exactly one owner.
    CHECK ((ticket_id IS NULL) = (message_id IS NULL)),
    CHECK ((ticket_id IS NOT NULL) + (kb_article_id IS NOT NULL) + (change_id IS NOT NULL) = 1),
    UNIQUE (id, kb_article_id, department_id),
    CONSTRAINT attachments_message_fk FOREIGN KEY (message_id, ticket_id, department_id)
        REFERENCES messages (id, ticket_id, department_id) ON DELETE CASCADE,
    CONSTRAINT attachments_article_fk FOREIGN KEY (kb_article_id, department_id)
        REFERENCES kb_articles (id, department_id) ON DELETE CASCADE,
    CONSTRAINT attachments_change_fk FOREIGN KEY (change_id, department_id)
        REFERENCES changes (id, department_id) ON DELETE CASCADE
) STRICT;
INSERT INTO attachments_new (id, department_id, ticket_id, message_id, kb_article_id, uploader_id, filename,
       content_type, size_bytes, sha256, created_at, updated_at)
SELECT id, department_id, ticket_id, message_id, kb_article_id, uploader_id, filename,
       content_type, size_bytes, sha256, created_at, updated_at
FROM attachments;
DROP TABLE attachments;
ALTER TABLE attachments_new RENAME TO attachments;
CREATE INDEX attachments_message_idx ON attachments (message_id);
CREATE INDEX attachments_ticket_idx ON attachments (ticket_id);
CREATE INDEX attachments_article_idx ON attachments (kb_article_id) WHERE kb_article_id IS NOT NULL;
CREATE INDEX attachments_change_idx ON attachments (change_id) WHERE change_id IS NOT NULL;
-- +goose StatementBegin
CREATE TRIGGER attachments_set_updated_at AFTER UPDATE ON attachments
BEGIN
    UPDATE attachments SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
INSERT INTO kb_revision_files SELECT * FROM kb_revision_files_keep;
DROP TABLE kb_revision_files_keep;

-- +goose Down
DELETE FROM attachments WHERE change_id IS NOT NULL;
-- Dropping attachments deletes its rows first, which would cascade into
-- kb_revision_files, so those are set aside and put back.
CREATE TABLE kb_revision_files_keep AS SELECT * FROM kb_revision_files;
CREATE TABLE attachments_new (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT    NOT NULL,
    ticket_id     TEXT,
    message_id    TEXT,
    kb_article_id TEXT,
    uploader_id   TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- Cleaned original name, for display and Content-Disposition only.
    filename      TEXT    NOT NULL CHECK (length(filename) BETWEEN 1 AND 255),
    -- Canonical type for the extension (not what the client claimed).
    content_type  TEXT    NOT NULL CHECK (content_type <> ''),
    size_bytes    INTEGER NOT NULL CHECK (size_bytes >= 0),
    sha256        BLOB    NOT NULL CHECK (length(sha256) = 32),
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    -- Exactly one owner.
    CHECK ((ticket_id IS NULL) = (message_id IS NULL)),
    CHECK ((ticket_id IS NULL) <> (kb_article_id IS NULL)),
    UNIQUE (id, kb_article_id, department_id),
    CONSTRAINT attachments_message_fk FOREIGN KEY (message_id, ticket_id, department_id)
        REFERENCES messages (id, ticket_id, department_id) ON DELETE CASCADE,
    CONSTRAINT attachments_article_fk FOREIGN KEY (kb_article_id, department_id)
        REFERENCES kb_articles (id, department_id) ON DELETE CASCADE
) STRICT;
INSERT INTO attachments_new (id, department_id, ticket_id, message_id, kb_article_id, uploader_id, filename,
       content_type, size_bytes, sha256, created_at, updated_at)
SELECT id, department_id, ticket_id, message_id, kb_article_id, uploader_id, filename,
       content_type, size_bytes, sha256, created_at, updated_at
FROM attachments;
DROP TABLE attachments;
ALTER TABLE attachments_new RENAME TO attachments;
CREATE INDEX attachments_message_idx ON attachments (message_id);
CREATE INDEX attachments_ticket_idx ON attachments (ticket_id);
CREATE INDEX attachments_article_idx ON attachments (kb_article_id) WHERE kb_article_id IS NOT NULL;
-- +goose StatementBegin
CREATE TRIGGER attachments_set_updated_at AFTER UPDATE ON attachments
BEGIN
    UPDATE attachments SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
INSERT INTO kb_revision_files SELECT * FROM kb_revision_files_keep;
DROP TABLE kb_revision_files_keep;
DROP TABLE change_ticket_links;
DROP TABLE change_events;
DROP TABLE changes;
DROP TABLE change_counters;
