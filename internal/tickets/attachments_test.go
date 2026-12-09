// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR fake image body")

// withStore gives the world an attachments directory.
func (w *world) withStore() string {
	w.t.Helper()
	dir := w.t.TempDir()
	st, err := attachments.NewFS(dir)
	if err != nil {
		w.t.Fatal(err)
	}
	w.svc.SetStore(st)
	return dir
}

func (w *world) upload(name string, data []byte) tickets.Upload {
	w.t.Helper()
	u, err := w.svc.StoreUpload(name, bytes.NewReader(data))
	if err != nil {
		w.t.Fatalf("StoreUpload(%s): %v", name, err)
	}
	return u
}

// storedFiles counts files in the store, excluding temp files.
func storedFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, p)
		if err == nil && !d.IsDir() && !strings.HasPrefix(rel, "tmp"+string(filepath.Separator)) {
			n++
		}
		return nil
	})
	return n
}

func TestStoreUpload(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.withStore()

	u := w.upload(`C:\fakepath\Screen Shot.PNG`, pngBytes)
	if u.Filename != "Screen Shot.PNG" || u.ContentType != "image/png" || u.Size != int64(len(pngBytes)) || len(u.SHA256) != 32 {
		t.Errorf("upload = %+v", u)
	}
	for name, data := range map[string][]byte{
		"page.html":    []byte("<html>"),
		"disguise.png": []byte("<html><script>alert(1)</script>"),
	} {
		if _, err := w.svc.StoreUpload(name, bytes.NewReader(data)); !errors.Is(err, attachments.ErrTypeNotAllowed) && !errors.Is(err, attachments.ErrContentMismatch) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	big := io.MultiReader(bytes.NewReader([]byte("big log\n")), io.LimitReader(zeroText{}, attachments.MaxFileSize))
	if _, err := w.svc.StoreUpload("big.log", big); !errors.Is(err, attachments.ErrTooLarge) {
		t.Errorf("oversized: err = %v", err)
	}

	w2 := newWorld(t) // no store configured
	if _, err := w2.svc.StoreUpload("a.png", bytes.NewReader(pngBytes)); !errors.Is(err, tickets.ErrNoStore) {
		t.Errorf("no store: err = %v", err)
	}
}

// zeroText is an endless stream of printable bytes.
type zeroText struct{}

func (zeroText) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestMessageAttachments(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dir := w.withStore()
	ctx := context.Background()
	req, req2, tech, facTech, auditor := w.as(w.req, w.it), w.as(w.req2, w.it), w.as(w.tech, w.it), w.as(w.facTech, w.fac), w.as(w.auditor, w.it)
	tk := w.create(req, "Printer jam")

	// Attachment-only reply from the requester.
	pub, _, err := w.svc.AddMessage(ctx, req, tk.Number, tickets.MessageInput{Uploads: []tickets.Upload{w.upload("jam.png", pngBytes)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pub.Attachments) != 1 || pub.Attachments[0].Filename != "jam.png" {
		t.Fatalf("message attachments = %+v", pub.Attachments)
	}
	pubID := pub.Attachments[0].ID

	// Internal note with a file.
	note, _, err := w.svc.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{
		Body: "Driver log attached", Visibility: tickets.Internal,
		Uploads: []tickets.Upload{w.upload("driver.log", []byte("internal secrets\n"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	noteID := note.Attachments[0].ID

	listed := func(c tickets.Caller) []uuid.UUID {
		t.Helper()
		ms, err := w.svc.Messages(ctx, c, tk.Number)
		if err != nil {
			t.Fatal(err)
		}
		var out []uuid.UUID
		for _, m := range ms {
			for _, a := range m.Attachments {
				out = append(out, a.ID)
			}
		}
		return out
	}
	if got := listed(req); len(got) != 1 || got[0] != pubID {
		t.Errorf("requester lists %v", got)
	}
	if got := listed(tech); len(got) != 2 {
		t.Errorf("technician lists %v", got)
	}

	open := func(c tickets.Caller, id uuid.UUID) ([]byte, error) {
		a, r, err := w.svc.OpenAttachment(ctx, c, tk.Number, id)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		if a.ID != id {
			t.Errorf("opened %v, want %v", a.ID, id)
		}
		return io.ReadAll(r)
	}
	// Every permission rule for downloads.
	tests := []struct {
		name   string
		caller tickets.Caller
		id     uuid.UUID
		want   error
	}{
		{"requester downloads their public file", req, pubID, nil},
		{"requester can't download an internal note's file", req, noteID, tickets.ErrNotFound},
		{"another requester can't download anything", req2, pubID, tickets.ErrNotFound},
		{"technician downloads both", tech, noteID, nil},
		{"auditor reads internal files", auditor, noteID, nil},
		{"other department's technician can't", facTech, pubID, tickets.ErrNotFound},
		{"unknown ID", tech, uuid.Must(uuid.NewV7()), tickets.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := open(tt.caller, tt.id)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
	// The other department's technician can't reach it by number in their
	// own department either: numbers are per department.
	if _, _, err := w.svc.OpenAttachment(ctx, facTech, tk.Number, pubID); !errors.Is(err, tickets.ErrNotFound) {
		t.Errorf("cross-department: %v", err)
	}
	if got, _ := open(tech, pubID); !bytes.Equal(got, pngBytes) {
		t.Errorf("content = %q", got)
	}

	// The event trail counts files without exposing more.
	evs, _ := w.svc.Events(ctx, req, tk.Number)
	for _, e := range evs {
		if e.Type == tickets.EventMessageAdded && e.After["attachments"] != float64(1) {
			t.Errorf("message_added after = %v", e.After)
		}
	}
	if n := storedFiles(t, dir); n != 2 {
		t.Errorf("stored files = %d", n)
	}
}

func TestFailedMessageDiscardsUploads(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dir := w.withStore()
	ctx := context.Background()
	req, auditor, tech := w.as(w.req, w.it), w.as(w.auditor, w.it), w.as(w.tech, w.it)
	tk := w.create(req, "Laptop")

	cases := []struct {
		name   string
		caller tickets.Caller
		in     tickets.MessageInput
		want   error
	}{
		{"requester's internal note", req, tickets.MessageInput{Visibility: tickets.Internal}, tickets.ErrForbidden},
		{"read-only auditor", auditor, tickets.MessageInput{}, tickets.ErrForbidden},
		{"too many files", tech, tickets.MessageInput{}, validate.FieldErrors{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := 1
			if tc.name == "too many files" {
				n = attachments.MaxFilesPerMessage + 1
			}
			for range n {
				tc.in.Uploads = append(tc.in.Uploads, w.upload("a.png", pngBytes))
			}
			_, _, err := w.svc.AddMessage(ctx, tc.caller, tk.Number, tc.in)
			var fe validate.FieldErrors
			if errors.As(tc.want, &fe) {
				if !errors.As(err, &fe) {
					t.Fatalf("err = %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if got := storedFiles(t, dir); got != 0 {
				t.Errorf("%d files left behind", got)
			}
		})
	}

	// A message needs text or a file.
	if _, _, err := w.svc.AddMessage(ctx, tech, tk.Number, tickets.MessageInput{}); err == nil {
		t.Error("empty message accepted")
	}
}

func TestCheckMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	req, req2, tech := w.as(w.req, w.it), w.as(w.req2, w.it), w.as(w.tech, w.it)
	tk := w.create(req, "Phone")

	// No body yet is fine: the files haven't arrived.
	if err := w.svc.CheckMessage(ctx, req, tk.Number, tickets.MessageInput{}); err != nil {
		t.Errorf("requester reply: %v", err)
	}
	if err := w.svc.CheckMessage(ctx, req, tk.Number, tickets.MessageInput{Visibility: tickets.Internal}); !errors.Is(err, tickets.ErrForbidden) {
		t.Errorf("requester note: %v", err)
	}
	if err := w.svc.CheckMessage(ctx, req2, tk.Number, tickets.MessageInput{}); !errors.Is(err, tickets.ErrNotFound) {
		t.Errorf("other requester: %v", err)
	}
	for _, st := range []tickets.Status{tickets.StatusResolved, tickets.StatusClosed} {
		if _, err := w.svc.Update(ctx, tech, tk.Number, tickets.Patch{Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.svc.CheckMessage(ctx, req, tk.Number, tickets.MessageInput{}); !errors.Is(err, tickets.ErrClosed) {
		t.Errorf("closed ticket: %v", err)
	}
}

func TestPurgeOrphanAttachments(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dir := w.withStore()
	ctx := context.Background()
	req := w.as(w.req, w.it)
	tk := w.create(req, "Desk")

	kept := w.upload("kept.png", pngBytes)
	if _, _, err := w.svc.AddMessage(ctx, req, tk.Number, tickets.MessageInput{Uploads: []tickets.Upload{kept}}); err != nil {
		t.Fatal(err)
	}
	orphan := w.upload("orphan.png", pngBytes) // a crash before the message committed
	inFlight := w.upload("inflight.png", pngBytes)

	// Age everything but the in-flight upload past the grace period.
	old := w.clock.Now().Add(-2 * time.Hour)
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != inFlight.ID.String() {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	})
	n, err := w.svc.PurgeOrphanAttachments(ctx, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("purged %d, %v", n, err)
	}
	for id, want := range map[uuid.UUID]bool{kept.ID: true, orphan.ID: false, inFlight.ID: true} {
		_, err := os.Stat(filepath.Join(dir, id.String()[0:2], id.String()[2:4], id.String()))
		if (err == nil) != want {
			t.Errorf("%v present = %v, want %v", id, err == nil, want)
		}
	}
}
