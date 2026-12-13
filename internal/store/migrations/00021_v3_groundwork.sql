-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Groundwork for the knowledge base and change control (v3 step 1; ADR 32).

-- +goose Up

-- The permissions a custom role's admin has already made a decision about.
-- Anything newer that the role doesn't hold is offered on the Roles page.
-- NULL for built-in roles, which are merged on upgrade instead.
ALTER TABLE roles ADD COLUMN reviewed_permissions TEXT
    CHECK (json_valid(reviewed_permissions) AND json_type(reviewed_permissions) = 'array');

-- Existing custom roles have seen everything that existed before v3.
UPDATE roles SET reviewed_permissions = json_array(
    'dept.admin', 'recurring.manage', 'system.admin', 'ticket.assign', 'ticket.create',
    'ticket.note', 'ticket.read', 'ticket.read_internal', 'ticket.read_own',
    'ticket.reply', 'ticket.reply_own', 'ticket.update')
WHERE NOT built_in;

-- Where an imported record came from, so an import can be run again without
-- making duplicates. Both NULL, or both set. Accounts are instance-wide, so
-- their references are too; a ticket's is unique within its department.
ALTER TABLE users ADD COLUMN external_source TEXT
    CHECK (length(external_source) BETWEEN 1 AND 50);
ALTER TABLE users ADD COLUMN external_id TEXT
    CHECK (length(external_id) BETWEEN 1 AND 200
           AND (external_id IS NULL) = (external_source IS NULL));
CREATE UNIQUE INDEX users_external_ref_key ON users (external_source, external_id)
    WHERE external_id IS NOT NULL;

ALTER TABLE tickets ADD COLUMN external_source TEXT
    CHECK (length(external_source) BETWEEN 1 AND 50);
ALTER TABLE tickets ADD COLUMN external_id TEXT
    CHECK (length(external_id) BETWEEN 1 AND 200
           AND (external_id IS NULL) = (external_source IS NULL));
CREATE UNIQUE INDEX tickets_external_ref_key ON tickets (department_id, external_source, external_id)
    WHERE external_id IS NOT NULL;

-- +goose Down
DROP INDEX tickets_external_ref_key;
ALTER TABLE tickets DROP COLUMN external_id;
ALTER TABLE tickets DROP COLUMN external_source;
DROP INDEX users_external_ref_key;
ALTER TABLE users DROP COLUMN external_id;
ALTER TABLE users DROP COLUMN external_source;
ALTER TABLE roles DROP COLUMN reviewed_permissions;
