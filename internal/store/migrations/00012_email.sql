-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Email to requesters (v2 step 4; ADR 19): one SMTP server for the
-- instance, an optional From per department. Expand only.

-- +goose Up
ALTER TABLE instance_settings ADD COLUMN smtp_host TEXT NOT NULL DEFAULT ''
    CHECK (length(smtp_host) <= 253 AND smtp_host NOT GLOB '*[ /:' || char(9, 10, 13) || ']*');
ALTER TABLE instance_settings ADD COLUMN smtp_port INTEGER NOT NULL DEFAULT 587
    CHECK (smtp_port BETWEEN 1 AND 65535);
-- starttls: upgrade on 587. tls: implicit TLS on 465. none: no encryption,
-- for a relay on the same host or network only.
ALTER TABLE instance_settings ADD COLUMN smtp_security TEXT NOT NULL DEFAULT 'starttls'
    CHECK (smtp_security IN ('starttls', 'tls', 'none'));
ALTER TABLE instance_settings ADD COLUMN smtp_username TEXT NOT NULL DEFAULT ''
    CHECK (length(smtp_username) <= 255);
-- Sealed with secretbox (context "smtp"); NULL when there is none.
ALTER TABLE instance_settings ADD COLUMN smtp_password BLOB
    CHECK (smtp_password IS NULL OR length(smtp_password) > 0);
ALTER TABLE instance_settings ADD COLUMN email_from_name TEXT NOT NULL DEFAULT 'Linnet'
    CHECK (trim(email_from_name) <> '' AND length(email_from_name) <= 100);
ALTER TABLE instance_settings ADD COLUMN email_from_address TEXT NOT NULL DEFAULT ''
    CHECK (length(email_from_address) <= 254);

-- Requester emails are off until a department admin turns them on, so
-- existing departments don't start mailing people after an upgrade.
ALTER TABLE departments ADD COLUMN email_enabled INTEGER NOT NULL DEFAULT 0
    CHECK (email_enabled IN (0, 1));
-- Empty: the instance's From.
ALTER TABLE departments ADD COLUMN email_from_name TEXT NOT NULL DEFAULT ''
    CHECK (length(email_from_name) <= 100);
ALTER TABLE departments ADD COLUMN email_from_address TEXT NOT NULL DEFAULT ''
    CHECK (length(email_from_address) <= 254);

-- +goose Down
ALTER TABLE departments DROP COLUMN email_from_address;
ALTER TABLE departments DROP COLUMN email_from_name;
ALTER TABLE departments DROP COLUMN email_enabled;
ALTER TABLE instance_settings DROP COLUMN email_from_address;
ALTER TABLE instance_settings DROP COLUMN email_from_name;
ALTER TABLE instance_settings DROP COLUMN smtp_password;
ALTER TABLE instance_settings DROP COLUMN smtp_username;
ALTER TABLE instance_settings DROP COLUMN smtp_security;
ALTER TABLE instance_settings DROP COLUMN smtp_port;
ALTER TABLE instance_settings DROP COLUMN smtp_host;
