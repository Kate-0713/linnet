-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- OIDC sign-in.

-- +goose Up

-- The identity provider did MFA for this session, so roles that require
-- MFA are satisfied without Linnet TOTP.
ALTER TABLE sessions ADD COLUMN mfa_via_idp boolean NOT NULL DEFAULT false;

-- Sign-ins in progress: created when the browser is sent to the provider,
-- consumed (deleted) by the callback. Only a hash of the state is kept;
-- the state itself is in the browser's cookie and the redirect.
CREATE TABLE oidc_logins (
    id               uuid PRIMARY KEY,
    state_hash       bytea       NOT NULL UNIQUE CHECK (length(state_hash) = 32),
    auth_provider_id uuid        NOT NULL REFERENCES auth_providers (id) ON DELETE CASCADE,
    nonce            text        NOT NULL,
    code_verifier    text        NOT NULL,
    return_to        text        NOT NULL DEFAULT '/',
    expires_at       timestamptz NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX oidc_logins_expires_idx ON oidc_logins (expires_at);

-- +goose Down
DROP TABLE oidc_logins;
ALTER TABLE sessions DROP COLUMN mfa_via_idp;
