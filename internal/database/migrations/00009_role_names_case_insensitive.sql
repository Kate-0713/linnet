-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Role names are unique ignoring case, like usernames and category names,
-- so "technician" can't sit next to "Technician" in a role picker.
-- (roles_name_key stays; it's implied by this one and harmless.)

-- +goose Up
CREATE UNIQUE INDEX roles_name_lower_key ON roles (lower(name));

-- +goose Down
DROP INDEX roles_name_lower_key;
