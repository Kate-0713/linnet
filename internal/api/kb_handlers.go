// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/kb"
	"github.com/kate-0713/linnet/internal/markdown"
	"github.com/kate-0713/linnet/internal/validate"
)

const (
	// maxArticleBody fits the longest article (100 000 characters) however
	// its JSON is escaped.
	maxArticleBody = 1 << 20
	maxSearchLen   = 500
)

type kbHandlers struct {
	svc *kb.Service
	log *slog.Logger
}

type articleFileJSON struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

type authorJSON struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type revisionBriefJSON struct {
	Number    int64      `json:"number"`
	Title     string     `json:"title"`
	Author    authorJSON `json:"author"`
	CreatedAt time.Time  `json:"created_at"`
}

type revisionJSON struct {
	Number    int64             `json:"number"`
	Title     string            `json:"title"`
	BodyMD    string            `json:"body_md"`
	BodyHTML  string            `json:"body_html"`
	Files     []articleFileJSON `json:"files"`
	Author    authorJSON        `json:"author"`
	CreatedAt time.Time         `json:"created_at"`
}

type articleSummaryJSON struct {
	ID           string     `json:"id"`
	Slug         string     `json:"slug,omitempty" doc:"set when first published"`
	Title        string     `json:"title"`
	Visibility   string     `json:"visibility" enum:"internal,requesters"`
	CategoryID   *string    `json:"category_id"`
	CategoryName string     `json:"category_name,omitempty"`
	PublishedAt  *time.Time `json:"published_at"`
	Draft        bool       `json:"draft,omitempty" doc:"kb.write: never published, or changed since"`
	Archived     bool       `json:"archived,omitempty"`
}

type articleJSON struct {
	ID           string        `json:"id"`
	Slug         string        `json:"slug,omitempty" doc:"set when first published"`
	Visibility   string        `json:"visibility" enum:"internal,requesters"`
	CategoryID   *string       `json:"category_id"`
	CategoryName string        `json:"category_name,omitempty"`
	PublishedAt  *time.Time    `json:"published_at"`
	CreatedAt    time.Time     `json:"created_at"`
	Published    *revisionJSON `json:"published" doc:"what readers see; null for a draft"`
	Latest       *revisionJSON `json:"latest,omitempty" doc:"kb.write only"`
	Archived     bool          `json:"archived,omitempty"`
}

func optionalID(id uuid.NullUUID) *string {
	if !id.Valid {
		return nil
	}
	s := id.UUID.String()
	return &s
}

func toArticleFileJSON(f kb.File) articleFileJSON {
	return articleFileJSON{ID: f.ID.String(), Filename: f.Filename, ContentType: f.ContentType, Size: f.Size}
}

func toRevisionJSON(r kb.Revision) revisionJSON {
	files := make([]articleFileJSON, len(r.Files))
	for i, f := range r.Files {
		files[i] = toArticleFileJSON(f)
	}
	return revisionJSON{
		Number: r.Number, Title: r.Title, BodyMD: r.Body, BodyHTML: markdown.ToHTML(r.Body), Files: files,
		Author: authorJSON{ID: r.AuthorID.String(), DisplayName: r.AuthorName}, CreatedAt: r.CreatedAt.UTC(),
	}
}

func toArticleJSON(a kb.Article) articleJSON {
	out := articleJSON{
		ID: a.ID.String(), Slug: a.Slug, Visibility: string(a.Visibility), CategoryID: optionalID(a.CategoryID),
		CategoryName: a.CategoryName, PublishedAt: utc(a.PublishedAt), CreatedAt: a.CreatedAt.UTC(), Archived: a.Archived,
	}
	if a.Published != nil {
		r := toRevisionJSON(*a.Published)
		out.Published = &r
	}
	if a.Latest != nil {
		r := toRevisionJSON(*a.Latest)
		out.Latest = &r
	}
	return out
}

func kbCaller(r *http.Request) kb.Caller {
	sc, _ := ScopeFrom(r.Context())
	return kb.Caller{UserID: sc.UserID, DepartmentID: sc.DepartmentID, Perms: sc.Perms}
}

func (h *kbHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, kb.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, kb.ErrForbidden):
		writeProblem(w, http.StatusForbidden, "")
	case errors.Is(err, kb.ErrConflict):
		writeProblem(w, http.StatusConflict, "the article has a newer revision; reload it and try again")
	case errors.Is(err, kb.ErrArchived):
		writeProblem(w, http.StatusConflict, "the article is archived")
	case errors.Is(err, kb.ErrTicketClosed):
		writeProblem(w, http.StatusConflict, "the ticket is closed")
	case errors.Is(err, kb.ErrNoStore):
		writeProblem(w, http.StatusServiceUnavailable, "attachments are not available")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// pathID parses a UUID path value; a bad one is just not found.
func pathID(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "")
		return uuid.Nil, false
	}
	return id, true
}

func pathRevision(w http.ResponseWriter, r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || n < 1 {
		writeProblem(w, http.StatusNotFound, "")
		return 0, false
	}
	return n, true
}

// GET /api/v1/departments/{dept}/kb/articles
func (h *kbHandlers) list(w http.ResponseWriter, r *http.Request) {
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	f := kb.Filter{Text: query.Get("q"), Archived: query.Get("archived") == "true", Page: p}
	if len(f.Text) > maxSearchLen {
		writeProblem(w, http.StatusBadRequest, "q is too long")
		return
	}
	if v := query.Get("category"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			writeProblem(w, http.StatusBadRequest, "category must be a category ID")
			return
		}
		f.Category = &id
	}
	items, next, err := h.svc.List(r.Context(), kbCaller(r), f)
	if err != nil {
		if !badCursor(w, err) {
			h.writeError(w, err, "list articles")
		}
		return
	}
	out := make([]articleSummaryJSON, len(items))
	for i, a := range items {
		out[i] = articleSummaryJSON{
			ID: a.ID.String(), Slug: a.Slug, Title: a.Title, Visibility: string(a.Visibility),
			CategoryID: optionalID(a.CategoryID), CategoryName: a.CategoryName, PublishedAt: utc(a.PublishedAt),
			Draft: a.Draft, Archived: a.Archived,
		}
	}
	writePage(w, out, next)
}

type createArticleRequest struct {
	Title      string     `json:"title"`
	BodyMD     string     `json:"body_md,omitempty" doc:"Markdown"`
	Visibility string     `json:"visibility,omitempty" enum:"internal,requesters" doc:"default internal"`
	CategoryID *uuid.UUID `json:"category_id"`
}

func nullable(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}

// POST /api/v1/departments/{dept}/kb/articles
func (h *kbHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in createArticleRequest
	if decodeJSONUpTo(w, r, &in, maxArticleBody) != nil {
		return
	}
	a, err := h.svc.Create(r.Context(), kbCaller(r), kb.NewArticle{
		Title: in.Title, Body: in.BodyMD, Visibility: kb.Visibility(in.Visibility), CategoryID: nullable(in.CategoryID),
	})
	if err != nil {
		h.writeError(w, err, "create article")
		return
	}
	writeJSON(w, http.StatusCreated, toArticleJSON(a))
}

// article answers with the article as the caller now sees it.
func (h *kbHandlers) article(w http.ResponseWriter, r *http.Request, status int, a kb.Article, err error, op string) {
	if err != nil {
		h.writeError(w, err, op)
		return
	}
	writeJSON(w, status, toArticleJSON(a))
}

// GET /api/v1/departments/{dept}/kb/articles/{id}
func (h *kbHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	a, err := h.svc.Get(r.Context(), kbCaller(r), id)
	h.article(w, r, http.StatusOK, a, err, "get article")
}

type updateArticleRequest struct {
	Visibility string     `json:"visibility,omitempty" enum:"internal,requesters" doc:"omit to leave unchanged"`
	CategoryID *uuid.UUID `json:"category_id" doc:"null for none"`
}

// PATCH /api/v1/departments/{dept}/kb/articles/{id}
func (h *kbHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in updateArticleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	c := kbCaller(r)
	if err := h.svc.SetMeta(r.Context(), c, actorFrom(r), id, kb.Visibility(in.Visibility), nullable(in.CategoryID)); err != nil {
		h.writeError(w, err, "update article")
		return
	}
	a, err := h.svc.Get(r.Context(), c, id)
	h.article(w, r, http.StatusOK, a, err, "get article")
}

// GET /api/v1/departments/{dept}/kb/articles/{id}/revisions
func (h *kbHandlers) history(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	revs, err := h.svc.History(r.Context(), kbCaller(r), id)
	if err != nil {
		h.writeError(w, err, "article history")
		return
	}
	out := make([]revisionBriefJSON, len(revs))
	for i, v := range revs {
		out[i] = revisionBriefJSON{
			Number: v.Number, Title: v.Title, CreatedAt: v.CreatedAt.UTC(),
			Author: authorJSON{ID: v.AuthorID.String(), DisplayName: v.AuthorName},
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// GET /api/v1/departments/{dept}/kb/articles/{id}/revisions/{revision}
func (h *kbHandlers) revision(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	n, ok := pathRevision(w, r)
	if !ok {
		return
	}
	v, err := h.svc.Revision(r.Context(), kbCaller(r), id, n)
	if err != nil {
		h.writeError(w, err, "get revision")
		return
	}
	writeJSON(w, http.StatusOK, toRevisionJSON(v))
}

type saveRevisionRequest struct {
	BaseRevision int64       `json:"base_revision" doc:"the revision number you edited"`
	Title        string      `json:"title"`
	BodyMD       string      `json:"body_md" doc:"Markdown"`
	FileIDs      []uuid.UUID `json:"file_ids" doc:"the files this revision uses"`
}

// POST /api/v1/departments/{dept}/kb/articles/{id}/revisions
func (h *kbHandlers) save(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in saveRevisionRequest
	if decodeJSONUpTo(w, r, &in, maxArticleBody) != nil {
		return
	}
	a, err := h.svc.Save(r.Context(), kbCaller(r), id, in.BaseRevision, kb.Draft{Title: in.Title, Body: in.BodyMD, Files: in.FileIDs})
	h.article(w, r, http.StatusCreated, a, err, "save article")
}

// POST /api/v1/departments/{dept}/kb/articles/{id}/revisions/{revision}/restore
func (h *kbHandlers) restoreRevision(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	n, ok := pathRevision(w, r)
	if !ok {
		return
	}
	a, err := h.svc.Restore(r.Context(), kbCaller(r), id, n)
	h.article(w, r, http.StatusCreated, a, err, "restore revision")
}

type publishRequest struct {
	Revision int64 `json:"revision" doc:"the newest revision number, as you read it"`
}

// POST /api/v1/departments/{dept}/kb/articles/{id}/publish
func (h *kbHandlers) publish(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in publishRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	a, err := h.svc.Publish(r.Context(), kbCaller(r), actorFrom(r), id, in.Revision)
	h.article(w, r, http.StatusOK, a, err, "publish article")
}

// POST /api/v1/departments/{dept}/kb/articles/{id}/unpublish
func (h *kbHandlers) unpublish(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.Unpublish(r.Context(), kbCaller(r), actorFrom(r), id); err != nil {
		h.writeError(w, err, "unpublish article")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/departments/{dept}/kb/articles/{id}/archive and /restore
func (h *kbHandlers) setArchived(archived bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "id")
		if !ok {
			return
		}
		if err := h.svc.SetArchived(r.Context(), kbCaller(r), actorFrom(r), id, archived); err != nil {
			h.writeError(w, err, "archive article")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// POST /api/v1/departments/{dept}/kb/articles/{id}/files
//
//	Content-Type: multipart/form-data, one part "file" with a filename
func (h *kbHandlers) addFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	// Authenticated and CSRF-checked by now, as for ticket uploads.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(transferDeadline))
	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxFileSize+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "send the file as multipart/form-data")
		return
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() == "" {
		writeProblem(w, http.StatusBadRequest, `send one part named "file", with a filename`)
		return
	}
	f, err := h.svc.AddFile(r.Context(), kbCaller(r), id, part.FileName(), part)
	if err != nil {
		h.writeUploadError(w, attachments.CleanFilename(part.FileName()), err)
		return
	}
	writeJSON(w, http.StatusCreated, toArticleFileJSON(f))
}

func (h *kbHandlers) writeUploadError(w http.ResponseWriter, name string, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr), errors.Is(err, attachments.ErrTooLarge),
		errors.Is(err, attachments.ErrTypeNotAllowed), errors.Is(err, attachments.ErrContentMismatch):
		writeRejectedFile(w, name, err)
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, multipart.ErrMessageTooLarge):
		writeProblem(w, http.StatusBadRequest, "the upload could not be read")
	default:
		h.writeError(w, err, "add file")
	}
}

// GET /api/v1/departments/{dept}/kb/articles/{id}/files/{file}
//
// Always a download, as for ticket attachments.
func (h *kbHandlers) file(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	fileID, ok := pathID(w, r, "file")
	if !ok {
		return
	}
	f, content, err := h.svc.OpenFile(r.Context(), kbCaller(r), id, fileID)
	if err != nil {
		h.writeError(w, err, "open file")
		return
	}
	defer content.Close()
	serveDownload(w, r, f.Filename, f.ContentType, hex.EncodeToString(f.SHA256), f.CreatedAt, content)
}
