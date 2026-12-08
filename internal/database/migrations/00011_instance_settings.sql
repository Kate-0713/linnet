-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Instance-wide settings set in the admin UI (bootstrap config stays in the
-- environment). A single row, enforced by the boolean key.

-- +goose Up
CREATE TABLE instance_settings (
    id         boolean     PRIMARY KEY DEFAULT true CHECK (id),
    -- IANA name. Day boundaries in search ("today", created:2026-12-01) use it.
    timezone   text        NOT NULL DEFAULT 'UTC' CHECK (timezone <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO instance_settings DEFAULT VALUES;
CREATE TRIGGER instance_settings_set_updated_at BEFORE UPDATE ON instance_settings FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- +goose Down
DROP TABLE instance_settings;
