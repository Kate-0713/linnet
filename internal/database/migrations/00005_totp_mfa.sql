-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- TOTP multi-factor authentication.

-- +goose Up

-- users.mfa_secret (encrypted) and users.mfa_enabled_at already exist.
-- A secret with no mfa_enabled_at is an enrolment awaiting confirmation.
-- The last accepted 30-second time step stops a code from being used twice.
ALTER TABLE users ADD COLUMN mfa_last_step bigint;

-- Holders of a role with require_mfa must enrol before they can use
-- anything but the enrolment endpoints. On for System admin by default.
ALTER TABLE roles ADD COLUMN require_mfa boolean NOT NULL DEFAULT false;
UPDATE roles SET require_mfa = true WHERE key = 'system.admin';

-- Issued after a correct password when the user has MFA. Short-lived and
-- single-use; it is not a session and grants nothing on its own.
CREATE TABLE mfa_challenges (
    id          uuid PRIMARY KEY,
    token_hash  bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    user_id     uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    identity_id uuid        NOT NULL REFERENCES identities (id) ON DELETE CASCADE,
    attempts    integer     NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    expires_at  timestamptz NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX mfa_challenges_user_id_idx ON mfa_challenges (user_id);
CREATE INDEX mfa_challenges_expires_at_idx ON mfa_challenges (expires_at);
CREATE TRIGGER mfa_challenges_set_updated_at BEFORE UPDATE ON mfa_challenges FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- One-time recovery codes, stored as HMAC-SHA256 under a key derived from
-- LINNET_SECRET_KEY, so a database dump alone can't be brute-forced.
CREATE TABLE recovery_codes (
    id         uuid PRIMARY KEY,
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash  bytea       NOT NULL CHECK (length(code_hash) = 32),
    used_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, code_hash)
);
CREATE TRIGGER recovery_codes_set_updated_at BEFORE UPDATE ON recovery_codes FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- +goose Down
DROP TABLE recovery_codes;
DROP TABLE mfa_challenges;
ALTER TABLE roles DROP COLUMN require_mfa;
ALTER TABLE users DROP COLUMN mfa_last_step;
