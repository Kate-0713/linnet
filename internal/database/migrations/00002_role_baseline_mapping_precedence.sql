-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Editable built-in roles and group-mapping precedence.

-- +goose Up

-- The code's definition of a built-in role as last applied. On upgrade the
-- difference between the new definition and this baseline is merged into
-- the role, so admin edits survive and new permissions still arrive.
-- NULL for custom roles.
ALTER TABLE roles ADD COLUMN builtin_baseline text[];
-- Until now built-in permissions were reset on every start, so the current
-- permissions are the last-applied definition.
UPDATE roles SET builtin_baseline = permissions WHERE built_in;
ALTER TABLE roles ADD CONSTRAINT roles_baseline_builtin_only
    CHECK (built_in OR builtin_baseline IS NULL);

-- When a user is in several mapped groups for one department and provider,
-- the mapping with the highest precedence decides their role. Unique per
-- (department, provider) so the outcome never depends on row order.
ALTER TABLE group_mappings ADD COLUMN precedence integer;
UPDATE group_mappings g SET precedence = n.rn
FROM (
    SELECT id, row_number() OVER (PARTITION BY department_id, auth_provider_id ORDER BY created_at, id) AS rn
    FROM group_mappings
) n
WHERE n.id = g.id;
ALTER TABLE group_mappings ALTER COLUMN precedence SET NOT NULL;
ALTER TABLE group_mappings ADD CONSTRAINT group_mappings_precedence_key
    UNIQUE (department_id, auth_provider_id, precedence);

-- +goose Down
ALTER TABLE group_mappings DROP COLUMN precedence;
ALTER TABLE roles DROP COLUMN builtin_baseline;
