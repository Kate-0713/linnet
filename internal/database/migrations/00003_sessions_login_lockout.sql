-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Server-side sessions and brute-force lockout for local logins.

-- +goose Up

CREATE TABLE sessions (
    id           uuid PRIMARY KEY,
    -- SHA-256 of the cookie token. The token itself is never stored, so a
    -- database leak does not hand out live sessions.
    token_hash   bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Synchroniser token the SPA echoes in X-CSRF-Token on unsafe requests.
    csrf_token   text        NOT NULL CHECK (length(csrf_token) >= 32),
    last_seen_at timestamptz NOT NULL,
    -- Absolute expiry; the idle timeout is checked against last_seen_at.
    expires_at   timestamptz NOT NULL,
    user_agent   text        NOT NULL DEFAULT '',
    ip           text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);
CREATE TRIGGER sessions_set_updated_at BEFORE UPDATE ON sessions FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- Consecutive failed password attempts and the resulting lock.
ALTER TABLE identities
    ADD COLUMN failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    ADD COLUMN locked_until    timestamptz;

-- +goose Down
ALTER TABLE identities DROP COLUMN locked_until, DROP COLUMN failed_attempts;
DROP TABLE sessions;
