-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Email to tickets (v2 step 7; ADR 25): one IMAP mailbox per department.

-- +goose Up
CREATE TABLE mailboxes (
    id                TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    department_id     TEXT    NOT NULL UNIQUE REFERENCES departments (id) ON DELETE CASCADE,
    -- The address people write to: replies to Linnet's emails come here,
    -- and mail from it is never turned into tickets (loops).
    address           TEXT    NOT NULL CHECK (length(address) BETWEEN 3 AND 254),
    host              TEXT    NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    port              INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
    -- tls: implicit TLS (993). starttls: upgrade (143). Never plain text:
    -- the password would cross the network in the clear.
    security          TEXT    NOT NULL CHECK (security IN ('tls', 'starttls')),
    username          TEXT    NOT NULL CHECK (length(username) BETWEEN 1 AND 255),
    -- Sealed with secretbox (context "mailbox:<id>").
    password          BLOB    NOT NULL CHECK (length(password) > 0),
    folder            TEXT    NOT NULL DEFAULT 'INBOX' CHECK (length(folder) BETWEEN 1 AND 255),
    active            INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    -- Unknown senders get a requester account (off: their mail is ignored).
    create_requesters INTEGER NOT NULL DEFAULT 0 CHECK (create_requesters IN (0, 1)),
    -- Only mail the receiving server vouches for (DMARC, DKIM or SPF pass
    -- in Authentication-Results) becomes a ticket or reply.
    require_auth      INTEGER NOT NULL DEFAULT 1 CHECK (require_auth IN (0, 1)),
    -- Whose Authentication-Results to trust; empty: the topmost header.
    authserv_id       TEXT    NOT NULL DEFAULT '' CHECK (length(authserv_id) <= 253),
    -- Where polling has got to: messages with a UID above last_uid are new.
    -- A new uid_validity (the mailbox was rebuilt) starts again from now.
    uid_validity      INTEGER NOT NULL DEFAULT 0,
    last_uid          INTEGER NOT NULL DEFAULT 0,
    last_polled_at    TEXT    CHECK (last_polled_at GLOB '????-??-??T??:??:??.??????Z'),
    last_error        TEXT    NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
    created_at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                              CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                              CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z')
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER mailboxes_set_updated_at AFTER UPDATE OF address, host, port, security, username, password, folder, active, create_requesters, require_auth, authserv_id ON mailboxes
BEGIN
    UPDATE mailboxes SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- What happened to each message read, for the settings page and so a
-- message is never handled twice (by Message-ID). Kept 90 days.
CREATE TABLE inbound_messages (
    id            TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 36),
    mailbox_id    TEXT    NOT NULL REFERENCES mailboxes (id) ON DELETE CASCADE,
    department_id TEXT    NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    -- Message-ID, or a hash of the message when it has none.
    message_key   TEXT    NOT NULL CHECK (length(message_key) BETWEEN 1 AND 1000),
    from_address  TEXT    NOT NULL DEFAULT '' CHECK (length(from_address) <= 320),
    subject       TEXT    NOT NULL DEFAULT '' CHECK (length(subject) <= 300),
    outcome       TEXT    NOT NULL CHECK (outcome IN ('created', 'replied', 'ignored', 'rejected')),
    reason        TEXT    NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
    ticket_id     TEXT    REFERENCES tickets (id) ON DELETE SET NULL,
    received_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                          CHECK (received_at GLOB '????-??-??T??:??:??.??????Z'),
    UNIQUE (mailbox_id, message_key)
) STRICT;
CREATE INDEX inbound_messages_mailbox_idx ON inbound_messages (mailbox_id, received_at);

-- +goose Down
DROP TABLE inbound_messages;
DROP TABLE mailboxes;
