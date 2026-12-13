-- Mailboxes belong to a department: every query a person can reach takes
-- department_id. The poller's queries act for the system.

-- name: GetMailbox :one
SELECT * FROM mailboxes WHERE department_id = @department_id;

-- name: InsertMailbox :exec
INSERT INTO mailboxes (id, department_id, address, host, port, security, username, password, folder,
                       active, create_requesters, require_auth, authserv_id)
VALUES (@id, @department_id, @address, @host, @port, @security, @username, @password, @folder,
        @active, @create_requesters, @require_auth, @authserv_id);

-- name: UpdateMailbox :exec
-- A new server or folder starts polling afresh (uid_validity 0): mail
-- already in it is never imported.
UPDATE mailboxes
SET address = @address, host = @host, port = @port, security = @security, username = @username,
    folder = @folder, active = @active, create_requesters = @create_requesters,
    require_auth = @require_auth, authserv_id = @authserv_id,
    uid_validity = CASE WHEN host = @host AND username = @username AND folder = @folder THEN uid_validity ELSE 0 END,
    last_uid = CASE WHEN host = @host AND username = @username AND folder = @folder THEN last_uid ELSE 0 END
WHERE department_id = @department_id;

-- name: SetMailboxPassword :exec
UPDATE mailboxes SET password = @password WHERE department_id = @department_id;

-- name: DeleteMailbox :execrows
DELETE FROM mailboxes WHERE department_id = @department_id;

-- name: ActiveMailboxes :many
SELECT m.* FROM mailboxes m JOIN departments d ON d.id = m.department_id
WHERE m.active AND d.archived_at IS NULL ORDER BY m.id;

-- name: SetCursor :exec
UPDATE mailboxes SET uid_validity = @uid_validity, last_uid = @last_uid WHERE id = @id;

-- name: SetPollResult :exec
UPDATE mailboxes SET last_polled_at = @last_polled_at, last_error = @last_error WHERE id = @id;

-- name: SeenMessage :one
SELECT count(*) FROM inbound_messages WHERE mailbox_id = @mailbox_id AND message_key = @message_key;

-- name: RecordMessage :exec
INSERT INTO inbound_messages (id, mailbox_id, department_id, message_key, from_address, subject, outcome, reason, ticket_id)
VALUES (@id, @mailbox_id, @department_id, @message_key, @from_address, @subject, @outcome, @reason, @ticket_id)
ON CONFLICT (mailbox_id, message_key) DO NOTHING;

-- name: RecentMessages :many
SELECT i.id, i.from_address, i.subject, i.outcome, i.reason, i.received_at,
       t.number AS ticket_number, d.ticket_prefix
FROM inbound_messages i
JOIN departments d ON d.id = i.department_id
LEFT JOIN tickets t ON t.id = i.ticket_id
WHERE i.department_id = @department_id
ORDER BY i.received_at DESC, i.id DESC
LIMIT 50;

-- name: PruneMessages :execrows
DELETE FROM inbound_messages WHERE received_at < @before;

-- name: TicketByID :one
-- For threading by In-Reply-To: the ticket's number, in this department only.
SELECT number FROM tickets WHERE id = @id AND department_id = @department_id;

-- name: TicketPrefix :one
SELECT ticket_prefix FROM departments WHERE id = @id;

-- name: OwnAddresses :many
-- Addresses Linnet sends from: mail from them is never a ticket (loops).
SELECT email_from_address AS address FROM instance_settings WHERE email_from_address <> ''
UNION SELECT email_from_address FROM departments WHERE email_from_address <> ''
UNION SELECT address FROM mailboxes;

-- name: MemberByEmail :one
-- An active account with this address and its membership here, if any.
SELECT u.id, u.username, u.active,
       CAST(EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id AND m.department_id = @department_id) AS BOOLEAN) AS member
FROM users u WHERE lower(u.email) = lower(CAST(@email AS TEXT));

-- name: RoleIDByKey :one
SELECT id FROM roles WHERE key = @key;

-- name: UsernameTaken :one
SELECT count(*) FROM users WHERE lower(username) = lower(CAST(@username AS TEXT));
