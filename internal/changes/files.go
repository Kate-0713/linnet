// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/changes/changesdb"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/validate"
)

// MaxFilesPerChange bounds the files on one change.
const MaxFilesPerChange = 20

// A standard change's plan is its template's; anything added wasn't approved.
var errStandardFiles = validate.FieldErrors{"files": "a standard change's plan comes from its template"}

// ErrNoStore means no file store is configured.
var ErrNoStore = errors.New("changes: files are not configured")

// File is a file supporting a change's plan.
type File struct {
	ID          uuid.UUID
	Filename    string
	ContentType string
	Size        int64
	SHA256      []byte // set by OpenFile only
	CreatedAt   time.Time
}

// SetStore enables files.
func (s *Service) SetStore(st attachments.Store) { s.store = st }

// AddFile attaches a file. Files are part of what gets approved, so this
// follows the rules for editing the plan.
func (s *Service) AddFile(ctx context.Context, c Caller, number int64, name string, r io.Reader) (File, error) {
	if s.store == nil {
		return File{}, ErrNoStore
	}
	check := func(ctx context.Context, q *changesdb.Queries, x *changesdb.Change) error {
		if Type(x.Type) == Standard {
			return errStandardFiles
		}
		if !editable(Type(x.Type), Status(x.Status)) {
			return ErrLocked
		}
		have, err := q.ListFiles(ctx, changesdb.ListFilesParams{ChangeID: nullID(x.ID), DepartmentID: c.DepartmentID})
		if err != nil {
			return fmt.Errorf("list files: %w", err)
		}
		if len(have) >= MaxFilesPerChange {
			return validate.FieldErrors{"files": "a change can have at most 20"}
		}
		return nil
	}
	// Refuse before accepting any bytes; checked again with the insert.
	if _, err := s.mutate(ctx, c, number, nil, func(_ *sql.Tx, q *changesdb.Queries, _ changesdb.GetChangeRow, x *changesdb.Change) (bool, error) {
		return false, check(ctx, q, x)
	}); err != nil {
		return File{}, err
	}
	u, err := attachments.Save(s.store, name, r)
	if err != nil {
		return File{}, err
	}
	_, err = s.mutate(ctx, c, number, nil, func(tx *sql.Tx, q *changesdb.Queries, _ changesdb.GetChangeRow, x *changesdb.Change) (bool, error) {
		if err := check(ctx, q, x); err != nil {
			return false, err
		}
		if err := q.InsertFile(ctx, changesdb.InsertFileParams{
			ID: u.ID, DepartmentID: c.DepartmentID, ChangeID: nullID(x.ID), UploaderID: c.UserID,
			Filename: u.Filename, ContentType: u.ContentType, SizeBytes: u.Size, Sha256: u.SHA256,
		}); err != nil {
			return false, fmt.Errorf("insert file: %w", err)
		}
		before, after := map[string]any{}, map[string]any{"file_id": u.ID, "filename": u.Filename}
		again, err := planChanged(ctx, q, x, before, after)
		if err != nil {
			return false, err
		}
		if again {
			if err := s.ask(ctx, tx, q, c, *x, nil); err != nil {
				return false, err
			}
		}
		return true, event(ctx, q, c, x.ID, "file_added", before, after)
	})
	if err != nil {
		return File{}, errors.Join(err, s.store.Delete(u.ID))
	}
	return File{ID: u.ID, Filename: u.Filename, ContentType: u.ContentType, Size: u.Size}, nil
}

// RemoveFile takes a file off a change and deletes it.
func (s *Service) RemoveFile(ctx context.Context, c Caller, number int64, file uuid.UUID) error {
	if s.store == nil {
		return ErrNoStore
	}
	_, err := s.mutate(ctx, c, number, nil, func(tx *sql.Tx, q *changesdb.Queries, _ changesdb.GetChangeRow, x *changesdb.Change) (bool, error) {
		if Type(x.Type) == Standard {
			return false, errStandardFiles
		}
		if !removable(Status(x.Status)) {
			return false, ErrLocked
		}
		f, err := q.GetFile(ctx, changesdb.GetFileParams{ID: file, ChangeID: nullID(x.ID), DepartmentID: c.DepartmentID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrNotFound
		}
		if err != nil {
			return false, fmt.Errorf("get file: %w", err)
		}
		if _, err := q.DeleteFile(ctx, changesdb.DeleteFileParams{ID: file, ChangeID: nullID(x.ID), DepartmentID: c.DepartmentID}); err != nil {
			return false, fmt.Errorf("delete file: %w", err)
		}
		before, after := map[string]any{"file_id": file, "filename": f.Filename}, map[string]any{}
		again, err := planChanged(ctx, q, x, before, after)
		if err != nil {
			return false, err
		}
		if again {
			if err := s.ask(ctx, tx, q, c, *x, nil); err != nil {
				return false, err
			}
		}
		return true, event(ctx, q, c, x.ID, "file_removed", before, after)
	})
	if err != nil {
		return err
	}
	// The row is gone, so nobody can reach the file. If removing the bytes
	// fails, the orphan purge takes them later.
	_ = s.store.Delete(file)
	return nil
}

// OpenFile returns a file and its content, for anyone with change.read.
// The caller closes the reader.
func (s *Service) OpenFile(ctx context.Context, c Caller, number int64, file uuid.UUID) (File, io.ReadSeekCloser, error) {
	if s.store == nil || !c.Perms.Has(rbac.ChangeRead) {
		return File{}, nil, ErrNotFound
	}
	r, err := get(ctx, s.q, c, number)
	if err != nil {
		return File{}, nil, err
	}
	f, err := s.q.GetFile(ctx, changesdb.GetFileParams{ID: file, ChangeID: nullID(r.Change.ID), DepartmentID: c.DepartmentID})
	if errors.Is(err, sql.ErrNoRows) {
		return File{}, nil, ErrNotFound
	}
	if err != nil {
		return File{}, nil, fmt.Errorf("get file: %w", err)
	}
	content, err := s.store.Open(file)
	if err != nil {
		return File{}, nil, fmt.Errorf("open file %s: %w", file, err)
	}
	return File{ID: f.ID, Filename: f.Filename, ContentType: f.ContentType, Size: f.SizeBytes, SHA256: f.Sha256, CreatedAt: f.CreatedAt}, content, nil
}

func nullID(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }
