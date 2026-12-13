-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Prometheus metrics (ADR 27): off until a system admin makes a scrape
-- token. Only its SHA-256 is stored.

-- +goose Up
ALTER TABLE instance_settings ADD COLUMN metrics_token_hash BLOB
    CHECK (metrics_token_hash IS NULL OR length(metrics_token_hash) = 32);

-- +goose Down
ALTER TABLE instance_settings DROP COLUMN metrics_token_hash;
