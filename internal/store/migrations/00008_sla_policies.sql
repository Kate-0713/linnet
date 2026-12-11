-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- SLA policies (v2 step 3, slice 2; ADR 16). Each department has an
-- ordered list; the first active policy whose conditions match a ticket
-- applies. Conditions: any of these priorities, any of these categories,
-- any of these tags (each group optional; all given groups must match).

-- +goose Up
CREATE TABLE sla_policies (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id TEXT    NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    name          TEXT    NOT NULL CHECK (trim(name) <> '' AND length(name) <= 100),
    -- Order within the department: lowest first.
    position      INTEGER NOT NULL CHECK (position >= 0),
    active        INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    -- Priority names (critical … planning); empty: any priority.
    priorities    TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(priorities) AND json_type(priorities) = 'array'),
    -- Business minutes; NULL: no target of that kind. At least one is set.
    response_mins INTEGER CHECK (response_mins BETWEEN 1 AND 525600),
    resolve_mins  INTEGER CHECK (resolve_mins BETWEEN 1 AND 525600),
    -- NULL: the department's calendar (or round the clock).
    calendar_id   TEXT    REFERENCES business_calendars (id) ON DELETE RESTRICT,
    created_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (id, department_id),
    CONSTRAINT sla_policies_has_target CHECK (response_mins IS NOT NULL OR resolve_mins IS NOT NULL)
) STRICT;
CREATE UNIQUE INDEX sla_policies_dept_name_key ON sla_policies (department_id, lower(name));
CREATE INDEX sla_policies_dept_order_idx ON sla_policies (department_id, position);

-- Condition groups, with foreign keys so a condition can only name the
-- department's own categories and tags (ADR 3).
CREATE TABLE sla_policy_categories (
    policy_id     TEXT NOT NULL,
    department_id TEXT NOT NULL,
    category_id   TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (policy_id, category_id),
    CONSTRAINT sla_policy_categories_policy_fk FOREIGN KEY (policy_id, department_id)
        REFERENCES sla_policies (id, department_id) ON DELETE CASCADE,
    CONSTRAINT sla_policy_categories_category_fk FOREIGN KEY (category_id, department_id)
        REFERENCES categories (id, department_id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE sla_policy_tags (
    policy_id     TEXT NOT NULL,
    department_id TEXT NOT NULL,
    tag_id        TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (policy_id, tag_id),
    CONSTRAINT sla_policy_tags_policy_fk FOREIGN KEY (policy_id, department_id)
        REFERENCES sla_policies (id, department_id) ON DELETE CASCADE,
    CONSTRAINT sla_policy_tags_tag_fk FOREIGN KEY (tag_id, department_id)
        REFERENCES tags (id, department_id) ON DELETE RESTRICT
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER sla_policies_set_updated_at AFTER UPDATE ON sla_policies
BEGIN
    UPDATE sla_policies SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER sla_policy_categories_set_updated_at AFTER UPDATE ON sla_policy_categories
BEGIN
    UPDATE sla_policy_categories SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER sla_policy_tags_set_updated_at AFTER UPDATE ON sla_policy_tags
BEGIN
    UPDATE sla_policy_tags SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- The policy that applies to a ticket. Expand only: a nullable column.
-- ALTER TABLE can't add a composite foreign key, so a trigger keeps the
-- policy in the ticket's department; deleting a policy clears the link.
ALTER TABLE tickets ADD COLUMN sla_policy_id TEXT REFERENCES sla_policies (id) ON DELETE SET NULL;
CREATE INDEX tickets_sla_policy_idx ON tickets (sla_policy_id) WHERE sla_policy_id IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER tickets_sla_policy_same_department_insert BEFORE INSERT ON tickets
WHEN NEW.sla_policy_id IS NOT NULL
 AND NEW.department_id IS NOT (SELECT department_id FROM sla_policies WHERE id = NEW.sla_policy_id)
BEGIN
    SELECT RAISE(ABORT, 'FOREIGN KEY constraint failed: SLA policy from another department');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER tickets_sla_policy_same_department_update BEFORE UPDATE OF sla_policy_id, department_id ON tickets
WHEN NEW.sla_policy_id IS NOT NULL
 AND NEW.department_id IS NOT (SELECT department_id FROM sla_policies WHERE id = NEW.sla_policy_id)
BEGIN
    SELECT RAISE(ABORT, 'FOREIGN KEY constraint failed: SLA policy from another department');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER tickets_sla_policy_same_department_update;
DROP TRIGGER tickets_sla_policy_same_department_insert;
DROP INDEX tickets_sla_policy_idx;
ALTER TABLE tickets DROP COLUMN sla_policy_id;
DROP TABLE sla_policy_tags;
DROP TABLE sla_policy_categories;
DROP TABLE sla_policies;
