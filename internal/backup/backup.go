// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package backup writes and restores Linnet's state as one archive: a
// gzipped tar of a manifest, a consistent database snapshot (VACUUM INTO)
// and the attachment files the snapshot refers to.
//
// A backup can be taken while Linnet runs; a restore can't, and takes the
// data directory's instance lock to make sure. The archive holds password
// hashes and secrets encrypted with LINNET_SECRET_KEY, so it is written
// with mode 0600 and must be kept like the key itself; restoring it needs
// the same key.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/store"
)

// Format is the archive layout version written in the manifest.
const Format = 1

// Archive entry names.
const (
	manifestName    = "manifest.json"
	databaseName    = "linnet.db"
	attachmentsName = "attachments"
)

// Manifest describes an archive. It is the archive's last entry.
type Manifest struct {
	Format        int       `json:"format"`
	LinnetVersion string    `json:"linnet_version"`
	SchemaVersion int64     `json:"schema_version"`
	CreatedAt     time.Time `json:"created_at"`
	Attachments   int       `json:"attachments"`
	// AttachmentStore is "s3" when attachments live in a bucket (ADR 31):
	// then the archive holds the database only, and the bucket keeps the
	// files (with its own versioning or replication).
	AttachmentStore string `json:"attachment_store,omitempty"`
}

// Result reports what a backup or restore did.
type Result struct {
	Manifest
	// Missing counts attachments the database refers to whose files weren't
	// found. Zero unless files were deleted by hand.
	Missing int
	// SetAside is where restore moved the data it replaced, if any.
	SetAside []string
}

// Create writes an archive of the data directory to w. version is the
// running binary's version, recorded in the manifest.
func Create(ctx context.Context, dataDir, version string, w io.Writer) (Result, error) {
	// The snapshot goes in a private directory beside the database: the
	// same disk, so there's room, and not world-readable.
	work, err := os.MkdirTemp(dataDir, ".backup-")
	if err != nil {
		return Result{}, fmt.Errorf("backup work directory: %w", err)
	}
	defer os.RemoveAll(work)
	snap := filepath.Join(work, databaseName)
	if err := store.Snapshot(ctx, dataDir, snap); err != nil {
		return Result{}, err
	}
	schema, err := store.CheckFile(ctx, snap)
	if err != nil {
		return Result{}, fmt.Errorf("check snapshot: %w", err)
	}
	inBucket, err := attachmentsInBucket(ctx, snap)
	if err != nil {
		return Result{}, err
	}
	// Only the files the snapshot refers to. Files are written before
	// their rows commit, so taking the snapshot first means every one of
	// them was on disk when it was taken.
	ids, err := attachmentIDs(ctx, snap)
	if err != nil {
		return Result{}, err
	}
	if inBucket {
		ids = nil
	}

	res := Result{Manifest: Manifest{
		Format: Format, LinnetVersion: version, SchemaVersion: schema,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}}
	if inBucket {
		res.AttachmentStore = "s3"
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	if err := writeFile(tw, databaseName, snap); err != nil {
		return Result{}, err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		err := writeFile(tw, attachmentEntry(id), attachmentPath(dataDir, id))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Deleted by hand, or deleted in Linnet since the snapshot.
			res.Missing++
		case err != nil:
			return Result{}, err
		default:
			res.Attachments++
		}
	}
	// The manifest goes last, so its count is what the archive holds.
	manifest, err := json.MarshalIndent(res.Manifest, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := writeBytes(tw, manifestName, manifest, res.CreatedAt); err != nil {
		return Result{}, err
	}
	if err := tw.Close(); err != nil {
		return Result{}, fmt.Errorf("write archive: %w", err)
	}
	if err := gz.Close(); err != nil {
		return Result{}, fmt.Errorf("write archive: %w", err)
	}
	return res, nil
}

// attachmentsInBucket reports whether the snapshot keeps its attachments
// in a bucket. Schemas from before ADR 31 have no such table: on disk.
func attachmentsInBucket(ctx context.Context, db string) (bool, error) {
	var backend string
	err := store.QueryFile(ctx, db, func(d *sql.DB) error {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'attachment_storage'`).Scan(&n); err != nil || n == 0 {
			return err
		}
		return d.QueryRowContext(ctx, `SELECT backend FROM attachment_storage WHERE id = 1`).Scan(&backend)
	})
	if err != nil {
		return false, fmt.Errorf("attachment storage: %w", err)
	}
	return backend == "s3", nil
}

func attachmentIDs(ctx context.Context, db string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := store.QueryFile(ctx, db, func(d *sql.DB) error {
		rows, err := d.QueryContext(ctx, `SELECT id FROM attachments ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("list attachments: %w", err)
	}
	return ids, nil
}

// attachmentPath and attachmentEntry follow the attachments store's layout,
// <k[0:2]>/<k[2:4]>/<key>.
func attachmentPath(dataDir string, id uuid.UUID) string {
	k := id.String()
	return filepath.Join(dataDir, attachmentsName, k[0:2], k[2:4], k)
}

func attachmentEntry(id uuid.UUID) string {
	k := id.String()
	return path.Join(attachmentsName, k[0:2], k[2:4], k)
}

func writeBytes(tw *tar.Writer, name string, b []byte, mod time.Time) error {
	hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(b)), ModTime: mod, Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write archive: %w", err)
	}
	if _, err := tw.Write(b); err != nil {
		return fmt.Errorf("write archive: %w", err)
	}
	return nil
}

func writeFile(tw *tar.Writer, name, src string) error {
	f, err := os.Open(src) //nolint:gosec // paths built from the data directory and UUIDs
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err) // wraps fs.ErrNotExist for a missing file
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{Name: name, Mode: 0o600, Size: fi.Size(), ModTime: fi.ModTime().UTC(), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write archive: %w", err)
	}
	// Copy exactly the size in the header, in case the file grows.
	if _, err := io.CopyN(tw, f, fi.Size()); err != nil {
		return fmt.Errorf("archive %s: %w", src, err)
	}
	return nil
}

var errNotLinnet = errors.New("not a Linnet backup")
