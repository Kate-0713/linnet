// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/testutil/fakes3"
)

var secret = []byte(strings.Repeat("k", 48))

func newS3(t *testing.T) (*attachments.S3, *fakes3.Server) {
	t.Helper()
	f := fakes3.New(t, "files")
	s, err := attachments.NewS3(attachments.S3Config{
		Endpoint: f.URL, Region: "eu-west-2", Bucket: "files", Prefix: "linnet/att/", AccessKey: fakes3.AccessKey, SecretKey: "x",
	}, secret, filepath.Join(t.TempDir(), "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	return s, f
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func TestS3RoundTrip(t *testing.T) {
	s, f := newS3(t)
	const chunk = 64 << 10
	for _, n := range []int{0, 1, chunk - 1, chunk, chunk + 1, 3*chunk + 17} {
		id := uuid.Must(uuid.NewV7())
		data := random(n)
		size, sum, err := s.Put(id, bytes.NewReader(data), 1<<20)
		want := sha256.Sum256(data)
		if err != nil || size != int64(n) || !bytes.Equal(sum, want[:]) {
			t.Fatalf("put %d: %d %v", n, size, err)
		}
		key := "linnet/att/" + id.String()[0:2] + "/" + id.String()[2:4] + "/" + id.String()
		stored := f.Get(key)
		if n > 16 && bytes.Contains(stored, data[:16]) {
			t.Fatalf("size %d: plaintext in the bucket", n)
		}
		if ok, err := s.Has(id); !ok || err != nil {
			t.Errorf("has %v %v", ok, err)
		}
		r, err := s.Open(id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("size %d: read %d bytes, %v", n, len(got), err)
		}
		// Seeks, as range requests do.
		for _, off := range []int64{0, 1, chunk - 1, chunk, chunk + 5, int64(n) - 1} {
			if off < 0 || off >= int64(n) {
				continue
			}
			if _, err := r.Seek(off, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 10)
			k, err := io.ReadFull(r, buf)
			wantN := min(10, n-int(off))
			if k != wantN || !bytes.Equal(buf[:k], data[off:off+int64(k)]) || (err != nil && !errors.Is(err, io.ErrUnexpectedEOF)) {
				t.Errorf("size %d at %d: %d bytes, %v", n, off, k, err)
			}
		}
		if end, _ := r.Seek(0, io.SeekEnd); end != int64(n) {
			t.Errorf("size %d: end %d", n, end)
		}
		_ = r.Close()
	}
	if _, _, err := s.Put(uuid.Must(uuid.NewV7()), bytes.NewReader(random(101)), 100); !errors.Is(err, attachments.ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
}

func TestS3Tampering(t *testing.T) {
	s, f := newS3(t)
	id := uuid.Must(uuid.NewV7())
	data := random(200 << 10)
	if _, _, err := s.Put(id, bytes.NewReader(data), 1<<20); err != nil {
		t.Fatal(err)
	}
	key := f.Keys()[0]
	orig := f.Get(key)
	read := func() error {
		r, err := s.Open(id)
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = io.ReadAll(r)
		return err
	}
	for name, b := range map[string][]byte{
		"flipped byte":   append(append([]byte{}, orig[:1000]...), append([]byte{orig[1000] ^ 1}, orig[1001:]...)...),
		"cut at a chunk": orig[:27+(64<<10)+16],
		"last chunk cut": orig[:len(orig)-5],
		"magic":          append([]byte("XXXX"), orig[4:]...),
	} {
		f.Set(key, b)
		if err := read(); err == nil {
			t.Errorf("%s: read without error", name)
		}
	}
	// Another file's bytes under this ID: the key is bound to the ID.
	other := uuid.Must(uuid.NewV7())
	if _, _, err := s.Put(other, bytes.NewReader(data), 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, k := range f.Keys() {
		if strings.HasSuffix(k, other.String()) {
			f.Set(key, f.Get(k))
		}
	}
	if err := read(); !errors.Is(err, attachments.ErrCorrupt) {
		t.Errorf("swapped file: %v", err)
	}
	// Another secret key can't read it.
	f.Set(key, orig)
	s2, _ := attachments.NewS3(attachments.S3Config{Endpoint: f.URL, Bucket: "files", Prefix: "linnet/att/", AccessKey: fakes3.AccessKey, SecretKey: "x"},
		[]byte(strings.Repeat("z", 48)), t.TempDir())
	if r, err := s2.Open(id); err == nil {
		if _, err := io.ReadAll(r); !errors.Is(err, attachments.ErrCorrupt) {
			t.Errorf("other key: %v", err)
		}
	}
}

func TestS3MissingWalkDelete(t *testing.T) {
	s, f := newS3(t)
	if _, err := s.Open(uuid.Must(uuid.NewV7())); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	ids := []uuid.UUID{uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())}
	for _, id := range ids {
		if _, _, err := s.Put(id, strings.NewReader("x"), 10); err != nil {
			t.Fatal(err)
		}
	}
	f.Set("linnet/att/notes.txt", []byte("not ours"))
	var seen []uuid.UUID
	if err := s.Walk(func(k uuid.UUID, mod time.Time) error { seen = append(seen, k); return nil }); err != nil || len(seen) != 2 {
		t.Errorf("walk %v %v", seen, err)
	}
	if err := s.Delete(ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ids[0]); err != nil {
		t.Errorf("deleting twice: %v", err)
	}
	if ok, _ := s.Has(ids[0]); ok {
		t.Error("still there")
	}
	if err := s.Test(); err != nil {
		t.Errorf("test: %v", err)
	}
	f.Fail("AccessDenied")
	if err := s.Test(); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("test with no access: %v", err)
	}
}

func TestSwitch(t *testing.T) {
	fsStore, err := attachments.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s3, _ := newS3(t)
	w := attachments.NewSwitch(fsStore)
	before := uuid.Must(uuid.NewV7())
	if _, _, err := w.Put(before, strings.NewReader("before"), 100); err != nil {
		t.Fatal(err)
	}
	w.Begin(s3)
	during := uuid.Must(uuid.NewV7())
	if _, _, err := w.Put(during, strings.NewReader("during"), 100); err != nil {
		t.Fatal(err)
	}
	for _, st := range []attachments.Store{fsStore, s3} {
		if ok, _ := st.Has(during); !ok {
			t.Errorf("an upload during the move isn't in %T", st)
		}
	}
	if ok, _ := s3.Has(before); ok {
		t.Error("copied before the move copied it")
	}
	// Downloads still come from the current store.
	r, err := w.Open(before)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	w.Commit()
	if w.Current() != s3 {
		t.Fatal("not switched")
	}
	if err := w.Delete(during); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s3.Has(during); ok {
		t.Error("delete missed the new store")
	}
	w.Begin(fsStore)
	w.Abort()
	if w.Current() != s3 {
		t.Error("abort changed the current store")
	}
}
