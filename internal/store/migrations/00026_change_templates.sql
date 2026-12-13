-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Standard change templates (v3 step 6; ADR 39). A template is approved
-- once, like a change, and every change raised from it is pre-approved.

-- +goose Up

CREATE TABLE change_templates (
    id                TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id     TEXT    NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    name              TEXT    NOT NULL CHECK (trim(name) <> '' AND length(name) <= 100),
    -- What changes raised from it are called.
    title             TEXT    NOT NULL CHECK (trim(title) <> '' AND length(title) <= 300),
    risk              TEXT    NOT NULL CHECK (risk IN ('low', 'medium', 'high')),
    implementation_md TEXT    NOT NULL DEFAULT '' CHECK (length(implementation_md) <= 100000),
    rollback_md       TEXT    NOT NULL DEFAULT '' CHECK (length(rollback_md) <= 100000),
    -- How long the work is planned to take.
    duration_minutes  INTEGER NOT NULL CHECK (duration_minutes BETWEEN 1 AND 43200),
    status            TEXT    NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'awaiting_approval', 'approved')),
    created_by        TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- Who asked for this version's approval: they can't give it.
    submitted_by      TEXT    REFERENCES users (id) ON DELETE RESTRICT,
    version           INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    plan_version      INTEGER NOT NULL DEFAULT 1 CHECK (plan_version >= 1),
    created_at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                      CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                      CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (id, department_id),
    CHECK (status = 'draft' OR submitted_by IS NOT NULL)
) STRICT;
CREATE UNIQUE INDEX change_templates_dept_name_key ON change_templates (department_id, lower(name));
-- +goose StatementBegin
CREATE TRIGGER change_templates_set_updated_at AFTER UPDATE ON change_templates
BEGIN
    UPDATE change_templates SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'), version = OLD.version + 1
    WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

CREATE TABLE change_template_approvals (
    template_id   TEXT    NOT NULL,
    department_id TEXT    NOT NULL,
    approver_id   TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    decision      TEXT    CHECK (decision IN ('approved', 'rejected')),
    comment       TEXT    NOT NULL DEFAULT '' CHECK (length(comment) <= 2000),
    plan_version  INTEGER CHECK (plan_version >= 1),
    decided_at    TEXT CHECK (decided_at GLOB '????-??-??T??:??:??.??????Z'),
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                  CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                  CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (template_id, approver_id),
    CHECK ((decision IS NULL) = (decided_at IS NULL)),
    CHECK ((decision IS NULL) = (plan_version IS NULL)),
    FOREIGN KEY (template_id, department_id) REFERENCES change_templates (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX change_template_approvals_approver_idx ON change_template_approvals (department_id, approver_id);
-- +goose StatementBegin
CREATE TRIGGER change_template_approvals_set_updated_at AFTER UPDATE ON change_template_approvals
BEGIN
    UPDATE change_template_approvals SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- A template's trail. Rows never change; deleting the template removes
-- them, and the audit log keeps who decided what.
CREATE TABLE change_template_events (
    id            TEXT NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    template_id   TEXT NOT NULL,
    department_id TEXT NOT NULL,
    actor_id      TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    type          TEXT NOT NULL CHECK (type <> '' AND type NOT GLOB '*[^a-z_]*'),
    before        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(before) AND json_type(before) = 'object'),
    after         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(after) AND json_type(after) = 'object'),
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                  CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    FOREIGN KEY (template_id, department_id) REFERENCES change_templates (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX change_template_events_template_idx ON change_template_events (template_id, id);
-- +goose StatementBegin
CREATE TRIGGER change_template_events_no_update BEFORE UPDATE ON change_template_events
BEGIN
    SELECT RAISE(ABORT, 'change_template_events is append-only');
END;
-- +goose StatementEnd

-- The template a standard change came from. Triggers stand in for a
-- composite foreign key, which SQLite can't add to an existing table.
ALTER TABLE changes ADD COLUMN template_id TEXT CHECK (length(template_id) = 36);
CREATE INDEX changes_template_idx ON changes (template_id) WHERE template_id IS NOT NULL;
-- +goose StatementBegin
CREATE TRIGGER changes_template_department BEFORE INSERT ON changes
WHEN NEW.template_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM change_templates WHERE id = NEW.template_id AND department_id = NEW.department_id)
BEGIN
    SELECT RAISE(ABORT, 'changes.template_id: no such template in this department');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER change_templates_clear_change_links BEFORE DELETE ON change_templates
BEGIN
    UPDATE changes SET template_id = NULL WHERE template_id = OLD.id AND department_id = OLD.department_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER change_templates_clear_change_links;
DROP TRIGGER changes_template_department;
DROP INDEX changes_template_idx;
ALTER TABLE changes DROP COLUMN template_id;
DROP TABLE change_template_events;
DROP TABLE change_template_approvals;
DROP TABLE change_templates;
