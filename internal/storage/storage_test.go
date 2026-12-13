// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package storage_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/storage"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/fakes3"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

type world struct {
	t       *testing.T
	db      *store.DB
	data    string
	svc     *storage.Service
	sw      *attachments.Switch
	tickets *tickets.Service
	s3      *fakes3.Server
	caller  tickets.Caller
	admin   audit.Actor
	box     *secretbox.Box
}

const secretKey = "0123456789abcdef0123456789abcdef0123456789abcdef"

func newWorld(t *testing.T) *world {
	t.Helper()
	data := filepath.Join(t.TempDir(), "data")
	db, err := store.Open(ctx, data, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, _ := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	w := &world{t: t, db: db, data: data, admin: audit.Actor{Username: "admin"}, box: box, s3: fakes3.New(t, "files")}
	w.open()
	rb := rbac.NewStore(db)
	if err := rb.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	dept, user := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT')`, dept)
	w.exec(`INSERT INTO users (id, username, display_name) VALUES (?, 'tess', 'Tess')`, user)
	w.exec(`INSERT INTO memberships (user_id, department_id, role_id) SELECT ?, ?, id FROM roles WHERE key = 'technician'`, user, dept)
	perms, err := rb.PermissionsFor(ctx, user, dept)
	if err != nil {
		t.Fatal(err)
	}
	w.caller = tickets.Caller{UserID: user, DepartmentID: dept, Perms: perms}
	if _, err := w.tickets.Create(ctx, w.caller, tickets.CreateInput{Title: "Printer", Description: "jammed"}); err != nil {
		t.Fatal(err)
	}
	return w
}

// open starts (or restarts) the service and the tickets service over it.
func (w *world) open() {
	w.t.Helper()
	w.svc = storage.New(w.db, w.box, []byte(secretKey), w.data, slog.New(slog.DiscardHandler))
	sw, err := w.svc.Open(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	w.sw = sw
	w.tickets = tickets.NewService(w.db, rbac.NewStore(w.db), nil)
	w.tickets.SetStore(sw)
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.ExecContext(ctx, q, args...); err != nil {
		w.t.Fatal(err)
	}
}

// upload attaches a file to IT-1 and returns its ID.
func (w *world) upload(body string) uuid.UUID {
	w.t.Helper()
	up, err := w.tickets.StoreUpload("note.txt", strings.NewReader(body))
	if err != nil {
		w.t.Fatal(err)
	}
	m, _, err := w.tickets.AddMessage(ctx, w.caller, 1, tickets.MessageInput{Body: "file", Visibility: tickets.Internal, Uploads: []tickets.Upload{up}})
	if err != nil {
		w.t.Fatal(err)
	}
	return m.Attachments[0].ID
}

func (w *world) read(id uuid.UUID) string {
	w.t.Helper()
	_, f, err := w.tickets.OpenAttachment(ctx, w.caller, 1, id)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	return string(b)
}

func ptr[T any](v T) *T { return &v }

func (w *world) bucket() storage.S3Input {
	return storage.S3Input{Endpoint: w.s3.URL, Region: "eu-west-2", Bucket: "files", Prefix: "linnet", AccessKey: fakes3.AccessKey, SecretKey: ptr("x")}
}

func (w *world) wait(state string) storage.Status {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := w.svc.Get(ctx)
		if err != nil {
			w.t.Fatal(err)
		}
		if st.Move.State == state {
			return st
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("move %+v, want %s", st.Move, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMoveToBucketAndBack(t *testing.T) {
	w := newWorld(t)
	var ids []uuid.UUID
	for _, b := range []string{"one", "two", "three"} {
		ids = append(ids, w.upload(b))
	}
	if err := w.svc.StartMove(ctx, w.admin, storage.S3); err == nil {
		t.Fatal("moved with no bucket set up")
	}
	if _, err := w.svc.SaveS3(ctx, w.admin, w.bucket()); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Test(ctx); err != nil {
		t.Fatalf("test: %v", err)
	}
	// One file was deleted by hand: the move carries on without it.
	k := ids[2].String()
	if err := os.Remove(filepath.Join(w.data, "attachments", k[0:2], k[2:4], k)); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.StartMove(ctx, w.admin, storage.S3); err != nil {
		t.Fatal(err)
	}
	st := w.wait("done")
	if st.Backend != storage.S3 || st.Move.Done != 3 || st.Move.Missing != 1 || st.Move.Total != 3 {
		t.Fatalf("status %+v", st)
	}
	if got := len(w.s3.Keys()); got != 2 {
		t.Errorf("bucket has %d objects", got)
	}
	if w.read(ids[0]) != "one" {
		t.Error("read after the move")
	}
	// New uploads go to the bucket, encrypted.
	id := w.upload("four")
	if w.read(id) != "four" {
		t.Error("read a new upload")
	}
	for _, k := range w.s3.Keys() {
		if strings.Contains(string(w.s3.Get(k)), "four") {
			t.Error("plaintext in the bucket")
		}
	}
	// A restart opens the bucket.
	w.open()
	if w.read(id) != "four" {
		t.Error("read after restart")
	}
	// The bucket can't be swapped while files are in it; credentials can.
	in := w.bucket()
	in.Bucket = "other"
	var fe validate.FieldErrors
	if _, err := w.svc.SaveS3(ctx, w.admin, in); !errors.As(err, &fe) || !strings.Contains(fe["s3_bucket"], "move them back") {
		t.Errorf("changed bucket: %v", err)
	}
	if _, err := w.svc.SaveS3(ctx, w.admin, w.bucket()); err != nil {
		t.Errorf("new credentials: %v", err)
	}

	// And back to the server.
	if err := w.svc.StartMove(ctx, w.admin, storage.FS); err != nil {
		t.Fatal(err)
	}
	if st := w.wait("done"); st.Backend != storage.FS || st.Move.Done != 4 || st.Move.Missing != 1 {
		t.Fatalf("back: %+v", st)
	}
	if w.read(id) != "four" || w.read(ids[1]) != "two" {
		t.Error("read after moving back")
	}
	if err := w.svc.StartMove(ctx, w.admin, storage.FS); err == nil {
		t.Error("moved to where it already is")
	}
}

func TestMoveFailsSafely(t *testing.T) {
	w := newWorld(t)
	id := w.upload("one")
	if _, err := w.svc.SaveS3(ctx, w.admin, w.bucket()); err != nil {
		t.Fatal(err)
	}
	w.s3.Fail("AccessDenied")
	if err := w.svc.StartMove(ctx, w.admin, storage.S3); err != nil {
		t.Fatal(err)
	}
	st := w.wait("failed")
	if st.Backend != storage.FS || !strings.Contains(st.Move.Error, "AccessDenied") {
		t.Fatalf("status %+v", st)
	}
	if w.read(id) != "one" {
		t.Error("read after a failed move")
	}
	// Uploads after the failure go only to the server.
	w.s3.Fail("")
	w.upload("two")
	if len(w.s3.Keys()) != 0 {
		t.Errorf("bucket written after a failed move: %v", w.s3.Keys())
	}
	// Retrying works.
	if err := w.svc.StartMove(ctx, w.admin, storage.S3); err != nil {
		t.Fatal(err)
	}
	if st := w.wait("done"); st.Backend != storage.S3 {
		t.Fatalf("retry %+v", st)
	}
}

func TestMoveResumesAfterRestart(t *testing.T) {
	w := newWorld(t)
	w.upload("one")
	if _, err := w.svc.SaveS3(ctx, w.admin, w.bucket()); err != nil {
		t.Fatal(err)
	}
	// As if Linnet stopped mid-move.
	w.exec(`UPDATE attachment_storage SET move_state = 'moving', move_to = 's3', move_total = 1`)
	w.open()
	if st := w.wait("done"); st.Backend != storage.S3 || st.Move.Done != 1 {
		t.Fatalf("resumed %+v", st)
	}
}

func TestSaveValidation(t *testing.T) {
	w := newWorld(t)
	for _, tc := range []struct {
		mod   func(*storage.S3Input)
		field string
	}{
		{func(in *storage.S3Input) { in.Endpoint = "s3.example.com" }, "s3_endpoint"},
		{func(in *storage.S3Input) { in.Bucket = "" }, "s3_bucket"},
		{func(in *storage.S3Input) { in.AccessKey = "" }, "s3_access_key"},
		{func(in *storage.S3Input) { in.SecretKey = nil }, "s3_secret_key"},
		{func(in *storage.S3Input) { in.Prefix = "a/../b" }, "s3_prefix"},
	} {
		in := w.bucket()
		tc.mod(&in)
		_, err := w.svc.SaveS3(ctx, w.admin, in)
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe[tc.field] == "" {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
	in := w.bucket()
	if _, err := w.svc.SaveS3(ctx, w.admin, in); err != nil {
		t.Fatal(err)
	}
	in.SecretKey = nil
	in.Endpoint = "https://s3.example.org"
	var fe validate.FieldErrors
	if _, err := w.svc.SaveS3(ctx, w.admin, in); !errors.As(err, &fe) || !strings.Contains(fe["s3_secret_key"], "changes") {
		t.Errorf("moved endpoint: %v", err)
	}
	var n int
	_ = w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'settings.attachment%' AND details LIKE '%"x"%'`).Scan(&n)
	if n != 0 {
		t.Error("the secret is in the audit log")
	}
}
