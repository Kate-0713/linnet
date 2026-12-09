-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Appearance settings, kept with the account so they follow the person
-- between browsers. NULL means the default (Standard, following the system).

-- +goose Up
ALTER TABLE users ADD COLUMN ui_theme text CHECK (ui_theme IN ('standard', 'rosepine'));
ALTER TABLE users ADD COLUMN ui_mode text CHECK (ui_mode IN ('system', 'light', 'dark'));

-- +goose Down
ALTER TABLE users DROP COLUMN ui_mode;
ALTER TABLE users DROP COLUMN ui_theme;
