-- name: LockLocalLogin :one
-- Locks the identity row so concurrent guesses are counted one at a time.
SELECT i.id AS identity_id, i.user_id, i.password_hash, i.failed_attempts, i.locked_until, u.active,
       (u.mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled
FROM users u
JOIN identities i ON i.user_id = u.id AND i.provider = 'local'
WHERE lower(u.username) = lower(@username::text)
FOR UPDATE OF i;

-- name: RecordLoginFailure :exec
UPDATE identities
SET failed_attempts = @failed_attempts, locked_until = sqlc.narg(locked_until)
WHERE id = @id;

-- name: RecordLoginSuccess :exec
UPDATE identities
SET failed_attempts = 0,
    locked_until    = NULL,
    last_login_at   = @now::timestamptz,
    password_hash   = COALESCE(sqlc.narg(new_hash), password_hash)
WHERE id = @id;

-- name: CreateSession :exec
INSERT INTO sessions (id, token_hash, user_id, csrf_token, last_seen_at, expires_at, user_agent, ip, mfa_via_idp)
VALUES (@id, @token_hash, @user_id, @csrf_token, @now, @expires_at, @user_agent, @ip, @mfa_via_idp);

-- name: GetSession :one
SELECT s.id, s.user_id, s.csrf_token, s.last_seen_at, s.expires_at,
       u.username, u.email, u.display_name, u.active, u.ui_theme, u.ui_mode,
       (u.mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled,
       (u.mfa_enabled_at IS NULL AND NOT s.mfa_via_idp AND (
            EXISTS (SELECT 1 FROM memberships m JOIN roles r ON r.id = m.role_id
                    WHERE m.user_id = u.id AND r.require_mfa)
         OR EXISTS (SELECT 1 FROM user_global_roles g JOIN roles r ON r.id = g.role_id
                    WHERE g.user_id = u.id AND r.require_mfa)
       ))::boolean AS mfa_enrolment_required
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = @token_hash;

-- name: TouchSession :exec
-- Updates last_seen_at at most once per interval to avoid a write per request.
UPDATE sessions SET last_seen_at = @now
WHERE id = @id AND last_seen_at < @stale_before;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = @id;

-- name: DeleteSessionByToken :exec
DELETE FROM sessions WHERE token_hash = @token_hash;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= @now OR last_seen_at <= @idle_cutoff;

-- name: AnyUsers :one
SELECT EXISTS (SELECT 1 FROM users) AS any;

-- name: SetupLock :exec
-- Serialises setup attempts across replicas for the rest of the transaction.
SELECT pg_advisory_xact_lock(@key::bigint);

-- name: InsertUser :exec
INSERT INTO users (id, username, email, display_name) VALUES (@id, @username, @email, @display_name);

-- name: InsertLocalIdentity :exec
-- A local identity's subject is its user ID; the login name is users.username.
INSERT INTO identities (id, user_id, provider, subject, password_hash)
VALUES (@id, @user_id::uuid, 'local', (@user_id::uuid)::text, @password_hash);

-- name: GrantGlobalRole :execrows
INSERT INTO user_global_roles (user_id, role_id)
SELECT @user_id, id FROM roles WHERE key = @role_key::text AND scope = 'global';

-- name: InsertDepartment :exec
INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (@id, @name, @slug, @ticket_prefix);

-- name: SetPasswordHash :exec
UPDATE identities SET password_hash = @password_hash WHERE id = @id;

-- name: LockMFAState :one
-- Locks the user row so concurrent uses of one TOTP code serialise and the
-- replay check holds.
SELECT u.username, u.mfa_secret, u.mfa_enabled_at, u.mfa_last_step,
       (EXISTS (SELECT 1 FROM memberships m JOIN roles r ON r.id = m.role_id
                WHERE m.user_id = u.id AND r.require_mfa)
     OR EXISTS (SELECT 1 FROM user_global_roles g JOIN roles r ON r.id = g.role_id
                WHERE g.user_id = u.id AND r.require_mfa))::boolean AS mfa_required
FROM users u
WHERE u.id = @user_id
FOR UPDATE OF u;

-- name: SetPendingTOTP :exec
UPDATE users SET mfa_secret = @secret, mfa_enabled_at = NULL, mfa_last_step = NULL WHERE id = @id;

-- name: EnableTOTP :exec
UPDATE users SET mfa_enabled_at = @now::timestamptz, mfa_last_step = @step::bigint WHERE id = @id;

-- name: SetTOTPLastStep :exec
UPDATE users SET mfa_last_step = @step::bigint WHERE id = @id;

-- name: ClearTOTP :exec
UPDATE users SET mfa_secret = NULL, mfa_enabled_at = NULL, mfa_last_step = NULL WHERE id = @id;

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = @user_id;

-- name: InsertRecoveryCode :exec
INSERT INTO recovery_codes (id, user_id, code_hash) VALUES (@id, @user_id, @code_hash);

-- name: UseRecoveryCode :execrows
UPDATE recovery_codes SET used_at = @now::timestamptz
WHERE user_id = @user_id AND code_hash = @code_hash AND used_at IS NULL;

-- name: CreateMFAChallenge :exec
INSERT INTO mfa_challenges (id, token_hash, user_id, identity_id, expires_at)
VALUES (@id, @token_hash, @user_id, @identity_id, @expires_at);

-- name: LockMFAChallenge :one
SELECT c.id, c.user_id, c.identity_id, c.attempts, c.expires_at,
       i.failed_attempts, i.locked_until, u.active
FROM mfa_challenges c
JOIN identities i ON i.id = c.identity_id
JOIN users u ON u.id = c.user_id
WHERE c.token_hash = @token_hash
FOR UPDATE OF c, i;

-- name: IncrementChallengeAttempts :exec
UPDATE mfa_challenges SET attempts = attempts + 1 WHERE id = @id;

-- name: DeleteMFAChallenge :exec
DELETE FROM mfa_challenges WHERE id = @id;

-- name: DeleteExpiredChallenges :execrows
DELETE FROM mfa_challenges WHERE expires_at <= @now;

-- name: LockLocalIdentityByUser :one
SELECT id, password_hash, failed_attempts, locked_until
FROM identities
WHERE user_id = @user_id AND provider = 'local'
FOR UPDATE;

-- name: GetProviderPolicy :one
SELECT kind, enabled, link_by_username FROM auth_providers WHERE id = @id;

-- name: LockExternalIdentity :one
SELECT i.id AS identity_id, i.user_id, u.active, (u.mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled
FROM identities i
JOIN users u ON u.id = i.user_id
WHERE i.auth_provider_id = @provider_id AND i.subject = @subject
FOR UPDATE OF i, u;

-- name: LockUserByUsername :one
SELECT id, active, (mfa_enabled_at IS NOT NULL)::boolean AS mfa_enabled,
       EXISTS (SELECT 1 FROM identities i WHERE i.user_id = users.id AND i.auth_provider_id = @provider_id)::boolean AS has_provider_identity
FROM users
WHERE lower(username) = lower(@username::text)
FOR UPDATE;

-- name: InsertExternalIdentity :exec
INSERT INTO identities (id, user_id, provider, auth_provider_id, subject)
VALUES (@id, @user_id, @provider, @auth_provider_id, @subject);

-- name: EmailTakenByOther :one
SELECT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower(@email::text) AND id <> @user_id)::boolean;

-- name: UpdateProfile :exec
UPDATE users SET display_name = @display_name, email = @email WHERE id = @id;

-- name: GetProfile :one
SELECT display_name, email FROM users WHERE id = @id;

-- name: ProviderMappings :many
-- Mappings for live departments only: an archived department's
-- memberships are left as they are.
SELECT g.department_id, g.group_name, g.role_id, g.precedence
FROM group_mappings g
JOIN departments d ON d.id = g.department_id
WHERE g.auth_provider_id = @provider_id AND d.archived_at IS NULL;

-- name: LockUserMemberships :many
SELECT department_id, role_id, source FROM memberships WHERE user_id = @user_id FOR UPDATE;

-- name: InsertSyncedMembership :exec
INSERT INTO memberships (user_id, department_id, role_id, source)
VALUES (@user_id, @department_id, @role_id, 'group_sync');

-- name: UpdateSyncedMembership :exec
UPDATE memberships SET role_id = @role_id
WHERE user_id = @user_id AND department_id = @department_id AND source = 'group_sync';

-- name: DeleteSyncedMembership :exec
DELETE FROM memberships
WHERE user_id = @user_id AND department_id = @department_id AND source = 'group_sync';

-- name: DirectoryIdentitiesByUsername :many
-- A Linnet user's directory identities, for the lockout check before the
-- directory is asked.
SELECT i.id, i.auth_provider_id, i.failed_attempts, i.locked_until, u.active
FROM users u
JOIN identities i ON i.user_id = u.id AND i.provider = 'ldap'
WHERE lower(u.username) = lower(@username::text);

-- name: DirectoryIdentityByUser :one
SELECT i.id, i.auth_provider_id, i.failed_attempts, i.locked_until, u.username
FROM identities i
JOIN users u ON u.id = i.user_id
WHERE i.user_id = @user_id AND i.provider = 'ldap'
ORDER BY i.created_at
LIMIT 1;

-- name: LockIdentityFailures :one
SELECT failed_attempts FROM identities WHERE id = @id FOR UPDATE;

-- name: AnyLinkingDirectory :one
SELECT EXISTS (SELECT 1 FROM auth_providers WHERE kind = 'ldap' AND enabled AND link_by_username)::boolean;

-- name: HasExternalIdentity :one
SELECT EXISTS (SELECT 1 FROM identities WHERE user_id = @user_id AND provider <> 'local')::boolean;

-- name: ClearLocalPassword :execrows
-- Linking moves the account to the provider: the old password must not
-- remain as a way in (a person disabled in the directory could use it).
UPDATE identities SET password_hash = NULL, failed_attempts = 0, locked_until = NULL
WHERE user_id = @user_id AND provider = 'local' AND password_hash IS NOT NULL;

-- name: SetPreferences :exec
UPDATE users SET ui_theme = @ui_theme, ui_mode = @ui_mode WHERE id = @id;
