-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Full-text search (ADR 9, amended by ADR 14).
--
-- External-content FTS5 tables index ticket titles and descriptions and
-- message bodies without storing a second copy of the text. Triggers keep
-- them in step, as the generated tsvector columns did on Postgres.
--
-- The index is keyed by rowid. VACUUM may renumber rowids in tables
-- without an INTEGER PRIMARY KEY, which would leave the index pointing at
-- the wrong rows; Linnet never runs VACUUM on its live database, and
-- store.Open checks each index at start-up and rebuilds one that is out of
-- step (after a restore from a VACUUM INTO backup, say).
--
-- porter unicode61 remove_diacritics 2: English stemming, with case and
-- accents folded beyond ASCII.

-- +goose Up
CREATE VIRTUAL TABLE tickets_fts USING fts5(
    title, description_md,
    content = 'tickets', content_rowid = 'rowid',
    tokenize = 'porter unicode61 remove_diacritics 2'
);
-- Messages are searched one by one with their own visibility, so text that
-- only appears in an internal note never matches for a requester.
CREATE VIRTUAL TABLE messages_fts USING fts5(
    body_md,
    content = 'messages', content_rowid = 'rowid',
    tokenize = 'porter unicode61 remove_diacritics 2'
);

-- +goose StatementBegin
CREATE TRIGGER tickets_fts_insert AFTER INSERT ON tickets
BEGIN
    INSERT INTO tickets_fts (rowid, title, description_md) VALUES (NEW.rowid, NEW.title, NEW.description_md);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER tickets_fts_delete AFTER DELETE ON tickets
BEGIN
    INSERT INTO tickets_fts (tickets_fts, rowid, title, description_md) VALUES ('delete', OLD.rowid, OLD.title, OLD.description_md);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER tickets_fts_update AFTER UPDATE OF title, description_md ON tickets
BEGIN
    INSERT INTO tickets_fts (tickets_fts, rowid, title, description_md) VALUES ('delete', OLD.rowid, OLD.title, OLD.description_md);
    INSERT INTO tickets_fts (rowid, title, description_md) VALUES (NEW.rowid, NEW.title, NEW.description_md);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages
BEGIN
    INSERT INTO messages_fts (rowid, body_md) VALUES (NEW.rowid, NEW.body_md);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages
BEGIN
    INSERT INTO messages_fts (messages_fts, rowid, body_md) VALUES ('delete', OLD.rowid, OLD.body_md);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER messages_fts_update AFTER UPDATE OF body_md ON messages
BEGIN
    INSERT INTO messages_fts (messages_fts, rowid, body_md) VALUES ('delete', OLD.rowid, OLD.body_md);
    INSERT INTO messages_fts (rowid, body_md) VALUES (NEW.rowid, NEW.body_md);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER messages_fts_update;
DROP TRIGGER messages_fts_delete;
DROP TRIGGER messages_fts_insert;
DROP TRIGGER tickets_fts_update;
DROP TRIGGER tickets_fts_delete;
DROP TRIGGER tickets_fts_insert;
DROP TABLE messages_fts;
DROP TABLE tickets_fts;
