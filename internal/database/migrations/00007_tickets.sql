-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Tickets, their messages (public replies and internal notes) and the
-- append-only event trail.
--
-- Every table here carries department_id. Composite foreign keys tie a
-- message's or event's department to its ticket's, so a row can never
-- claim a different department from the ticket it belongs to.

-- +goose Up

-- Per-department ticket numbers (IT-1042). Bumped in the same transaction
-- that inserts the ticket; the row lock serialises numbering per department.
CREATE TABLE ticket_counters (
    department_id uuid        PRIMARY KEY REFERENCES departments (id) ON DELETE CASCADE,
    last_number   bigint      NOT NULL CHECK (last_number >= 0),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER ticket_counters_set_updated_at BEFORE UPDATE ON ticket_counters FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

CREATE TABLE tickets (
    id                  uuid PRIMARY KEY,
    department_id       uuid        NOT NULL REFERENCES departments (id) ON DELETE RESTRICT,
    number              bigint      NOT NULL CHECK (number > 0),
    title               text        NOT NULL CHECK (btrim(title) <> '' AND length(title) <= 300),
    description_md      text        NOT NULL DEFAULT '' CHECK (length(description_md) <= 100000),
    requester_id        uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    assignee_id         uuid        REFERENCES users (id) ON DELETE RESTRICT,
    status              text        NOT NULL DEFAULT 'new'
                        CHECK (status IN ('new', 'open', 'waiting_requester', 'waiting_third_party', 'resolved', 'closed')),
    -- 1 high, 2 medium, 3 low.
    impact              smallint    NOT NULL DEFAULT 2 CHECK (impact BETWEEN 1 AND 3),
    urgency             smallint    NOT NULL DEFAULT 2 CHECK (urgency BETWEEN 1 AND 3),
    -- 1 critical … 5 planning. Derived from impact × urgency unless overridden.
    priority            smallint    NOT NULL CHECK (priority BETWEEN 1 AND 5),
    priority_overridden boolean     NOT NULL DEFAULT false,
    due_at              timestamptz,
    resolved_at         timestamptz,
    closed_at           timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (department_id, number),
    -- Target for the composite FKs below.
    UNIQUE (id, department_id),
    CONSTRAINT tickets_resolved_at_matches_status
        CHECK ((status IN ('resolved', 'closed')) = (resolved_at IS NOT NULL)),
    CONSTRAINT tickets_closed_at_matches_status
        CHECK ((status = 'closed') = (closed_at IS NOT NULL))
);
CREATE INDEX tickets_dept_status_idx ON tickets (department_id, status);
CREATE INDEX tickets_dept_assignee_idx ON tickets (department_id, assignee_id);
CREATE INDEX tickets_dept_requester_idx ON tickets (department_id, requester_id);
CREATE INDEX tickets_resolved_at_idx ON tickets (resolved_at) WHERE status = 'resolved';
CREATE TRIGGER tickets_set_updated_at BEFORE UPDATE ON tickets FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- Public replies and internal notes share one timeline. Internal messages
-- must never reach requesters: the repository filters them by permission.
CREATE TABLE messages (
    id            uuid PRIMARY KEY,
    ticket_id     uuid        NOT NULL,
    department_id uuid        NOT NULL,
    author_id     uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    body_md       text        NOT NULL CHECK (btrim(body_md) <> '' AND length(body_md) <= 100000),
    visibility    text        NOT NULL CHECK (visibility IN ('public', 'internal')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT messages_ticket_fk FOREIGN KEY (ticket_id, department_id)
        REFERENCES tickets (id, department_id) ON DELETE CASCADE
);
CREATE INDEX messages_ticket_idx ON messages (ticket_id, id);
CREATE TRIGGER messages_set_updated_at BEFORE UPDATE ON messages FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- Append-only activity trail; drives the activity feed and (v2) the outbox.
-- Like audit_log it has no updated_at: rows never change.
CREATE TABLE ticket_events (
    id            uuid PRIMARY KEY,
    ticket_id     uuid        NOT NULL,
    department_id uuid        NOT NULL,
    actor_id      uuid        REFERENCES users (id) ON DELETE RESTRICT, -- NULL: the system
    type          text        NOT NULL CHECK (type ~ '^[a-z_]+$'),
    -- Internal events (assignment, priority, internal notes) are hidden from
    -- callers without ticket.read_internal, like internal messages.
    visibility    text        NOT NULL CHECK (visibility IN ('public', 'internal')),
    before        jsonb       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(before) = 'object'),
    after         jsonb       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(after) = 'object'),
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ticket_events_ticket_fk FOREIGN KEY (ticket_id, department_id)
        REFERENCES tickets (id, department_id) ON DELETE CASCADE
);
CREATE INDEX ticket_events_ticket_idx ON ticket_events (ticket_id, id);

-- +goose StatementBegin
CREATE FUNCTION linnet_reject_modification() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME
        USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

-- UPDATE is blocked. DELETE only happens through the ON DELETE CASCADE from
-- tickets, which (with ON DELETE RESTRICT from departments and no delete
-- path in the app) means never in practice; blocking it outright would make
-- a hand-run ticket deletion impossible to complete.
CREATE TRIGGER ticket_events_no_update BEFORE UPDATE ON ticket_events
    FOR EACH ROW EXECUTE FUNCTION linnet_reject_modification();

-- Read model for tickets: the row plus the people and prefix the API shows.
-- Recreate it (expand-then-contract) when tickets gains columns.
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

-- +goose Down
DROP VIEW ticket_details;
DROP TABLE ticket_events;
DROP FUNCTION linnet_reject_modification();
DROP TABLE messages;
DROP TABLE tickets;
DROP TABLE ticket_counters;
