-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- New-release banner (ADR 28): Linnet asks GitHub for the latest release
-- daily unless a system admin turns it off.

-- +goose Up
ALTER TABLE instance_settings ADD COLUMN release_check INTEGER NOT NULL DEFAULT 1 CHECK (release_check IN (0, 1));

-- +goose Down
ALTER TABLE instance_settings DROP COLUMN release_check;
