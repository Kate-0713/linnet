// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/store"
)

// ErrNotEmpty means the data directory already holds data and Restore
// wasn't told to replace it.
var ErrNotEmpty = errors.New("the data directory already holds a Linnet database or attachments")

// Options for Restore.
type Options struct {
	// Replace lets Restore replace existing data. The data isn't deleted:
	// it is renamed with a ".pre-restore-<time>" suffix.
	Replace bool
	// Now dates the set-aside names. Nil means time.Now.
	Now func() time.Time
}

// attachmentEntryRe is the only shape of attachment entry Restore accepts,
// so no entry can name a path outside the attachments directory.
var attachmentEntryRe = regexp.MustCompile(`^attachments/([0-9a-f]{2})/([0-9a-f]{2})/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// Restore unpacks an archive from r into dataDir. It holds the data
// directory's instance lock throughout, so it refuses while Linnet runs.
//
// Everything is unpacked and checked in a staging directory first (the
// database's integrity and schema version, every entry's name): a bad
// archive changes nothing. Only then is existing data set aside and the
// new data renamed into place. The next start applies any newer
// migrations and rebuilds the search indexes if they need it.
func Restore(ctx context.Context, dataDir string, r io.Reader, opts Options) (Result, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	release, err := store.LockDir(dataDir)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = release() }()

	if !opts.Replace && hasData(dataDir) {
		return Result{}, ErrNotEmpty
	}

	stage, err := os.MkdirTemp(dataDir, ".restore-")
	if err != nil {
		return Result{}, fmt.Errorf("restore work directory: %w", err)
	}
	defer os.RemoveAll(stage)

	m, err := unpack(ctx, r, stage)
	if err != nil {
		return Result{}, err
	}
	res := Result{Manifest: m}
	schema, err := store.CheckFile(ctx, filepath.Join(stage, databaseName))
	if err != nil {
		return Result{}, fmt.Errorf("the backup's database: %w", err)
	}
	latest, err := store.LatestVersion()
	if err != nil {
		return Result{}, err
	}
	if schema > latest {
		return Result{}, fmt.Errorf("the backup is from a newer Linnet (schema %d; this binary knows %d): restore it with that version or later", schema, latest)
	}
	ids, err := attachmentIDs(ctx, filepath.Join(stage, databaseName))
	if err != nil {
		return Result{}, err
	}
	if m.AttachmentStore == "s3" {
		ids = nil // in the bucket, not the archive
	}
	for _, id := range ids {
		if _, err := os.Stat(attachmentPath(stage, id)); err != nil {
			res.Missing++
		}
	}
	if err := os.MkdirAll(filepath.Join(stage, attachmentsName), 0o750); err != nil {
		return res, err
	}

	// Set aside what's there, then move the new data in. The database's
	// -wal and -shm files go with it: a stale WAL beside the restored
	// database would be replayed into it.
	suffix := ".pre-restore-" + opts.Now().UTC().Format("20060102T150405Z")
	for _, name := range []string{store.DatabaseFile, store.DatabaseFile + "-wal", store.DatabaseFile + "-shm", attachmentsName} {
		p := filepath.Join(dataDir, name)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := os.Rename(p, p+suffix); err != nil {
			return res, fmt.Errorf("set aside %s: %w", name, err)
		}
		res.SetAside = append(res.SetAside, p+suffix)
	}
	if err := os.Rename(filepath.Join(stage, databaseName), filepath.Join(dataDir, store.DatabaseFile)); err != nil {
		return res, fmt.Errorf("move database into place: %w", err)
	}
	if err := os.Rename(filepath.Join(stage, attachmentsName), filepath.Join(dataDir, attachmentsName)); err != nil {
		return res, fmt.Errorf("move attachments into place: %w", err)
	}
	return res, nil
}

func hasData(dataDir string) bool {
	for _, name := range []string{store.DatabaseFile, attachmentsName} {
		if _, err := os.Lstat(filepath.Join(dataDir, name)); err == nil {
			return true
		}
	}
	return false
}

// unpack reads the archive into stage, accepting only the manifest, the
// database and attachment files of the expected shape. Anything else (a
// path outside the archive, a link, a device, an unknown name) fails the
// restore.
func unpack(ctx context.Context, r io.Reader, stage string) (Manifest, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", errNotLinnet, err)
	}
	defer gz.Close()
	if err := os.Mkdir(filepath.Join(stage, attachmentsName), 0o700); err != nil {
		return Manifest{}, err
	}
	tr := tar.NewReader(gz)
	var (
		m              Manifest
		sawManifest    bool
		sawDatabase    bool
		attachmentsGot int
	)
	for {
		if err := ctx.Err(); err != nil {
			return Manifest{}, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Manifest{}, fmt.Errorf("read archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return Manifest{}, fmt.Errorf("%w: unexpected entry %q (type %c)", errNotLinnet, hdr.Name, hdr.Typeflag)
		}
		switch name := hdr.Name; name {
		case manifestName:
			if sawManifest {
				return Manifest{}, fmt.Errorf("%w: two manifests", errNotLinnet)
			}
			sawManifest = true
			dec := json.NewDecoder(io.LimitReader(tr, 1<<16))
			if err := dec.Decode(&m); err != nil {
				return Manifest{}, fmt.Errorf("%w: manifest: %w", errNotLinnet, err)
			}
			if m.Format != Format {
				return Manifest{}, fmt.Errorf("unsupported backup format %d (this binary reads %d)", m.Format, Format)
			}
		case databaseName:
			if sawDatabase {
				return Manifest{}, fmt.Errorf("%w: two databases", errNotLinnet)
			}
			sawDatabase = true
			if err := extract(tr, filepath.Join(stage, databaseName)); err != nil {
				return Manifest{}, err
			}
		default:
			id, ok := attachmentFromEntry(name)
			if !ok {
				return Manifest{}, fmt.Errorf("%w: unexpected entry %q", errNotLinnet, name)
			}
			dst := attachmentPath(stage, id)
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return Manifest{}, err
			}
			if err := extract(tr, dst); err != nil {
				return Manifest{}, err
			}
			attachmentsGot++
		}
	}
	if !sawManifest || !sawDatabase {
		return Manifest{}, fmt.Errorf("%w: no manifest or database", errNotLinnet)
	}
	if attachmentsGot != m.Attachments {
		return Manifest{}, fmt.Errorf("the archive is incomplete: the manifest lists %d attachments, it holds %d", m.Attachments, attachmentsGot)
	}
	return m, nil
}

// attachmentFromEntry accepts exactly the names Create writes:
// attachments/<k[0:2]>/<k[2:4]>/<k> for a canonical lower-case UUID k.
func attachmentFromEntry(name string) (uuid.UUID, bool) {
	m := attachmentEntryRe.FindStringSubmatch(name)
	if m == nil {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(m[3])
	if err != nil || id.String() != m[3] || m[1] != m[3][0:2] || m[2] != m[3][2:4] {
		return uuid.Nil, false
	}
	return id, true
}

func extract(r io.Reader, dst string) error {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // dst is built from fixed names and a validated UUID
	if err != nil {
		return fmt.Errorf("unpack %s: %w", filepath.Base(dst), err)
	}
	if _, err := io.Copy(f, r); err != nil { //nolint:gosec // an archive the operator chose to restore; size isn't capped
		_ = f.Close()
		return fmt.Errorf("unpack %s: %w", filepath.Base(dst), err)
	}
	return f.Close()
}
