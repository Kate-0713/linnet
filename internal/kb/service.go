// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package kb is each department's knowledge base: versioned Markdown
// articles (ADR 33).
//
// What a caller sees depends only on their permissions in the department:
//
//   - kb.write: every article, drafts, history and archived ones included;
//   - kb.read_internal: the published revision of articles not archived;
//   - any other member: the same, for 'requesters' articles only.
//
// Readers get nothing that would show a draft exists. An article they may
// not see is ErrNotFound, so IDs can't be probed.
package kb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/kb/kbdb"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// Limits.
const (
	MaxTitleLen        = 300
	MaxBodyLen         = 100_000
	MaxFilesPerArticle = 100
	maxSlugLen         = 80
)

var (
	// ErrNotFound means there is no such article, revision or file for
	// this caller.
	ErrNotFound = errors.New("kb: not found")
	// ErrForbidden means the caller lacks the permission.
	ErrForbidden = errors.New("kb: not allowed")
	// ErrConflict means a newer revision exists than the one the caller
	// was working from.
	ErrConflict = errors.New("kb: the article has changed")
	// ErrArchived means the article must be restored from the archive first.
	ErrArchived = errors.New("kb: the article is archived")
	// ErrNoStore means no file store is configured.
	ErrNoStore = errors.New("kb: files are not configured")
)

// Visibility is who may read a published article.
type Visibility string

const (
	// Internal needs kb.read_internal.
	Internal Visibility = "internal"
	// Requesters is every member of the department.
	Requesters Visibility = "requesters"
)

// Caller is the signed-in user and their permissions in one department.
type Caller struct {
	UserID       uuid.UUID
	DepartmentID uuid.UUID
	Perms        rbac.Set
}

// File is a file a revision uses.
type File struct {
	ID          uuid.UUID
	Filename    string
	ContentType string
	Size        int64
	SHA256      []byte // set by OpenFile only
	CreatedAt   time.Time
}

// Revision is one saved version of an article.
type Revision struct {
	ID         uuid.UUID
	Number     int64
	Title      string
	Body       string // empty in History
	AuthorID   uuid.UUID
	AuthorName string
	CreatedAt  time.Time
	Files      []File // empty in History
}

// Article is what the caller may see of an article.
type Article struct {
	ID           uuid.UUID
	Slug         string // empty until first published
	Visibility   Visibility
	CategoryID   uuid.NullUUID
	CategoryName string
	PublishedAt  *time.Time
	CreatedAt    time.Time
	// Published is the revision readers see; nil for a draft.
	Published *Revision
	// Latest and Archived are for editors: nil and false for readers.
	Latest   *Revision
	Archived bool
}

// DB is what the service needs from the store.
type DB interface {
	kbdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service is the knowledge base.
type Service struct {
	db     DB
	q      *kbdb.Queries
	store  attachments.Store
	now    func() time.Time
	outbox *outbox.Publisher
}

// NewService returns a Service; now may be nil.
func NewService(db DB, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: kbdb.New(db), now: now, outbox: outbox.NewPublisher(now)}
}

// SetStore enables files.
func (s *Service) SetStore(st attachments.Store) { s.store = st }

func (c Caller) editor() bool { return c.Perms.Has(rbac.KBWrite) }

// canRead reports whether a reader (not an editor) may see the article.
func (c Caller) canRead(a kbdb.GetArticleRow) bool {
	return a.CurrentRevisionID.Valid && a.ArchivedAt == nil &&
		(Visibility(a.Visibility) == Requesters || c.Perms.Has(rbac.KBReadInternal))
}

// article loads an article the caller may see.
func (s *Service) article(ctx context.Context, q *kbdb.Queries, c Caller, id uuid.UUID) (kbdb.GetArticleRow, error) {
	a, err := q.GetArticle(ctx, kbdb.GetArticleParams{ID: id, DepartmentID: c.DepartmentID})
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, fmt.Errorf("get article: %w", err)
	}
	if c.Perms.Empty() || (!c.editor() && !c.canRead(a)) {
		return a, ErrNotFound
	}
	return a, nil
}

// Get returns an article.
func (s *Service) Get(ctx context.Context, c Caller, id uuid.UUID) (Article, error) {
	a, err := s.article(ctx, s.q, c, id)
	if err != nil {
		return Article{}, err
	}
	out := Article{
		ID: a.ID, Visibility: Visibility(a.Visibility), CategoryID: a.CategoryID,
		PublishedAt: a.PublishedAt, CreatedAt: a.CreatedAt,
	}
	if a.Slug != nil {
		out.Slug = *a.Slug
	}
	if a.CategoryName != nil {
		out.CategoryName = *a.CategoryName
	}
	if a.CurrentRevisionID.Valid {
		r, err := s.q.GetRevisionByID(ctx, kbdb.GetRevisionByIDParams{
			ID: a.CurrentRevisionID.UUID, ArticleID: id, DepartmentID: c.DepartmentID,
		})
		if err != nil {
			return Article{}, fmt.Errorf("get published revision: %w", err)
		}
		if out.Published, err = s.withFiles(ctx, c, Revision{
			ID: r.ID, Number: r.Number, Title: r.Title, Body: r.BodyMd,
			AuthorID: r.AuthorID, AuthorName: r.AuthorName, CreatedAt: r.CreatedAt,
		}); err != nil {
			return Article{}, err
		}
	}
	if c.editor() {
		out.Archived = a.ArchivedAt != nil
		n, err := s.q.LatestRevisionNumber(ctx, kbdb.LatestRevisionNumberParams{ArticleID: id, DepartmentID: c.DepartmentID})
		if err != nil {
			return Article{}, fmt.Errorf("latest revision: %w", err)
		}
		if out.Latest, err = s.revision(ctx, c, id, n); err != nil {
			return Article{}, err
		}
	}
	return out, nil
}

func (s *Service) revision(ctx context.Context, c Caller, article uuid.UUID, number int64) (*Revision, error) {
	r, err := s.q.GetRevision(ctx, kbdb.GetRevisionParams{ArticleID: article, DepartmentID: c.DepartmentID, Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get revision: %w", err)
	}
	return s.withFiles(ctx, c, Revision{
		ID: r.ID, Number: r.Number, Title: r.Title, Body: r.BodyMd,
		AuthorID: r.AuthorID, AuthorName: r.AuthorName, CreatedAt: r.CreatedAt,
	})
}

func (s *Service) withFiles(ctx context.Context, c Caller, r Revision) (*Revision, error) {
	rows, err := s.q.ListRevisionFiles(ctx, kbdb.ListRevisionFilesParams{RevisionID: r.ID, DepartmentID: c.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	for _, f := range rows {
		r.Files = append(r.Files, File{ID: f.ID, Filename: f.Filename, ContentType: f.ContentType, Size: f.SizeBytes, CreatedAt: f.CreatedAt})
	}
	return &r, nil
}

// Revision returns one revision. History is for editors: an old revision
// may hold text that was taken out on purpose.
func (s *Service) Revision(ctx context.Context, c Caller, id uuid.UUID, number int64) (Revision, error) {
	if _, err := s.article(ctx, s.q, c, id); err != nil {
		return Revision{}, err
	}
	if !c.editor() {
		return Revision{}, ErrForbidden
	}
	r, err := s.revision(ctx, c, id, number)
	if err != nil {
		return Revision{}, err
	}
	return *r, nil
}

// History lists an article's revisions, newest first, without bodies.
func (s *Service) History(ctx context.Context, c Caller, id uuid.UUID) ([]Revision, error) {
	if _, err := s.article(ctx, s.q, c, id); err != nil {
		return nil, err
	}
	if !c.editor() {
		return nil, ErrForbidden
	}
	rows, err := s.q.ListRevisions(ctx, kbdb.ListRevisionsParams{ArticleID: id, DepartmentID: c.DepartmentID})
	if err != nil {
		return nil, fmt.Errorf("list revisions: %w", err)
	}
	out := make([]Revision, len(rows))
	for i, r := range rows {
		out[i] = Revision{ID: r.ID, Number: r.Number, Title: r.Title, AuthorID: r.AuthorID, AuthorName: r.AuthorName, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// Draft is the text of a new revision.
type Draft struct {
	Title string
	Body  string
	// Files are IDs of files already added to this article.
	Files []uuid.UUID
}

func (d *Draft) validate() error {
	d.Title = strings.TrimSpace(d.Title)
	f := validate.FieldErrors{}
	if !validate.NonBlank(d.Title, MaxTitleLen) {
		f.Add("title", "is required (at most 300 characters)")
	}
	if utf8.RuneCountInString(d.Body) > MaxBodyLen {
		f.Add("body", "is too long (at most 100000 characters)")
	}
	slices.SortFunc(d.Files, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	d.Files = slices.Compact(d.Files)
	return f.Err()
}

// NewArticle is what Create needs.
type NewArticle struct {
	Title      string
	Body       string
	Visibility Visibility // "" means internal
	CategoryID uuid.NullUUID
}

// Create starts an article as a draft.
func (s *Service) Create(ctx context.Context, c Caller, in NewArticle) (Article, error) {
	if !c.editor() {
		return Article{}, ErrForbidden
	}
	d := Draft{Title: in.Title, Body: in.Body}
	if err := d.validate(); err != nil {
		return Article{}, err
	}
	if in.Visibility == "" {
		in.Visibility = Internal
	}
	if in.Visibility != Internal && in.Visibility != Requesters {
		return Article{}, validate.FieldErrors{"visibility": "must be internal or requesters"}
	}
	id := uuid.Must(uuid.NewV7())
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := checkCategory(ctx, q, c, in.CategoryID); err != nil {
			return err
		}
		if err := q.InsertArticle(ctx, kbdb.InsertArticleParams{
			ID: id, DepartmentID: c.DepartmentID, Visibility: string(in.Visibility),
			CategoryID: in.CategoryID, CreatedBy: c.UserID,
		}); err != nil {
			return fmt.Errorf("insert article: %w", err)
		}
		return insertRevision(ctx, q, c, id, 1, d)
	})
	if err != nil {
		return Article{}, err
	}
	return s.Get(ctx, c, id)
}

// Save adds a revision. base is the number of the revision the editor
// started from; if there is a newer one, it's ErrConflict.
func (s *Service) Save(ctx context.Context, c Caller, id uuid.UUID, base int64, d Draft) (Article, error) {
	if err := d.validate(); err != nil {
		return Article{}, err
	}
	err := s.edit(ctx, c, id, rbac.KBWrite, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, latest int64) error {
		if a.ArchivedAt != nil {
			return ErrArchived
		}
		if base != latest {
			return ErrConflict
		}
		return insertRevision(ctx, q, c, id, latest+1, d)
	})
	if err != nil {
		return Article{}, err
	}
	return s.Get(ctx, c, id)
}

// Restore saves a copy of an old revision, text and files, as a new one.
func (s *Service) Restore(ctx context.Context, c Caller, id uuid.UUID, number int64) (Article, error) {
	old, err := s.Revision(ctx, c, id, number)
	if err != nil {
		return Article{}, err
	}
	d := Draft{Title: old.Title, Body: old.Body}
	for _, f := range old.Files {
		d.Files = append(d.Files, f.ID)
	}
	err = s.edit(ctx, c, id, rbac.KBWrite, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, latest int64) error {
		if a.ArchivedAt != nil {
			return ErrArchived
		}
		return insertRevision(ctx, q, c, id, latest+1, d)
	})
	if err != nil {
		return Article{}, err
	}
	return s.Get(ctx, c, id)
}

// Publish makes a revision the one readers see. number must be the latest,
// so nobody publishes text that changed after they read it. Publishing the
// revision readers already see does nothing.
func (s *Service) Publish(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, number int64) (Article, error) {
	err := s.edit(ctx, c, id, rbac.KBPublish, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, latest int64) error {
		if a.ArchivedAt != nil {
			return ErrArchived
		}
		if number != latest {
			return ErrConflict
		}
		r, err := q.GetRevision(ctx, kbdb.GetRevisionParams{ArticleID: id, DepartmentID: c.DepartmentID, Number: number})
		if err != nil {
			return fmt.Errorf("get revision: %w", err)
		}
		if a.CurrentRevisionID.Valid && a.CurrentRevisionID.UUID == r.ID {
			return nil
		}
		event := EventPublished
		if a.CurrentRevisionID.Valid {
			event = EventUpdated
		}
		now := s.now().UTC()
		if err := q.SetPublished(ctx, kbdb.SetPublishedParams{
			ID: id, DepartmentID: c.DepartmentID, CurrentRevisionID: uuid.NullUUID{UUID: r.ID, Valid: true},
			PublishedAt: &now, PublishedBy: uuid.NullUUID{UUID: c.UserID, Valid: true},
		}); err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		if a.Slug == nil {
			slug, err := freeSlug(ctx, q, c.DepartmentID, r.Title)
			if err != nil {
				return err
			}
			if err := q.SetSlug(ctx, kbdb.SetSlugParams{ID: id, DepartmentID: c.DepartmentID, Slug: &slug}); err != nil {
				return fmt.Errorf("set slug: %w", err)
			}
			a.Slug = &slug
		}
		if err := s.announce(ctx, tx, q, c, event, a, r.Title, number); err != nil {
			return err
		}
		return record(ctx, tx, c, actor, a, "kb.published", map[string]any{"revision": number, "visibility": a.Visibility})
	})
	if err != nil {
		return Article{}, err
	}
	return s.Get(ctx, c, id)
}

// Unpublish withdraws an article from readers, leaving it as a draft.
func (s *Service) Unpublish(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID) error {
	return s.edit(ctx, c, id, rbac.KBPublish, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, _ int64) error {
		if !a.CurrentRevisionID.Valid {
			return nil
		}
		if err := q.SetPublished(ctx, kbdb.SetPublishedParams{ID: id, DepartmentID: c.DepartmentID}); err != nil {
			return fmt.Errorf("unpublish: %w", err)
		}
		return record(ctx, tx, c, actor, a, "kb.unpublished", nil)
	})
}

// SetArchived hides an article from readers and stops edits, or undoes
// that. Restoring shows readers the published revision again, so both need
// kb.publish.
func (s *Service) SetArchived(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, archived bool) error {
	return s.edit(ctx, c, id, rbac.KBPublish, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, _ int64) error {
		if (a.ArchivedAt != nil) == archived {
			return nil
		}
		var at *time.Time
		action := "kb.unarchived"
		if archived {
			now := s.now().UTC()
			at, action = &now, "kb.archived"
		}
		if err := q.SetArchived(ctx, kbdb.SetArchivedParams{ID: id, DepartmentID: c.DepartmentID, ArchivedAt: at}); err != nil {
			return fmt.Errorf("archive: %w", err)
		}
		return record(ctx, tx, c, actor, a, action, nil)
	})
}

// SetMeta changes who an article is for and its category. These apply at
// once, so changing the visibility of a published article needs kb.publish.
// An empty visibility leaves it as it is, so that a category change from a
// stale page can't widen an article someone else has since narrowed.
func (s *Service) SetMeta(ctx context.Context, c Caller, actor audit.Actor, id uuid.UUID, v Visibility, category uuid.NullUUID) error {
	if v != "" && v != Internal && v != Requesters {
		return validate.FieldErrors{"visibility": "must be internal or requesters"}
	}
	return s.edit(ctx, c, id, rbac.KBWrite, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, _ int64) error {
		if a.ArchivedAt != nil {
			return ErrArchived
		}
		if v == "" {
			v = Visibility(a.Visibility)
		}
		changed := Visibility(a.Visibility) != v
		if changed && a.CurrentRevisionID.Valid && !c.Perms.Has(rbac.KBPublish) {
			return ErrForbidden
		}
		if category != a.CategoryID { // keeping an archived category is fine
			if err := checkCategory(ctx, q, c, category); err != nil {
				return err
			}
		}
		if err := q.SetArticleMeta(ctx, kbdb.SetArticleMetaParams{
			ID: id, DepartmentID: c.DepartmentID, Visibility: string(v), CategoryID: category,
		}); err != nil {
			return fmt.Errorf("update article: %w", err)
		}
		if !changed {
			return nil
		}
		if a.CurrentRevisionID.Valid {
			// The article has a new audience: tell it, or stop telling the
			// old one (an internal event).
			r, err := q.GetRevisionByID(ctx, kbdb.GetRevisionByIDParams{
				ID: a.CurrentRevisionID.UUID, ArticleID: id, DepartmentID: c.DepartmentID,
			})
			if err != nil {
				return fmt.Errorf("get published revision: %w", err)
			}
			now, err := q.GetArticle(ctx, kbdb.GetArticleParams{ID: id, DepartmentID: c.DepartmentID})
			if err != nil {
				return fmt.Errorf("get article: %w", err)
			}
			if err := s.announce(ctx, tx, q, c, EventUpdated, now, r.Title, r.Number); err != nil {
				return err
			}
		}
		return record(ctx, tx, c, actor, a, "kb.visibility_changed", map[string]any{"from": a.Visibility, "to": v})
	})
}

// edit runs fn in a write transaction on an article the caller may see and
// holds perm for.
func (s *Service) edit(ctx context.Context, c Caller, id uuid.UUID, perm rbac.Permission,
	fn func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, latest int64) error,
) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		a, err := s.article(ctx, q, c, id)
		if err != nil {
			return err
		}
		if !c.Perms.Has(perm) {
			return ErrForbidden
		}
		latest, err := q.LatestRevisionNumber(ctx, kbdb.LatestRevisionNumberParams{ArticleID: id, DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("latest revision: %w", err)
		}
		return fn(tx, q, a, latest)
	})
}

func record(ctx context.Context, tx *sql.Tx, c Caller, actor audit.Actor, a kbdb.GetArticleRow, action string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	details["department_id"] = c.DepartmentID
	if a.Slug != nil {
		details["slug"] = *a.Slug
	}
	return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: action, TargetType: "kb_article", TargetID: a.ID, Details: details})
}

func checkCategory(ctx context.Context, q *kbdb.Queries, c Caller, id uuid.NullUUID) error {
	if !id.Valid {
		return nil
	}
	ok, err := q.CategoryUsable(ctx, kbdb.CategoryUsableParams{ID: id.UUID, DepartmentID: c.DepartmentID})
	if err != nil {
		return fmt.Errorf("check category: %w", err)
	}
	if !ok {
		return validate.FieldErrors{"category_id": "isn't a category of this department"}
	}
	return nil
}

func insertRevision(ctx context.Context, q *kbdb.Queries, c Caller, article uuid.UUID, number int64, d Draft) error {
	id := uuid.Must(uuid.NewV7())
	if err := q.InsertRevision(ctx, kbdb.InsertRevisionParams{
		ID: id, DepartmentID: c.DepartmentID, ArticleID: article, Number: number,
		Title: d.Title, BodyMd: d.Body, AuthorID: c.UserID,
	}); err != nil {
		return fmt.Errorf("insert revision: %w", err)
	}
	for _, f := range d.Files {
		_, err := q.GetFile(ctx, kbdb.GetFileParams{ID: f, KbArticleID: nullID(article), DepartmentID: c.DepartmentID})
		if errors.Is(err, sql.ErrNoRows) {
			return validate.FieldErrors{"files": "has a file that isn't on this article"}
		}
		if err != nil {
			return fmt.Errorf("check file: %w", err)
		}
		if err := q.InsertRevisionFile(ctx, kbdb.InsertRevisionFileParams{
			RevisionID: id, AttachmentID: f, ArticleID: article, DepartmentID: c.DepartmentID,
		}); err != nil {
			return fmt.Errorf("insert revision file: %w", err)
		}
	}
	return nil
}

// AddFile stores a file on an article. Nobody but editors can open it
// until a published revision lists it.
func (s *Service) AddFile(ctx context.Context, c Caller, id uuid.UUID, name string, r io.Reader) (File, error) {
	if s.store == nil {
		return File{}, ErrNoStore
	}
	check := func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, _ int64) error {
		if a.ArchivedAt != nil {
			return ErrArchived
		}
		n, err := q.CountFiles(ctx, kbdb.CountFilesParams{KbArticleID: nullID(id), DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("count files: %w", err)
		}
		if n >= MaxFilesPerArticle {
			return validate.FieldErrors{"files": "an article can have at most 100"}
		}
		return nil
	}
	// Refuse before accepting any bytes; checked again with the insert.
	if err := s.edit(ctx, c, id, rbac.KBWrite, check); err != nil {
		return File{}, err
	}
	u, err := attachments.Save(s.store, name, r)
	if err != nil {
		return File{}, err
	}
	err = s.edit(ctx, c, id, rbac.KBWrite, func(tx *sql.Tx, q *kbdb.Queries, a kbdb.GetArticleRow, latest int64) error {
		if err := check(tx, q, a, latest); err != nil {
			return err
		}
		return q.InsertFile(ctx, kbdb.InsertFileParams{
			ID: u.ID, DepartmentID: c.DepartmentID, KbArticleID: nullID(id), UploaderID: c.UserID,
			Filename: u.Filename, ContentType: u.ContentType, SizeBytes: u.Size, Sha256: u.SHA256,
		})
	})
	if err != nil {
		if derr := s.store.Delete(u.ID); derr != nil {
			err = errors.Join(err, derr)
		}
		return File{}, err
	}
	return File{ID: u.ID, Filename: u.Filename, ContentType: u.ContentType, Size: u.Size}, nil
}

// OpenFile returns a file and its content. Editors may open any file of
// the article; readers only those the published revision lists. The caller
// closes the reader.
func (s *Service) OpenFile(ctx context.Context, c Caller, article, file uuid.UUID) (File, io.ReadSeekCloser, error) {
	if s.store == nil {
		return File{}, nil, ErrNotFound
	}
	a, err := s.article(ctx, s.q, c, article)
	if err != nil {
		return File{}, nil, err
	}
	var r kbdb.GetFileRow
	if c.editor() {
		r, err = s.q.GetFile(ctx, kbdb.GetFileParams{ID: file, KbArticleID: nullID(article), DepartmentID: c.DepartmentID})
	} else {
		var p kbdb.GetRevisionFileRow
		p, err = s.q.GetRevisionFile(ctx, kbdb.GetRevisionFileParams{
			RevisionID: a.CurrentRevisionID.UUID, ID: file, ArticleID: article, DepartmentID: c.DepartmentID,
		})
		r = kbdb.GetFileRow(p)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return File{}, nil, ErrNotFound
	}
	if err != nil {
		return File{}, nil, fmt.Errorf("get file: %w", err)
	}
	f, err := s.store.Open(file)
	if err != nil {
		return File{}, nil, fmt.Errorf("open file %s: %w", file, err)
	}
	return File{ID: r.ID, Filename: r.Filename, ContentType: r.ContentType, Size: r.SizeBytes, SHA256: r.Sha256, CreatedAt: r.CreatedAt}, f, nil
}

func nullID(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }

// slugify turns a title into the readable part of a link.
func slugify(title string) string {
	var b strings.Builder
	n, dash := 0, false
	for _, r := range strings.ToLower(title) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			dash = n > 0
			continue
		}
		if n >= maxSlugLen {
			break
		}
		if dash {
			b.WriteByte('-')
			n, dash = n+1, false
		}
		b.WriteRune(r)
		n++
	}
	if b.Len() == 0 {
		return "article"
	}
	return b.String()
}

// freeSlug returns an unused slug for title.
func freeSlug(ctx context.Context, q *kbdb.Queries, department uuid.UUID, title string) (string, error) {
	base := slugify(title)
	slug := base
	for i := 2; ; i++ {
		taken, err := q.SlugTaken(ctx, kbdb.SlugTakenParams{DepartmentID: department, Slug: &slug})
		if err != nil {
			return "", fmt.Errorf("check slug: %w", err)
		}
		// /kb/new is the editor's address.
		if !taken && slug != "new" {
			return slug, nil
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
}
