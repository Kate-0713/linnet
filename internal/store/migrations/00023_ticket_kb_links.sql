-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Articles linked to tickets (v3 step 3; ADR 36).

-- +goose Up

-- Both keys carry department_id, so a ticket and an article from different
-- departments can't be linked.
CREATE TABLE ticket_kb_links (
    ticket_id     TEXT NOT NULL,
    article_id    TEXT NOT NULL,
    department_id TEXT NOT NULL,
    created_by    TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'))
                       CHECK (created_at GLOB '????-??-??T??:??:??.??????Z'),
    PRIMARY KEY (ticket_id, article_id),
    FOREIGN KEY (ticket_id, department_id) REFERENCES tickets (id, department_id) ON DELETE CASCADE,
    FOREIGN KEY (article_id, department_id) REFERENCES kb_articles (id, department_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX ticket_kb_links_article_idx ON ticket_kb_links (article_id);

-- +goose Down
DROP TABLE ticket_kb_links;
