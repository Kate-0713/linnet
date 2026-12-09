-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- File attachments on messages. The file bytes live in the attachments
-- directory (LINNET_DATA_DIR/attachments), named by attachment ID.

-- +goose Up

-- A message may now be just attachments with no text. The service still
-- requires text or at least one file.
ALTER TABLE messages DROP CONSTRAINT messages_body_md_check;
ALTER TABLE messages ADD CONSTRAINT messages_body_md_check CHECK (length(body_md) <= 100000);

-- Target for the composite key below.
ALTER TABLE messages ADD CONSTRAINT messages_id_ticket_dept_key UNIQUE (id, ticket_id, department_id);

-- An attachment has no visibility of its own: it takes its message's, so
-- a file on an internal note is internal through every path.
CREATE TABLE attachments (
    id            uuid PRIMARY KEY,
    department_id uuid        NOT NULL,
    ticket_id     uuid        NOT NULL,
    message_id    uuid        NOT NULL,
    uploader_id   uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- Cleaned original name, for display and Content-Disposition only.
    filename      text        NOT NULL CHECK (length(filename) BETWEEN 1 AND 255),
    -- Canonical type for the extension (not what the client claimed).
    content_type  text        NOT NULL CHECK (content_type <> ''),
    size_bytes    bigint      NOT NULL CHECK (size_bytes >= 0),
    sha256        bytea       NOT NULL CHECK (length(sha256) = 32),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT attachments_message_fk FOREIGN KEY (message_id, ticket_id, department_id)
        REFERENCES messages (id, ticket_id, department_id) ON DELETE CASCADE
);
CREATE INDEX attachments_message_idx ON attachments (message_id);
CREATE INDEX attachments_ticket_idx ON attachments (ticket_id);
CREATE TRIGGER attachments_set_updated_at BEFORE UPDATE ON attachments FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- +goose Down
DROP TABLE attachments;
ALTER TABLE messages DROP CONSTRAINT messages_id_ticket_dept_key;
ALTER TABLE messages DROP CONSTRAINT messages_body_md_check;
-- NOT VALID: attachment-only messages may exist; old rows stay as they are.
ALTER TABLE messages ADD CONSTRAINT messages_body_md_check
    CHECK (btrim(body_md) <> '' AND length(body_md) <= 100000) NOT VALID;
