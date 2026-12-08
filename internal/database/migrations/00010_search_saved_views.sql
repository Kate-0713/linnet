-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Full-text search, fuzzy title matching and saved views.

-- +goose Up

-- pg_trgm is a trusted extension (Postgres 13+): the database owner can
-- create it without superuser.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Title weighs more than description. Generated columns keep themselves in
-- step with the text, so there's no trigger or job to maintain.
ALTER TABLE tickets ADD COLUMN search_vector tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('english'::regconfig, title), 'A') ||
    setweight(to_tsvector('english'::regconfig, description_md), 'B')
) STORED;
CREATE INDEX tickets_search_idx ON tickets USING gin (search_vector);
CREATE INDEX tickets_title_trgm_idx ON tickets USING gin (title gin_trgm_ops);

-- Messages are searched one by one with their own visibility, so text that
-- only appears in an internal note never matches for a requester.
ALTER TABLE messages ADD COLUMN search_vector tsvector GENERATED ALWAYS AS (
    to_tsvector('english'::regconfig, body_md)
) STORED;
CREATE INDEX messages_search_idx ON messages USING gin (search_vector);

-- A saved ticket query. owner_id NULL means shared with the department
-- (managed by department admins); otherwise it's personal. The query is
-- run with the viewer's own permissions, so a view can only ever narrow
-- what they could already see.
CREATE TABLE saved_views (
    id            uuid PRIMARY KEY,
    department_id uuid        NOT NULL REFERENCES departments (id) ON DELETE CASCADE,
    owner_id      uuid        REFERENCES users (id) ON DELETE CASCADE,
    name          text        NOT NULL CHECK (btrim(name) <> '' AND length(name) <= 100),
    query         text        NOT NULL CHECK (length(query) <= 2000),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX saved_views_personal_name_key ON saved_views (department_id, owner_id, lower(name)) WHERE owner_id IS NOT NULL;
CREATE UNIQUE INDEX saved_views_shared_name_key ON saved_views (department_id, lower(name)) WHERE owner_id IS NULL;
CREATE TRIGGER saved_views_set_updated_at BEFORE UPDATE ON saved_views FOR EACH ROW EXECUTE FUNCTION linnet_set_updated_at();

-- +goose Down
DROP TABLE saved_views;
DROP INDEX messages_search_idx;
ALTER TABLE messages DROP COLUMN search_vector;
DROP INDEX tickets_title_trgm_idx;
DROP INDEX tickets_search_idx;
ALTER TABLE tickets DROP COLUMN search_vector;
-- pg_trgm is left installed: other objects may depend on it.
