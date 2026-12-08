-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Per-department ticket categories and settings.

-- +goose Up

-- Spec: resolved tickets close after N days, default 7, per department.
ALTER TABLE departments ADD COLUMN auto_close_days integer NOT NULL DEFAULT 7
    CHECK (auto_close_days BETWEEN 1 AND 365);

-- Categories are archived rather than deleted, so tickets keep theirs.
CREATE TABLE categories (
    id            uuid PRIMARY KEY,
    department_id uuid        NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    name          text        NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 100),
    archived_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, department_id)
);
CREATE UNIQUE INDEX categories_dept_name_key ON categories (department_id, lower(name));
CREATE TRIGGER categories_set_updated_at BEFORE UPDATE ON categories FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- The composite key means a ticket can only use its own department's
-- categories (MATCH SIMPLE: a NULL category skips the check).
ALTER TABLE tickets ADD COLUMN category_id uuid;
ALTER TABLE tickets ADD CONSTRAINT tickets_category_fk
    FOREIGN KEY (category_id, department_id) REFERENCES categories (id, department_id) ON DELETE RESTRICT;
CREATE INDEX tickets_dept_category_idx ON tickets (department_id, category_id);

-- Extend the read model. Columns are only appended, so binaries built
-- against the old view (sqlc lists columns explicitly) keep working.
CREATE OR REPLACE VIEW ticket_details AS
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
       c.name           AS category_name
FROM tickets t
JOIN departments d ON d.id = t.department_id
JOIN users ru ON ru.id = t.requester_id
LEFT JOIN users au ON au.id = t.assignee_id
LEFT JOIN categories c ON c.id = t.category_id;

-- +goose Down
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
       au.display_name  AS assignee_display_name
FROM tickets t
JOIN departments d ON d.id = t.department_id
JOIN users ru ON ru.id = t.requester_id
LEFT JOIN users au ON au.id = t.assignee_id;
ALTER TABLE tickets DROP COLUMN category_id;
DROP TABLE categories;
ALTER TABLE departments DROP COLUMN auto_close_days;
