// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kate-0713/linnet/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func envOnly(dataDir string) func(string) (string, bool) {
	// Deliberately no base URL or secret key.
	return func(k string) (string, bool) {
		if k == "LINNET_DATA_DIR" {
			return dataDir, true
		}
		return "", false
	}
}

func newDataDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	db, err := store.Open(context.Background(), dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBackupAndRestoreCommands(t *testing.T) {
	ctx := context.Background()
	src := newDataDir(t)
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	if err := runBackup(ctx, []string{out}, envOnly(src), io.Discard, quiet); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("backup file mode %v, want 0600", fi.Mode().Perm())
	}
	// Never overwrites.
	if err := runBackup(ctx, []string{out}, envOnly(src), io.Discard, quiet); err == nil {
		t.Fatal("backup overwrote an existing file")
	}
	if fi2, _ := os.Stat(out); fi2.Size() != fi.Size() {
		t.Fatal("a refused backup changed the existing file")
	}

	// Into an empty directory, then refused over existing data without --force.
	dst := filepath.Join(t.TempDir(), "data")
	if err := runRestore(ctx, []string{out}, envOnly(dst), nil, quiet); err != nil {
		t.Fatal(err)
	}
	err = runRestore(ctx, []string{out}, envOnly(dst), nil, quiet)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("restore over data without --force = %v", err)
	}
	if err := runRestore(ctx, []string{"--force", out}, envOnly(dst), nil, quiet); err != nil {
		t.Fatal(err)
	}

	// Through a pipe.
	var buf bytes.Buffer
	if err := runBackup(ctx, []string{"-"}, envOnly(src), &buf, quiet); err != nil {
		t.Fatal(err)
	}
	if err := runRestore(ctx, []string{"-"}, envOnly(filepath.Join(t.TempDir(), "d")), &buf, quiet); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRemovesPartialFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	// No database in this data directory.
	if err := runBackup(context.Background(), []string{out}, envOnly(t.TempDir()), io.Discard, quiet); err == nil {
		t.Fatal("backup of an empty directory succeeded")
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a failed backup left its file behind")
	}
}

func TestReadyURL(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{":8080", "http://127.0.0.1:8080/readyz"},
		{"0.0.0.0:80", "http://127.0.0.1:80/readyz"},
		{"[::]:8080", "http://[::1]:8080/readyz"},
		{"10.0.0.5:9000", "http://10.0.0.5:9000/readyz"},
		{"localhost:8080", "http://localhost:8080/readyz"},
	} {
		if got, err := readyURL(tc.listen); err != nil || got != tc.want {
			t.Errorf("readyURL(%q) = %q, %v; want %q", tc.listen, got, err, tc.want)
		}
	}
	if _, err := readyURL("8080"); err == nil {
		t.Error("readyURL accepted an address with no port")
	}
}

func TestHealthcheck(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	env := func(k string) (string, bool) { return addr, k == "LINNET_LISTEN_ADDR" }
	if err := runHealthcheck(context.Background(), env); err != nil {
		t.Fatalf("healthy server: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := runHealthcheck(context.Background(), env); err == nil {
		t.Fatal("an unready server passed the health check")
	}
	srv.Close()
	if err := runHealthcheck(context.Background(), env); err == nil {
		t.Fatal("a stopped server passed the health check")
	}
}
