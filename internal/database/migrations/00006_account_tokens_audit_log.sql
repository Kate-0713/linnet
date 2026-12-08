-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Admin-managed account lifecycle (invites, password resets) and the
-- append-only audit log.

-- +goose Up

-- One-time links an admin hands to a user: an invite to set a first
-- password, or a password reset. Only the SHA-256 of the token is stored.
CREATE TABLE account_tokens (
    id         uuid PRIMARY KEY,
    token_hash bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       text        NOT NULL CHECK (kind IN ('invite', 'password_reset')),
    created_by uuid        REFERENCES users (id) ON DELETE SET NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX account_tokens_user_id_idx ON account_tokens (user_id);
CREATE INDEX account_tokens_expires_at_idx ON account_tokens (expires_at);
CREATE TRIGGER account_tokens_set_updated_at BEFORE UPDATE ON account_tokens FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- Admin actions and permission changes. Rows are never updated, so there is
-- no updated_at, and the actor is a snapshot (ID and username at the time)
-- with no foreign key, so deleting a user can't rewrite history.
CREATE TABLE audit_log (
    id             uuid PRIMARY KEY,
    actor_id       uuid,
    actor_username text        NOT NULL DEFAULT '',
    action         text        NOT NULL CHECK (action ~ '^[a-z_]+(\.[a-z_]+)+$'),
    target_type    text        NOT NULL DEFAULT '',
    target_id      uuid,
    details        jsonb       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(details) = 'object'),
    ip             text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_created_at_idx ON audit_log (created_at);
CREATE INDEX audit_log_target_idx ON audit_log (target_type, target_id);
CREATE INDEX audit_log_actor_idx ON audit_log (actor_id);

-- +goose StatementBegin
CREATE FUNCTION linnet_audit_log_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only'
        USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

-- Guards against application bugs; a database superuser can still drop
-- the trigger, which is what database-level access control is for.
CREATE TRIGGER audit_log_no_update BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION linnet_audit_log_append_only();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION linnet_audit_log_append_only();

-- +goose Down
DROP TABLE audit_log;
DROP FUNCTION linnet_audit_log_append_only();
DROP TABLE account_tokens;
