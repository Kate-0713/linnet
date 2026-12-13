-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Change approvals (v3 step 5; ADR 38).

-- +goose Up

-- One row per listed approver. No decision means still waiting.
CREATE TABLE change_approvals (
    change_id     TEXT    NOT NULL,
    department_id TEXT    NOT NULL,
    approver_id   TEXT    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    decision      TEXT    CHECK (decision IN ('approved', 'rejected')),
    comment       TEXT    NOT NULL DEFAULT '' CHECK (length(comment) <= 2000),
    -- The plan the decision was made on.
    plan_version  INTEGER CHECK (plan_version >= 1),
    decided_at    TEXT CHECK (decided_at GLOB '????-??-??T??:??:??.??????Z'),
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                  CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                  CHECK (updated_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (change_id, approver_id),
    CHECK ((decision IS NULL) = (decided_at IS NULL)),
    CHECK ((decision IS NULL) = (plan_version IS NULL)),
    FOREIGN KEY (change_id, department_id) REFERENCES changes (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX change_approvals_approver_idx ON change_approvals (department_id, approver_id);
-- +goose StatementBegin
CREATE TRIGGER change_approvals_set_updated_at AFTER UPDATE ON change_approvals
BEGIN
    UPDATE change_approvals SET updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now') WHERE rowid = NEW.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE change_approvals;
