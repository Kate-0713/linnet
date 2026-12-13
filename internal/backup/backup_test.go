// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/store"
)

var ctx = context.Background()

type seeded struct {
	dir                  string
	db                   *store.DB
	file, orphan, ticket uuid.UUID
	content              []byte
}

// seed opens a data directory and gives it a ticket with an internal note
// carrying one attachment, an orphaned file and an abandoned upload.
func seed(t *testing.T) *seeded {
	t.Helper()
	s := &seeded{dir: filepath.Join(t.TempDir(), "data"), file: uuid.Must(uuid.NewV7()), orphan: uuid.Must(uuid.NewV7()),
		ticket: uuid.Must(uuid.NewV7()), content: []byte("printer error log\n")}
	db, err := store.Open(ctx, s.dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s.db = db
	fs, err := attachments.NewFS(filepath.Join(s.dir, "attachments"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{s.file, s.orphan} {
		if _, _, err := fs.Put(id, bytes.NewReader(s.content), 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.dir, "attachments", "tmp", "upload-123"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	user, dept, msg := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	err = db.InTx(ctx, func(tx *sql.Tx) error {
		for _, st := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO users (id, username, display_name) VALUES (?, 'kate', 'Kate')`, []any{user}},
			{`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT')`, []any{dept}},
			{`INSERT INTO tickets (id, department_id, number, title, requester_id, priority) VALUES (?, ?, 1, 'Printer jammed', ?, 3)`, []any{s.ticket, dept, user}},
			{`INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES (?, ?, ?, ?, 'firmware notes', 'internal')`, []any{msg, s.ticket, dept, user}},
			{`INSERT INTO attachments (id, department_id, ticket_id, message_id, uploader_id, filename, content_type, size_bytes, sha256)
				VALUES (?, ?, ?, ?, ?, 'log.txt', 'text/plain', ?, zeroblob(32))`, []any{s.file, dept, s.ticket, msg, user, len(s.content)}},
		} {
			if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && p != dir {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(out)
	return out
}

func TestRoundTrip(t *testing.T) {
	s := seed(t)
	var buf bytes.Buffer
	// Taken while Linnet holds the database open.
	res, err := Create(ctx, s.dir, "v1.2.3", &buf)
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := store.LatestVersion()
	if res.Attachments != 1 || res.Missing != 0 || res.SchemaVersion != latest || res.LinnetVersion != "v1.2.3" {
		t.Fatalf("backup result %+v", res)
	}
	if leftovers := listDir(t, s.dir); slices.ContainsFunc(leftovers, func(p string) bool { return strings.HasPrefix(p, ".backup-") }) {
		t.Fatalf("backup left its work directory: %v", leftovers)
	}

	dst := filepath.Join(t.TempDir(), "restored")
	rres, err := Restore(ctx, dst, &buf, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rres.Attachments != 1 || rres.Missing != 0 || len(rres.SetAside) != 0 {
		t.Fatalf("restore result %+v", rres)
	}
	want := []string{"attachments", "attachments/" + s.file.String()[0:2], "attachments/" + s.file.String()[0:2] + "/" + s.file.String()[2:4],
		"attachments/" + s.file.String()[0:2] + "/" + s.file.String()[2:4] + "/" + s.file.String(), "linnet.db", "linnet.lock"}
	if got := listDir(t, dst); !slices.Equal(got, want) {
		t.Fatalf("restored files:\n got  %v\n want %v (no orphan, no partial upload, no work directory)", got, want)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{"linnet.db", strings.TrimPrefix(want[3], "")} {
			fi, err := os.Stat(filepath.Join(dst, p))
			if err != nil || fi.Mode().Perm()&^0o600 != 0 {
				t.Errorf("%s mode %v", p, fi.Mode())
			}
		}
	}
	got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(want[3])))
	if err != nil || !bytes.Equal(got, s.content) {
		t.Fatalf("attachment = %q, %v", got, err)
	}

	// The restored directory opens normally, and search works on it.
	db, err := store.Open(ctx, dst, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM tickets_fts WHERE tickets_fts MATCH 'printer'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("search after restore: %d, %v", n, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'firmware'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("message search after restore: %d, %v", n, err)
	}
}

func TestRestoreRefusesWhileRunning(t *testing.T) {
	s := seed(t)
	var buf bytes.Buffer
	if _, err := Create(ctx, s.dir, "dev", &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, s.dir, &buf, Options{Replace: true}); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("restore into a running instance = %v, want ErrLocked", err)
	}
}

func TestRestoreReplacesOnlyWhenAsked(t *testing.T) {
	s := seed(t)
	var buf bytes.Buffer
	if _, err := Create(ctx, s.dir, "dev", &buf); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	if _, err := s.db.ExecContext(ctx, `UPDATE tickets SET title = 'Changed after the backup'`); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	before := listDir(t, s.dir)

	if _, err := Restore(ctx, s.dir, bytes.NewReader(archive), Options{}); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("restore over data without Replace = %v, want ErrNotEmpty", err)
	}
	if got := listDir(t, s.dir); !slices.Equal(got, before) {
		t.Fatalf("a refused restore changed the directory:\n%v\n%v", before, got)
	}

	at := time.Date(2026, 12, 10, 18, 30, 0, 0, time.UTC)
	res, err := Restore(ctx, s.dir, bytes.NewReader(archive), Options{Replace: true, Now: func() time.Time { return at }})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range res.SetAside {
		if !strings.HasSuffix(p, ".pre-restore-20261210T183000Z") {
			t.Errorf("set aside as %s", p)
		}
	}
	if len(res.SetAside) < 2 {
		t.Fatalf("set aside %v, want the database and attachments", res.SetAside)
	}
	db, err := store.Open(ctx, s.dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var title string
	if err := db.QueryRowContext(ctx, `SELECT title FROM tickets`).Scan(&title); err != nil || title != "Printer jammed" {
		t.Fatalf("title after restore = %q, %v", title, err)
	}
	old, err := store.CheckFile(ctx, filepath.Join(s.dir, "linnet.db.pre-restore-20261210T183000Z"))
	if err != nil || old == 0 {
		t.Fatalf("set-aside database unreadable: %v", err)
	}
}

func TestBackupCountsMissingFiles(t *testing.T) {
	s := seed(t)
	k := s.file.String()
	if err := os.Remove(filepath.Join(s.dir, "attachments", k[0:2], k[2:4], k)); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	res, err := Create(ctx, s.dir, "dev", &buf)
	if err != nil || res.Missing != 1 || res.Attachments != 0 {
		t.Fatalf("backup = %+v, %v", res, err)
	}
	rres, err := Restore(ctx, filepath.Join(t.TempDir(), "r"), &buf, Options{})
	if err != nil || rres.Missing != 1 {
		t.Fatalf("restore = %+v, %v", rres, err)
	}
}

// With attachments in a bucket (ADR 31) the archive is the database only.
func TestBackupWithAttachmentsInABucket(t *testing.T) {
	s := seed(t)
	if _, err := s.db.ExecContext(ctx, `UPDATE attachment_storage SET backend = 's3'`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	res, err := Create(ctx, s.dir, "dev", &buf)
	if err != nil || res.AttachmentStore != "s3" || res.Attachments != 0 || res.Missing != 0 {
		t.Fatalf("backup = %+v, %v", res, err)
	}
	dst := filepath.Join(t.TempDir(), "r")
	rres, err := Restore(ctx, dst, &buf, Options{})
	if err != nil || rres.Missing != 0 || rres.AttachmentStore != "s3" {
		t.Fatalf("restore = %+v, %v", rres, err)
	}
	if got := listDir(t, dst); !slices.Equal(got, []string{"attachments", "linnet.db", "linnet.lock"}) {
		t.Fatalf("restored %v", got)
	}
}

// entry is one tar entry for a hand-made archive.
type entry struct {
	name     string
	typ      byte
	body     []byte
	linkname string
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o600, Size: int64(len(e.body)), Linkname: e.linkname}
		if typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A restore of a damaged or hostile archive fails before touching the data
// directory, and never writes outside its staging directory.
func TestRestoreRejectsBadArchives(t *testing.T) {
	s := seed(t)
	var good bytes.Buffer
	if _, err := Create(ctx, s.dir, "dev", &good); err != nil {
		t.Fatal(err)
	}
	// Pull the real manifest and database out of the good archive.
	parts := map[string][]byte{}
	gz, _ := gzip.NewReader(bytes.NewReader(good.Bytes()))
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		parts[hdr.Name] = b
	}
	manifest, db := parts["manifest.json"], parts["linnet.db"]
	noFiles := []byte(strings.Replace(string(manifest), `"attachments": 1`, `"attachments": 0`, 1))
	newer := newerSchema(t, db)

	outside := filepath.Join(t.TempDir(), "outside")
	for _, tc := range []struct {
		name    string
		archive []byte
	}{
		{"not gzip", []byte("hello")},
		{"empty", archive(t)},
		{"no database", archive(t, entry{name: "manifest.json", body: noFiles})},
		{"no manifest", archive(t, entry{name: "linnet.db", body: db})},
		{"wrong format", archive(t, entry{name: "manifest.json", body: []byte(`{"format": 2}`)}, entry{name: "linnet.db", body: db})},
		{"garbage database", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: []byte(strings.Repeat("x", 4096))})},
		{"newer schema", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: newer})},
		{"fewer files than the manifest", archive(t, entry{name: "manifest.json", body: manifest}, entry{name: "linnet.db", body: db})},
		{"path traversal", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: db}, entry{name: "../outside", body: []byte("x")})},
		{"traversal inside attachments", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: db},
			entry{name: "attachments/../../outside", body: []byte("x")})},
		{"absolute path", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: db}, entry{name: outside, body: []byte("x")})},
		{"symlink", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: db},
			entry{name: "attachments/01/9b/019b0000-0000-7000-8000-000000000000", typ: tar.TypeSymlink, linkname: outside})},
		{"misfiled attachment", archive(t, entry{name: "manifest.json", body: manifest}, entry{name: "linnet.db", body: db},
			entry{name: "attachments/ff/ff/019b0000-0000-7000-8000-000000000000", body: []byte("x")})},
		{"upper-case id", archive(t, entry{name: "manifest.json", body: manifest}, entry{name: "linnet.db", body: db},
			entry{name: "attachments/01/9B/019B0000-0000-7000-8000-000000000000", body: []byte("x")})},
		{"unknown entry", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: db}, entry{name: "notes.txt", body: []byte("x")})},
		{"two databases", archive(t, entry{name: "manifest.json", body: noFiles}, entry{name: "linnet.db", body: db}, entry{name: "linnet.db", body: db})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "data")
			if _, err := Restore(ctx, dst, bytes.NewReader(tc.archive), Options{}); err == nil {
				t.Fatal("restored")
			}
			if got := listDir(t, dst); !slices.Equal(got, []string{"linnet.lock"}) {
				t.Fatalf("a failed restore left %v", got)
			}
			if _, err := os.Lstat(outside); err == nil {
				t.Fatal("the archive wrote outside the data directory")
			}
		})
	}
}

// newerSchema returns db with a migration recorded that this binary
// doesn't have.
func newerSchema(t *testing.T, db []byte) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "newer.db")
	if err := os.WriteFile(p, db, 0o600); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open(store.DriverName, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
