// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	pngHead  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	pdfHead  = []byte("%PDF-1.7\n")
	zipHead  = []byte("PK\x03\x04\x14\x00\x06\x00")
	htmlHead = []byte("<!DOCTYPE html><html><script>alert(1)</script>")
	oleHead  = []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1\x00\x00\x00\x00")
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		head []byte
		want string
		err  error
	}{
		{"screenshot.png", pngHead, "image/png", nil},
		{"SCAN.PDF", pdfHead, "application/pdf", nil},
		{"report.docx", zipHead, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", nil},
		{"logs.zip", zipHead, "application/zip", nil},
		{"app.log", []byte("2026-12-08 ERROR something broke\n"), "text/plain; charset=utf-8", nil},
		{"data.json", []byte(`{"a":1}`), "application/json", nil},
		{"mail.msg", oleHead, "application/vnd.ms-outlook", nil},
		{"empty.txt", nil, "text/plain; charset=utf-8", nil},
		// Disguised files are refused.
		{"innocent.png", htmlHead, "", ErrContentMismatch},
		{"invoice.pdf", htmlHead, "", ErrContentMismatch},
		{"notes.txt", pngHead, "", ErrContentMismatch},
		{"report.docx", pdfHead, "", ErrContentMismatch},
		// Types that can run in a browser or on a machine aren't allowed.
		{"page.html", htmlHead, "", ErrTypeNotAllowed},
		{"logo.svg", []byte("<svg onload=alert(1)>"), "", ErrTypeNotAllowed},
		{"setup.exe", []byte("MZ"), "", ErrTypeNotAllowed},
		{"run.ps1", []byte("Get-Process"), "", ErrTypeNotAllowed},
		{"macro.docm", zipHead, "", ErrTypeNotAllowed},
		{"noextension", pngHead, "", ErrTypeNotAllowed},
		{"screenshot.png.exe", []byte("MZ"), "", ErrTypeNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Classify(tt.name, tt.head)
			if !errors.Is(err, tt.err) || got != tt.want {
				t.Errorf("Classify = %q, %v; want %q, %v", got, err, tt.want, tt.err)
			}
		})
	}
}

func TestCleanFilename(t *testing.T) {
	long := strings.Repeat("é", 150) + ".pdf"
	tests := map[string]string{
		"report.pdf":                  "report.pdf",
		"../../etc/passwd.txt":        "passwd.txt",
		`C:\Users\kate\Desktop\a.png`: "a.png",
		"evil\x00name.txt":            "evilname.txt",
		"inv\u202eexe.pdf":            "invexe.pdf", // right-to-left override stripped
		`quote".txt`:                  "quote.txt",
		"  spaced.txt  ":              "spaced.txt",
		".hidden.txt":                 "hidden.txt",
		"...":                         "file",
		"":                            "file",
		"\xff\xfebad-utf8.txt":        "bad-utf8.txt",
		"Résumé — Kate O'Grady.docx":  "Résumé — Kate O'Grady.docx",
	}
	for in, want := range tests {
		if got := CleanFilename(in); got != want {
			t.Errorf("CleanFilename(%q) = %q, want %q", in, got, want)
		}
	}
	got := CleanFilename(long)
	if len(got) > MaxFilenameLen || !strings.HasSuffix(got, ".pdf") {
		t.Errorf("long name -> %q (%d bytes)", got, len(got))
	}
}

func TestFSStore(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := uuid.Must(uuid.NewV7())
	data := []byte("hello attachment")

	n, sum, err := st.Put(key, bytes.NewReader(data), 1024)
	want := sha256.Sum256(data)
	if err != nil || n != int64(len(data)) || !bytes.Equal(sum, want[:]) {
		t.Fatalf("Put = %d, %x, %v", n, sum, err)
	}
	f, err := st.Open(key)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	_ = f.Close()
	if !bytes.Equal(got, data) {
		t.Errorf("read back %q", got)
	}

	t.Run("too large leaves nothing behind", func(t *testing.T) {
		big := uuid.Must(uuid.NewV7())
		if _, _, err := st.Put(big, bytes.NewReader(make([]byte, 2048)), 1024); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err = %v", err)
		}
		if _, err := st.Open(big); err == nil {
			t.Error("oversized file stored")
		}
		if entries, _ := os.ReadDir(filepath.Join(dir, "tmp")); len(entries) != 0 {
			t.Errorf("temp files left: %v", entries)
		}
	})

	t.Run("walk, delete", func(t *testing.T) {
		var seen []uuid.UUID
		_ = os.WriteFile(filepath.Join(dir, "README"), []byte("not ours"), 0o600)
		if err := st.Walk(func(k uuid.UUID, _ time.Time) error { seen = append(seen, k); return nil }); err != nil {
			t.Fatal(err)
		}
		if len(seen) != 1 || seen[0] != key {
			t.Errorf("walk = %v", seen)
		}
		if err := st.Delete(key); err != nil {
			t.Fatal(err)
		}
		if err := st.Delete(key); err != nil {
			t.Errorf("deleting twice: %v", err)
		}
	})

	t.Run("purge stale temp files", func(t *testing.T) {
		stale := filepath.Join(dir, "tmp", "upload-stale")
		_ = os.WriteFile(stale, []byte("x"), 0o600)
		old := time.Now().Add(-2 * time.Hour)
		_ = os.Chtimes(stale, old, old)
		fresh := filepath.Join(dir, "tmp", "upload-fresh")
		_ = os.WriteFile(fresh, []byte("x"), 0o600)
		if n, err := st.PurgeTemp(time.Hour); err != nil || n != 1 {
			t.Fatalf("purged %d, %v", n, err)
		}
		if _, err := os.Stat(fresh); err != nil {
			t.Error("in-progress upload removed")
		}
	})
}
