-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Search at scale (ADR 9, amended by ADR 14).

-- +goose Up

-- Ticket list order within a department: the default (newest, oldest),
-- recently updated, and priority. Without these every page sorted all of
-- the department's tickets.
CREATE INDEX tickets_dept_id_idx ON tickets (department_id, id);
CREATE INDEX tickets_dept_updated_idx ON tickets (department_id, updated_at, id);
CREATE INDEX tickets_dept_priority_idx ON tickets (department_id, priority, id);

-- Trigrams of ticket titles, to narrow typo-tolerant title matching to
-- titles that share a trigram with the search word before
-- word_similarity() scores them. External content, kept in step by
-- triggers and checked at start-up like the other search indexes.
CREATE VIRTUAL TABLE tickets_title_trgm USING fts5(
    title,
    content = 'tickets', content_rowid = 'rowid',
    tokenize = 'trigram remove_diacritics 1'
);
INSERT INTO tickets_title_trgm (tickets_title_trgm) VALUES ('rebuild');

-- +goose StatementBegin
CREATE TRIGGER tickets_title_trgm_insert AFTER INSERT ON tickets
BEGIN
    INSERT INTO tickets_title_trgm (rowid, title) VALUES (NEW.rowid, NEW.title);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER tickets_title_trgm_delete AFTER DELETE ON tickets
BEGIN
    INSERT INTO tickets_title_trgm (tickets_title_trgm, rowid, title) VALUES ('delete', OLD.rowid, OLD.title);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER tickets_title_trgm_update AFTER UPDATE OF title ON tickets
BEGIN
    INSERT INTO tickets_title_trgm (tickets_title_trgm, rowid, title) VALUES ('delete', OLD.rowid, OLD.title);
    INSERT INTO tickets_title_trgm (rowid, title) VALUES (NEW.rowid, NEW.title);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER tickets_title_trgm_update;
DROP TRIGGER tickets_title_trgm_delete;
DROP TRIGGER tickets_title_trgm_insert;
DROP TABLE tickets_title_trgm;
DROP INDEX tickets_dept_priority_idx;
DROP INDEX tickets_dept_updated_idx;
DROP INDEX tickets_dept_id_idx;
