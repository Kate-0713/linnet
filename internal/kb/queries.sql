-- SPDX-FileCopyrightText: 2026 Kate O'Grady
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Every query here filters by department_id.

-- name: GetArticle :one
SELECT a.id, a.slug, a.visibility, a.category_id, c.name AS category_name,
       a.current_revision_id, a.published_at, a.archived_at, a.created_at
FROM kb_articles a
LEFT JOIN categories c ON c.id = a.category_id
WHERE a.id = @id AND a.department_id = @department_id;

-- name: InsertArticle :exec
INSERT INTO kb_articles (id, department_id, visibility, category_id, created_by)
VALUES (@id, @department_id, @visibility, @category_id, @created_by);

-- name: SlugTaken :one
SELECT EXISTS (SELECT 1 FROM kb_articles WHERE department_id = @department_id AND slug = @slug);

-- name: CategoryUsable :one
SELECT EXISTS (SELECT 1 FROM categories WHERE id = @id AND department_id = @department_id AND archived_at IS NULL);

-- name: SetArticleMeta :exec
UPDATE kb_articles SET visibility = @visibility, category_id = @category_id
WHERE id = @id AND department_id = @department_id;

-- name: SetPublished :exec
UPDATE kb_articles
SET current_revision_id = @current_revision_id, published_at = @published_at, published_by = @published_by
WHERE id = @id AND department_id = @department_id;

-- name: SetSlug :exec
UPDATE kb_articles SET slug = @slug
WHERE id = @id AND department_id = @department_id AND slug IS NULL;

-- name: SetArchived :exec
UPDATE kb_articles SET archived_at = @archived_at
WHERE id = @id AND department_id = @department_id;

-- name: InsertRevision :exec
INSERT INTO kb_revisions (id, department_id, article_id, number, title, body_md, author_id)
VALUES (@id, @department_id, @article_id, @number, @title, @body_md, @author_id);

-- name: LatestRevisionNumber :one
SELECT CAST(COALESCE(max(number), 0) AS INTEGER) FROM kb_revisions
WHERE article_id = @article_id AND department_id = @department_id;

-- name: GetRevision :one
SELECT r.id, r.number, r.title, r.body_md, r.author_id, u.display_name AS author_name, r.created_at
FROM kb_revisions r
JOIN users u ON u.id = r.author_id
WHERE r.article_id = @article_id AND r.department_id = @department_id AND r.number = @number;

-- name: GetRevisionByID :one
SELECT r.id, r.number, r.title, r.body_md, r.author_id, u.display_name AS author_name, r.created_at
FROM kb_revisions r
JOIN users u ON u.id = r.author_id
WHERE r.id = @id AND r.article_id = @article_id AND r.department_id = @department_id;

-- name: ListRevisions :many
SELECT r.id, r.number, r.title, r.author_id, u.display_name AS author_name, r.created_at
FROM kb_revisions r
JOIN users u ON u.id = r.author_id
WHERE r.article_id = @article_id AND r.department_id = @department_id
ORDER BY r.number DESC;

-- name: InsertFile :exec
INSERT INTO attachments (id, department_id, kb_article_id, uploader_id, filename, content_type, size_bytes, sha256)
VALUES (@id, @department_id, @kb_article_id, @uploader_id, @filename, @content_type, @size_bytes, @sha256);

-- name: CountFiles :one
SELECT count(*) FROM attachments WHERE kb_article_id = @kb_article_id AND department_id = @department_id;

-- name: GetFile :one
SELECT id, filename, content_type, size_bytes, sha256, created_at
FROM attachments
WHERE id = @id AND kb_article_id = @kb_article_id AND department_id = @department_id;

-- name: GetRevisionFile :one
SELECT a.id, a.filename, a.content_type, a.size_bytes, a.sha256, a.created_at
FROM kb_revision_files f
JOIN attachments a ON a.id = f.attachment_id
WHERE f.revision_id = @revision_id AND f.attachment_id = @id
  AND f.article_id = @article_id AND f.department_id = @department_id;

-- name: ListRevisionFiles :many
SELECT a.id, a.filename, a.content_type, a.size_bytes, a.created_at
FROM kb_revision_files f
JOIN attachments a ON a.id = f.attachment_id
WHERE f.revision_id = @revision_id AND f.department_id = @department_id
ORDER BY a.id;

-- name: InsertRevisionFile :exec
INSERT INTO kb_revision_files (revision_id, attachment_id, article_id, department_id)
VALUES (@revision_id, @attachment_id, @article_id, @department_id);

-- name: UserName :one
-- Users aren't department-scoped.
SELECT display_name FROM users WHERE id = @id;
