// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backupjob_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/backup"
	"github.com/kate-0713/linnet/internal/backupjob"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/fakes3"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

type world struct {
	t      *testing.T
	db     *store.DB
	svc    *backupjob.Service
	data   string
	key    []byte
	s3     *fakes3.Server
	admin  audit.Actor
	mu     sync.Mutex
	now    time.Time
	london *time.Location
}

func newWorld(t *testing.T) *world {
	t.Helper()
	data := filepath.Join(t.TempDir(), "data")
	db, err := store.Open(ctx, data, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	london, _ := time.LoadLocation("Europe/London")
	w := &world{t: t, db: db, data: data, key: []byte(strings.Repeat("s", 48)), admin: audit.Actor{Username: "admin"},
		now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), london: london}
	w.s3 = fakes3.New(t, "backups")
	w.svc = backupjob.NewService(db, box, backupjob.Config{
		DataDir: data, Version: "v9.9.9", SecretKey: w.key, Log: slog.New(slog.DiscardHandler),
		Location: func(context.Context) (*time.Location, error) { return london, nil },
		Now:      func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now },
	})
	return w
}

func (w *world) advance(d time.Duration) { w.mu.Lock(); w.now = w.now.Add(d); w.mu.Unlock() }

func ptr[T any](v T) *T { return &v }

func (w *world) input(dir string) backupjob.Input {
	return backupjob.Input{
		Enabled: true, Frequency: "daily", TimeOfDay: "02:15", Keep: 2,
		DirEnabled: dir != "", Dir: dir, DirEncrypt: false,
		S3Enabled: true, S3: backupjob.S3{Endpoint: w.s3.URL, Region: "eu-west-2", Bucket: "backups", Prefix: "linnet", AccessKey: "AKIATEST"},
		S3SecretKey: ptr("s3cr3t"),
	}
}

// entries lists a backup archive's files, decrypting with the key.
func (w *world) entries(raw []byte) []string {
	w.t.Helper()
	r, err := backup.Decrypt(bytes.NewReader(raw), func() []byte { return w.key })
	if err != nil {
		w.t.Fatal(err)
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		w.t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			w.t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

func TestRunToDirectoryAndBucket(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	if _, err := w.svc.Save(ctx, w.admin, w.input(dir)); err != nil {
		t.Fatal(err)
	}
	if lines, ok, err := w.svc.Test(ctx); err != nil || !ok {
		t.Fatalf("test: %v %v %v", lines, ok, err)
	}
	if len(w.s3.Keys()) != 0 {
		t.Errorf("the test left %v", w.s3.Keys())
	}

	for range 3 {
		run, err := w.svc.RunNow(ctx, "manual")
		if err != nil || !run.OK {
			t.Fatalf("run: %+v %v", run, err)
		}
		w.advance(time.Hour)
	}
	// keep = 2 at each destination.
	files, _ := filepath.Glob(filepath.Join(dir, "linnet-backup-*"))
	if len(files) != 2 || !strings.HasSuffix(files[1], "T140000Z.tar.gz") {
		t.Fatalf("directory: %v", files)
	}
	if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	raw, _ := os.ReadFile(files[1]) //nolint:gosec // test file
	if got := w.entries(raw); len(got) < 2 || got[0] != "linnet.db" {
		t.Errorf("plain archive: %v", got)
	}
	keys := w.s3.Keys()
	if len(keys) != 2 || keys[1] != "linnet/linnet-backup-20261213T140000Z.tar.gz.age" {
		t.Fatalf("bucket: %v", keys)
	}
	obj := w.s3.Get(keys[1])
	if !bytes.HasPrefix(obj, []byte("age-encryption.org/v1\n")) {
		t.Fatal("the bucket copy isn't encrypted")
	}
	if got := w.entries(obj); got[0] != "linnet.db" {
		t.Errorf("encrypted archive: %v", got)
	}
	// Nothing left in the data directory.
	if left, _ := filepath.Glob(filepath.Join(w.data, ".backup-out-*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
	runs, _ := w.svc.Runs(ctx)
	if len(runs) != 3 || !runs[0].OK || !strings.Contains(runs[0].Detail, "1 older removed") {
		t.Errorf("runs %+v", runs)
	}
	if last, _ := w.svc.LastSuccess(ctx); last.IsZero() {
		t.Error("no last success")
	}
	// Other files at the destination are never pruned.
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600)
	_, _ = w.svc.RunNow(ctx, "manual")
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Error("pruned a file that isn't a backup")
	}
}

func TestRunFailures(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	if _, err := w.svc.Save(ctx, w.admin, w.input(dir)); err != nil {
		t.Fatal(err)
	}
	w.s3.Fail("AccessDenied")
	run, err := w.svc.RunNow(ctx, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if run.OK || !strings.Contains(run.Detail, "AccessDenied") || !strings.Contains(run.Detail, dir+": written") {
		t.Errorf("partial failure: %+v", run)
	}
	lines, ok, _ := w.svc.Test(ctx)
	if ok || !strings.Contains(strings.Join(lines, "\n"), "AccessDenied") {
		t.Errorf("test: %v", lines)
	}
}

func TestSaveValidation(t *testing.T) {
	w := newWorld(t)
	file := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(file, nil, 0o600)
	for _, tc := range []struct {
		name  string
		mod   func(*backupjob.Input)
		field string
	}{
		{"relative dir", func(in *backupjob.Input) { in.Dir = "backups" }, "dir"},
		{"missing dir", func(in *backupjob.Input) { in.Dir = "/nonexistent/linnet" }, "dir"},
		{"a file", func(in *backupjob.Input) { in.Dir = file }, "dir"},
		{"inside the data dir", func(in *backupjob.Input) { in.Dir = w.data }, "dir"},
		{"bad time", func(in *backupjob.Input) { in.TimeOfDay = "25:00" }, "time_of_day"},
		{"bad keep", func(in *backupjob.Input) { in.Keep = 1000 }, "keep"},
		{"bad endpoint", func(in *backupjob.Input) { in.S3.Endpoint = "s3.amazonaws.com" }, "s3_endpoint"},
		{"no bucket", func(in *backupjob.Input) { in.S3.Bucket = "" }, "s3_bucket"},
		{"no secret", func(in *backupjob.Input) { in.S3SecretKey = nil }, "s3_secret_key"},
		{"nowhere", func(in *backupjob.Input) { in.DirEnabled, in.Dir, in.S3Enabled = false, "", false }, "enabled"},
	} {
		in := w.input(t.TempDir())
		tc.mod(&in)
		_, err := w.svc.Save(ctx, w.admin, in)
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe[tc.field] == "" {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// The secret stays when other things change, and is needed again when
	// the endpoint or access key changes.
	in := w.input("")
	if _, err := w.svc.Save(ctx, w.admin, in); err != nil {
		t.Fatal(err)
	}
	in.S3SecretKey, in.Keep = nil, 7
	s, err := w.svc.Save(ctx, w.admin, in)
	if err != nil || !s.S3HasKey || s.Keep != 7 || s.S3.Prefix != "linnet/" {
		t.Fatalf("keep secret: %+v %v", s, err)
	}
	in.S3.Endpoint = "https://s3.example.org"
	_, err = w.svc.Save(ctx, w.admin, in)
	var fe validate.FieldErrors
	if !errors.As(err, &fe) || !strings.Contains(fe["s3_secret_key"], "changes") {
		t.Errorf("moved endpoint: %v", err)
	}
	var n int
	_ = w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'settings.backups_changed' AND details LIKE '%s3cr3t%'`).Scan(&n)
	if n != 0 {
		t.Error("the S3 secret is in the audit log")
	}
}

func TestSchedule(t *testing.T) {
	w := newWorld(t)
	in := w.input(t.TempDir())
	in.S3Enabled = false
	if _, err := w.svc.Save(ctx, w.admin, in); err != nil {
		t.Fatal(err)
	}
	runs := func() int {
		r, _ := w.svc.Runs(ctx)
		return len(r)
	}
	tick := func() {
		t.Helper()
		if err := w.svc.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick() // 12:00 on the 13th: next is 02:15 on the 14th
	if runs() != 0 {
		t.Fatal("ran straight after turning on")
	}
	w.advance(14*time.Hour + 14*time.Minute) // 02:14 London (= UTC in winter)
	tick()
	if runs() != 0 {
		t.Fatal("ran early")
	}
	w.advance(time.Minute)
	tick()
	if runs() != 1 {
		t.Fatalf("runs %d at 02:15", runs())
	}
	tick()
	if runs() != 1 {
		t.Fatal("ran twice for one time")
	}
	w.advance(3 * 24 * time.Hour) // down for three days
	tick()
	tick()
	if runs() != 2 {
		t.Fatalf("catch-up made %d runs, want 1", runs()-1)
	}
	r, _ := w.svc.Runs(ctx)
	if r[0].Trigger != "schedule" || !r[0].OK {
		t.Errorf("run %+v", r[0])
	}
}
