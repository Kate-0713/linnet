-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Ticket templates and recurring schedules that raise tickets from them.

-- +goose Up
CREATE TABLE ticket_templates (
    id              uuid PRIMARY KEY,
    department_id   uuid        NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    name            text        NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 100),
    title           text        NOT NULL CHECK (btrim(title) <> '' AND length(title) <= 300),
    description_md  text        NOT NULL DEFAULT '' CHECK (length(description_md) <= 100000),
    -- Same encodings as tickets.
    impact          smallint    NOT NULL DEFAULT 2 CHECK (impact BETWEEN 1 AND 3),
    urgency         smallint    NOT NULL DEFAULT 2 CHECK (urgency BETWEEN 1 AND 3),
    priority        smallint    CHECK (priority BETWEEN 1 AND 5), -- NULL: from the matrix
    category_id     uuid,
    assignee_id     uuid        REFERENCES users (id) ON DELETE RESTRICT,
    requester_id    uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- Due this many hours after the ticket is raised; NULL for no due date.
    due_after_hours integer     CHECK (due_after_hours BETWEEN 1 AND 8760),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, department_id),
    CONSTRAINT ticket_templates_category_fk FOREIGN KEY (category_id, department_id)
        REFERENCES categories (id, department_id) ON DELETE RESTRICT
);
CREATE UNIQUE INDEX ticket_templates_dept_name_key ON ticket_templates (department_id, lower(name));
CREATE TRIGGER ticket_templates_set_updated_at BEFORE UPDATE ON ticket_templates FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

CREATE TABLE recurring_schedules (
    id             uuid PRIMARY KEY,
    department_id  uuid        NOT NULL,
    template_id    uuid        NOT NULL,
    -- RFC 5545 RRULE without DTSTART; starts_at and timezone anchor it.
    rrule          text        NOT NULL CHECK (rrule <> '' AND length(rrule) <= 500),
    timezone       text        NOT NULL CHECK (timezone <> ''),
    starts_at      timestamptz NOT NULL,
    next_run_at    timestamptz,
    last_run_at    timestamptz,
    last_result    text        CHECK (last_result IN ('created', 'skipped')),
    last_ticket_id uuid        REFERENCES tickets (id) ON DELETE SET NULL,
    active         boolean     NOT NULL DEFAULT true,
    skip_if_open   boolean     NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, department_id),
    -- A schedule whose rule has run out is deactivated.
    CONSTRAINT recurring_schedules_active_has_next CHECK (NOT active OR next_run_at IS NOT NULL),
    CONSTRAINT recurring_schedules_template_fk FOREIGN KEY (template_id, department_id)
        REFERENCES ticket_templates (id, department_id) ON DELETE RESTRICT
);
CREATE INDEX recurring_schedules_due_idx ON recurring_schedules (next_run_at) WHERE active;
CREATE INDEX recurring_schedules_template_idx ON recurring_schedules (template_id);
CREATE TRIGGER recurring_schedules_set_updated_at BEFORE UPDATE ON recurring_schedules FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- The spec's recurring-template link. Deleting a template or schedule
-- leaves its tickets alone and clears only the link column (PostgreSQL 15+
-- column list, so department_id is kept).
ALTER TABLE tickets ADD COLUMN template_id uuid;
ALTER TABLE tickets ADD COLUMN schedule_id uuid;
-- Raised late, standing in for one or more missed runs.
ALTER TABLE tickets ADD COLUMN catch_up boolean NOT NULL DEFAULT false;
ALTER TABLE tickets ADD CONSTRAINT tickets_template_fk FOREIGN KEY (template_id, department_id)
    REFERENCES ticket_templates (id, department_id) ON DELETE SET NULL (template_id);
ALTER TABLE tickets ADD CONSTRAINT tickets_schedule_fk FOREIGN KEY (schedule_id, department_id)
    REFERENCES recurring_schedules (id, department_id) ON DELETE SET NULL (schedule_id);
CREATE INDEX tickets_schedule_idx ON tickets (schedule_id, created_at DESC) WHERE schedule_id IS NOT NULL;
CREATE INDEX tickets_template_idx ON tickets (template_id) WHERE template_id IS NOT NULL;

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
       c.name           AS category_name,
       t.template_id, t.schedule_id, t.catch_up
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
       au.display_name  AS assignee_display_name,
       t.category_id,
       c.name           AS category_name
FROM tickets t
JOIN departments d ON d.id = t.department_id
JOIN users ru ON ru.id = t.requester_id
LEFT JOIN users au ON au.id = t.assignee_id
LEFT JOIN categories c ON c.id = t.category_id;
ALTER TABLE tickets DROP COLUMN catch_up;
ALTER TABLE tickets DROP COLUMN schedule_id;
ALTER TABLE tickets DROP COLUMN template_id;
DROP TABLE recurring_schedules;
DROP TABLE ticket_templates;
