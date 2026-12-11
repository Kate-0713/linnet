-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Default tags on ticket templates: recurring tickets start with them.
-- Staff-only, like the tags themselves.

-- +goose Up
CREATE TABLE ticket_template_tags (
    template_id   TEXT NOT NULL,
    department_id TEXT NOT NULL,
    tag_id        TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (template_id, tag_id),
    CONSTRAINT ticket_template_tags_template_fk FOREIGN KEY (template_id, department_id)
        REFERENCES ticket_templates (id, department_id) ON DELETE CASCADE,
    CONSTRAINT ticket_template_tags_tag_fk FOREIGN KEY (tag_id, department_id)
        REFERENCES tags (id, department_id) ON DELETE RESTRICT
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER ticket_template_tags_set_updated_at AFTER UPDATE ON ticket_template_tags
BEGIN
    UPDATE ticket_template_tags SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE ticket_template_tags;
