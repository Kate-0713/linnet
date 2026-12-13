// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

const (
	// maxMultipartBody bounds a whole message upload: every file at the
	// limit, plus room for the message part and multipart framing.
	maxMultipartBody = attachments.MaxFilesPerMessage*attachments.MaxFileSize + 1<<20
	// transferDeadline replaces the server's short read/write timeouts for
	// authenticated uploads and downloads of large files.
	transferDeadline = 15 * time.Minute
)

type attachmentJSON struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

func toAttachmentsJSON(as []tickets.Attachment) []attachmentJSON {
	out := make([]attachmentJSON, len(as))
	for i, a := range as {
		out[i] = attachmentJSON{ID: a.ID.String(), Filename: a.Filename, ContentType: a.ContentType, Size: a.Size}
	}
	return out
}

type messageRequest struct {
	Body       string  `json:"body_md" doc:"Markdown"`
	Visibility string  `json:"visibility,omitempty" enum:"public,internal" doc:"default public; internal needs ticket.note"`
	Status     *string `json:"status" enum:"new,open,waiting_requester,waiting_third_party,resolved,closed" doc:"change the status with a reply; needs ticket.update"`
}

func (in messageRequest) input() tickets.MessageInput {
	mi := tickets.MessageInput{Body: in.Body, Visibility: tickets.Visibility(in.Visibility)}
	if in.Status != nil {
		s := tickets.Status(*in.Status)
		mi.SetStatus = &s
	}
	return mi
}

// readMultipartMessage handles a message with files:
//
//	Content-Type: multipart/form-data
//	part "message": the same JSON object as the JSON form; must come first
//	parts "files":  one per file, up to the per-message limit
//
// The message part is checked (permissions, ticket open) before any file
// is accepted. Each file is checked by name and content and stored as it
// streams in. On any failure, files stored so far are deleted. The
// returned input owns its uploads (AddMessage discards them on failure).
func (h *ticketsHandlers) readMultipartMessage(w http.ResponseWriter, r *http.Request, number int64) (tickets.MessageInput, bool) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "malformed multipart body")
		return tickets.MessageInput{}, false
	}
	first, err := mr.NextPart()
	if err != nil || first.FormName() != "message" || first.FileName() != "" {
		writeProblem(w, http.StatusBadRequest, `the first part must be "message", holding the message JSON`)
		return tickets.MessageInput{}, false
	}
	var req messageRequest
	dec := json.NewDecoder(io.LimitReader(first, maxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeProblem(w, http.StatusBadRequest, `the "message" part is not valid message JSON`)
		return tickets.MessageInput{}, false
	}
	in := req.input()
	if err := h.svc.CheckMessage(r.Context(), caller(r), number, in); err != nil {
		h.writeError(w, err, "check message")
		return tickets.MessageInput{}, false
	}

	fail := func(err error) (tickets.MessageInput, bool) {
		h.svc.DiscardUploads(in.Uploads)
		h.writeUploadError(w, err)
		return tickets.MessageInput{}, false
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return in, true
		}
		if err != nil {
			return fail(err)
		}
		if part.FormName() != "files" || part.FileName() == "" {
			return fail(errBadPart)
		}
		if len(in.Uploads) == attachments.MaxFilesPerMessage {
			return fail(errTooManyFiles)
		}
		// The client's Content-Type for the part is ignored: the type comes
		// from the allowlist after the content is checked.
		up, err := h.svc.StoreUpload(part.FileName(), part)
		if err != nil {
			return fail(&fileError{name: attachments.CleanFilename(part.FileName()), err: err})
		}
		in.Uploads = append(in.Uploads, up)
	}
}

// fileError names the file an upload error is about.
type fileError struct {
	name string
	err  error
}

func (e *fileError) Error() string { return e.name + ": " + e.err.Error() }
func (e *fileError) Unwrap() error { return e.err }

var (
	errBadPart      = errors.New(`file parts must be named "files" and carry a filename`)
	errTooManyFiles = fmt.Errorf("at most %d files per message", attachments.MaxFilesPerMessage)
)

func (h *ticketsHandlers) writeUploadError(w http.ResponseWriter, err error) {
	var (
		maxErr *http.MaxBytesError
		fe     *fileError
	)
	name := "a file"
	if errors.As(err, &fe) {
		name = fe.name
	}
	switch {
	case errors.As(err, &maxErr), errors.Is(err, attachments.ErrTooLarge),
		errors.Is(err, attachments.ErrTypeNotAllowed), errors.Is(err, attachments.ErrContentMismatch):
		writeRejectedFile(w, name, err)
	case errors.Is(err, errTooManyFiles):
		writeValidation(w, validate.FieldErrors{"files": err.Error()})
	case errors.Is(err, errBadPart), errors.Is(err, multipart.ErrMessageTooLarge):
		writeProblem(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, tickets.ErrNoStore):
		writeProblem(w, http.StatusServiceUnavailable, "attachments are not available")
	default:
		// Mostly a client that went away or sent broken framing.
		h.log.Warn("upload", "err", err)
		writeProblem(w, http.StatusBadRequest, "the upload could not be read")
	}
}

// writeRejectedFile says why a file was refused: too large, a type that
// isn't allowed, or content that doesn't match its name.
func writeRejectedFile(w http.ResponseWriter, name string, err error) {
	switch {
	case errors.Is(err, attachments.ErrTypeNotAllowed):
		exts := attachments.AllowedExtensions()
		slices.Sort(exts)
		writeValidation(w, validate.FieldErrors{"files": name + ": this file type isn't allowed (allowed: " + strings.Join(exts, " ") + ")"})
	case errors.Is(err, attachments.ErrContentMismatch):
		writeValidation(w, validate.FieldErrors{"files": name + ": the file's content doesn't match its extension"})
	default:
		writeProblem(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("%s is too large: files may be at most %d MiB each", name, attachments.MaxFileSize>>20))
	}
}

// GET /api/v1/departments/{dept}/tickets/{number}/attachments/{id}
func (h *ticketsHandlers) attachment(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "")
		return
	}
	a, f, err := h.svc.OpenAttachment(r.Context(), caller(r), n, id)
	if err != nil {
		h.writeError(w, err, "open attachment")
		return
	}
	defer f.Close()
	serveDownload(w, r, a.Filename, a.ContentType, hex.EncodeToString(a.SHA256), a.CreatedAt, f)
}

// serveDownload sends a stored file, always as a download and never
// rendered: Content-Disposition attachment, nosniff, and a sandboxing CSP
// in case a browser renders it anyway. The type served is the stored
// canonical one, not what the uploader sent.
func serveDownload(w http.ResponseWriter, r *http.Request, name, contentType, sum string, created time.Time, content io.ReadSeeker) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(transferDeadline))

	hd := w.Header()
	hd.Set("Content-Type", contentType)
	hd.Set("Content-Disposition", contentDisposition(name))
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	hd.Set("Cross-Origin-Resource-Policy", "same-origin")
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("ETag", `"`+sum+`"`)
	http.ServeContent(w, r, "", created, content)
}

// contentDisposition builds an attachment header. Non-ASCII names use the
// RFC 2231 filename* form, with a plain ASCII fallback for old clients.
func contentDisposition(name string) string {
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		ascii := strings.Map(func(r rune) rune {
			if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
				return '_'
			}
			return r
		}, name)
		if strings.Contains(v, "filename*=") {
			return fmt.Sprintf(`attachment; filename="%s"; %s`, ascii, strings.TrimPrefix(v, "attachment; "))
		}
		return v
	}
	return "attachment"
}
