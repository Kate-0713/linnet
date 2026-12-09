-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Directory and SSO sign-in.

-- +goose Up

-- Opt-in, per provider: a first sign-in whose username matches an existing
-- Linnet account is linked to it (how a local account moves to SSO).
ALTER TABLE auth_providers ADD COLUMN link_by_username boolean NOT NULL DEFAULT false;

-- Directory accounts are tried in this order when a username isn't local.
ALTER TABLE auth_providers ADD COLUMN position integer NOT NULL DEFAULT 0;

-- Case-insensitive provider names, like roles.
CREATE UNIQUE INDEX auth_providers_name_lower_key ON auth_providers (lower(name));

-- +goose Down
DROP INDEX auth_providers_name_lower_key;
ALTER TABLE auth_providers DROP COLUMN position;
ALTER TABLE auth_providers DROP COLUMN link_by_username;
