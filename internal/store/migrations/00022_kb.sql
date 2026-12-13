-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Knowledge base articles and revisions (v3 step 2; ADR 33).

-- +goose Up

-- What readers may see of an article: nothing until a revision is
-- published, and nothing while it's archived. visibility 'internal' needs
-- kb.read_internal; 'requesters' is every member of the department.
CREATE TABLE kb_articles (
    id                  TEXT NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id       TEXT NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    -- Set from the title at first publish and then kept, so a link never
    -- shows what a draft was once called.
    slug                TEXT CHECK (length(slug) BETWEEN 1 AND 100),
    visibility          TEXT NOT NULL DEFAULT 'internal' CHECK (visibility IN ('internal', 'requesters')),
    category_id         TEXT,
    current_revision_id TEXT,
    published_at        TEXT CHECK (published_at GLOB '????-??-??T??:??:??.??????Z'),
    published_by        TEXT REFERENCES users (id) ON DELETE RESTRICT,
    archived_at         TEXT CHECK (archived_at GLOB '????-??-??T??:??:??.??????Z'),
    external_source     TEXT CHECK (length(external_source) BETWEEN 1 AND 50),
    external_id         TEXT CHECK (length(external_id) BETWEEN 1 AND 200),
    created_by          TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                             CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                             CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (department_id, slug),
    UNIQUE (id, department_id),
    CHECK ((external_id IS NULL) = (external_source IS NULL)),
    CHECK ((current_revision_id IS NULL) = (published_at IS NULL)),
    CONSTRAINT kb_articles_category_fk FOREIGN KEY (category_id, department_id)
        REFERENCES categories (id, department_id) ON DELETE RESTRICT,
    -- The published revision is one of this article's own.
    CONSTRAINT kb_articles_current_fk FOREIGN KEY (current_revision_id, id, department_id)
        REFERENCES kb_revisions (id, article_id, department_id)
) STRICT;
CREATE UNIQUE INDEX kb_articles_external_ref_key ON kb_articles (department_id, external_source, external_id)
    WHERE external_id IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER kb_articles_set_updated_at AFTER UPDATE ON kb_articles
BEGIN
    UPDATE kb_articles SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- Every save is a new revision; none is ever changed.
CREATE TABLE kb_revisions (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT    NOT NULL,
    article_id    TEXT    NOT NULL,
    number        INTEGER NOT NULL CHECK (number > 0),
    title         TEXT    NOT NULL CHECK (trim(title) <> '' AND length(title) <= 300),
    body_md       TEXT    NOT NULL CHECK (length(body_md) <= 100000),
    author_id     TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (article_id, number),
    UNIQUE (id, article_id, department_id),
    FOREIGN KEY (article_id, department_id) REFERENCES kb_articles (id, department_id) ON DELETE CASCADE
) STRICT;
-- +goose StatementBegin
CREATE TRIGGER kb_revisions_no_update BEFORE UPDATE ON kb_revisions
BEGIN
    SELECT RAISE(ABORT, 'kb_revisions is immutable');
END;
-- +goose StatementEnd

-- Attachments now belong to a ticket message or to an article. SQLite
-- can't drop NOT NULL in place, so the table is rebuilt. Existing columns
-- keep their meaning, so this is still an expand step.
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
INSERT INTO attachments_new (id, department_id, ticket_id, message_id, uploader_id, filename,
                             content_type, size_bytes, sha256, created_at, updated_at)
SELECT id, department_id, ticket_id, message_id, uploader_id, filename,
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

-- The files a revision uses. Readers can open a file only if the
-- published revision lists it, so one added to a draft stays private. The
-- keys make another article's file impossible to list.
CREATE TABLE kb_revision_files (
    revision_id   TEXT NOT NULL,
    attachment_id TEXT NOT NULL,
    article_id    TEXT NOT NULL,
    department_id TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (revision_id, attachment_id),
    FOREIGN KEY (revision_id, article_id, department_id)
        REFERENCES kb_revisions (id, article_id, department_id) ON DELETE CASCADE,
    FOREIGN KEY (attachment_id, article_id, department_id)
        REFERENCES attachments (id, kb_article_id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX kb_revision_files_attachment_idx ON kb_revision_files (attachment_id);

-- Search (ADR 9). Revisions never change, so inserts and deletes are all
-- the index has to follow. Queries join to the revision the caller may see.
CREATE VIRTUAL TABLE kb_revisions_fts USING fts5(
    title, body_md,
    content = 'kb_revisions', content_rowid = 'rowid',
    tokenize = 'porter unicode61 remove_diacritics 2'
);
-- +goose StatementBegin
CREATE TRIGGER kb_revisions_fts_insert AFTER INSERT ON kb_revisions
BEGIN
    INSERT INTO kb_revisions_fts (rowid, title, body_md) VALUES (NEW.rowid, NEW.title, NEW.body_md);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER kb_revisions_fts_delete AFTER DELETE ON kb_revisions
BEGIN
    INSERT INTO kb_revisions_fts (kb_revisions_fts, rowid, title, body_md) VALUES ('delete', OLD.rowid, OLD.title, OLD.body_md);
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE kb_revision_files;
DELETE FROM attachments WHERE kb_article_id IS NOT NULL;
CREATE TABLE attachments_old (
    id            TEXT    PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT    NOT NULL,
    ticket_id     TEXT    NOT NULL,
    message_id    TEXT    NOT NULL,
    uploader_id   TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    filename      TEXT    NOT NULL CHECK (length(filename) BETWEEN 1 AND 255),
    content_type  TEXT    NOT NULL CHECK (content_type <> ''),
    size_bytes    INTEGER NOT NULL CHECK (size_bytes >= 0),
    sha256        BLOB    NOT NULL CHECK (length(sha256) = 32),
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    CONSTRAINT attachments_message_fk FOREIGN KEY (message_id, ticket_id, department_id)
        REFERENCES messages (id, ticket_id, department_id) ON DELETE CASCADE
) STRICT;
INSERT INTO attachments_old SELECT id, department_id, ticket_id, message_id, uploader_id, filename,
    content_type, size_bytes, sha256, created_at, updated_at FROM attachments;
DROP TABLE attachments;
ALTER TABLE attachments_old RENAME TO attachments;
CREATE INDEX attachments_message_idx ON attachments (message_id);
CREATE INDEX attachments_ticket_idx ON attachments (ticket_id);
-- +goose StatementBegin
CREATE TRIGGER attachments_set_updated_at AFTER UPDATE ON attachments
BEGIN
    UPDATE attachments SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
UPDATE kb_articles SET current_revision_id = NULL, published_at = NULL;
DELETE FROM kb_articles;
DROP TRIGGER kb_revisions_fts_insert;
DROP TRIGGER kb_revisions_fts_delete;
DROP TABLE kb_revisions_fts;
DROP TABLE kb_articles;
DROP TABLE kb_revisions;
