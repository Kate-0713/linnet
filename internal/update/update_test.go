// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package update_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kate-0713/linnet/internal/release"
	"github.com/kate-0713/linnet/internal/update"
)

// A fake GitHub with one release, v1.1.0, whose "binary" is a script that
// prints its version.
type fixture struct {
	srv       *httptest.Server
	pub       string
	binary    []byte
	sums, sig []byte
	redirect  string // send the binary's download here instead
	latest    string
}

func script(version string) []byte { return []byte("#!/bin/sh\necho " + version + "\n") }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, priv, err := release.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{pub: pub, binary: script("v1.1.0"), latest: "v1.1.0"}
	f.sign(priv)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host + "/dl/"
		switch r.URL.Path {
		case "/repos/kate-0713/linnet/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": f.latest, "html_url": "https://github.com/kate-0713/linnet/releases/tag/" + f.latest,
				"assets": []map[string]string{
					{"name": "SHA256SUMS", "browser_download_url": base + "SHA256SUMS"},
					{"name": "SHA256SUMS.sig", "browser_download_url": base + "SHA256SUMS.sig"},
					{"name": "linnet-linux-amd64", "browser_download_url": base + "linnet-linux-amd64"},
				},
			})
		case "/dl/SHA256SUMS":
			_, _ = w.Write(f.sums)
		case "/dl/SHA256SUMS.sig":
			_, _ = w.Write(f.sig)
		case "/dl/linnet-linux-amd64":
			if f.redirect != "" {
				http.Redirect(w, r, f.redirect, http.StatusFound)
				return
			}
			_, _ = w.Write(f.binary)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) sign(priv string) {
	h := sha256.Sum256(f.binary)
	f.sums = []byte(hex.EncodeToString(h[:]) + "  linnet-linux-amd64\n")
	k, _ := release.PrivateKey(priv)
	f.sig = release.Sign(k, f.sums)
}

type install struct {
	u        *update.Updater
	exe      string
	data     string
	restarts chan struct{}
}

func (f *fixture) install(t *testing.T, current string) *install {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "linnet")
	if err := os.WriteFile(exe, script(current), 0o755); err != nil { //nolint:gosec // a test executable
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	checker := release.NewChecker(current, func(context.Context) (bool, error) { return true, nil }, log)
	checker.API = f.srv.URL
	in := &install{exe: exe, data: filepath.Join(dir, "data"), restarts: make(chan struct{}, 1)}
	in.u = update.New(current, checker, in.data,
		func(_ context.Context, w io.Writer) error { _, err := io.WriteString(w, "backup"); return err },
		func() { in.restarts <- struct{}{} }, log)
	in.u.Exe, in.u.Install, in.u.GOOS, in.u.GOARCH = exe, "", "linux", "amd64"
	in.u.Keys = []string{f.pub}
	host, _ := url.Parse(f.srv.URL)
	in.u.Hosts = []string{host.Host}
	in.u.AllowHTTPForTests()
	return in
}

// wait returns the final state: restarting (and restarted) or failed.
func (in *install) wait(t *testing.T) update.State {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := in.u.State()
		if st.Phase == update.PhaseFailed {
			return st
		}
		select {
		case <-in.restarts:
			return in.u.State()
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatal("update didn't finish")
	return update.State{}
}

func TestUpdate(t *testing.T) {
	f := newFixture(t)
	in := f.install(t, "v1.0.0")
	if b := in.u.Blocker(); b != "" {
		t.Fatalf("blocker: %s", b)
	}
	if err := in.u.Start("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	if err := in.u.Start("v1.1.0"); !errors.Is(err, update.ErrBusy) {
		t.Errorf("second start: %v", err)
	}
	if st := in.wait(t); st.Phase != update.PhaseRestarting {
		t.Fatalf("state %+v", st)
	}
	if b, _ := os.ReadFile(in.exe); string(b) != string(f.binary) {
		t.Errorf("binary %q", b)
	}
	if b, _ := os.ReadFile(in.exe + ".previous"); string(b) != string(script("v1.0.0")) {
		t.Errorf("previous %q", b)
	}
	if fi, err := os.Stat(in.exe); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("mode %v %v", fi, err)
	}
	backups, _ := filepath.Glob(filepath.Join(in.data, "backups", "pre-update-v1.0.0-*.tar.gz"))
	if len(backups) != 1 {
		t.Errorf("backups %v", backups)
	} else if fi, _ := os.Stat(backups[0]); fi.Mode().Perm() != 0o600 {
		t.Errorf("backup mode %v", fi.Mode())
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(in.exe), ".linnet-*"))
	if len(leftovers) != 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}
}

func TestUpdateRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *fixture)
		start string
		want  string
	}{
		{"not the latest", nil, "v1.0.5", "isn't the latest release"},
		{"bad signature", func(f *fixture) { f.sig = []byte("AAAA\n") }, "v1.1.0", "signature doesn't match"},
		{"signed by someone else", func(f *fixture) {
			_, other, _ := release.GenerateKey()
			f.sign(other)
		}, "v1.1.0", "signature doesn't match"},
		{"binary swapped", func(f *fixture) { f.binary = script("v6.6.6") }, "v1.1.0", "doesn't match SHA256SUMS"},
		{"redirected off GitHub", func(f *fixture) { f.redirect = "https://evil.example/linnet" }, "v1.1.0", "isn't GitHub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.setup != nil {
				tc.setup(f)
			}
			in := f.install(t, "v1.0.0")
			if err := in.u.Start(tc.start); err != nil {
				t.Fatal(err)
			}
			st := in.wait(t)
			if st.Phase != update.PhaseFailed || !strings.Contains(st.Err, tc.want) {
				t.Errorf("state %+v, want failure %q", st, tc.want)
			}
			if b, _ := os.ReadFile(in.exe); string(b) != string(script("v1.0.0")) {
				t.Error("the binary changed")
			}
			// The backup comes after every check.
			if entries, _ := os.ReadDir(filepath.Join(in.data, "backups")); len(entries) != 0 {
				t.Error("backup taken before the checks passed")
			}
			// A failed update can be retried.
			if err := in.u.Start(tc.start); err != nil {
				t.Errorf("retry: %v", err)
			}
			in.wait(t)
		})
	}
}

func TestUpdateReportsWrongVersionInside(t *testing.T) {
	f := newFixture(t)
	pub, priv, _ := release.GenerateKey()
	f.pub = pub
	f.binary = script("v1.0.9")
	f.sign(priv)
	in := f.install(t, "v1.0.0")
	if err := in.u.Start("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	if st := in.wait(t); st.Phase != update.PhaseFailed || !strings.Contains(st.Err, `reports "v1.0.9"`) {
		t.Errorf("state %+v", st)
	}
}

func TestBlockers(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name string
		mod  func(u *update.Updater)
		want string
	}{
		{"container", func(u *update.Updater) { u.Install = "container" }, "container"},
		{"platform", func(u *update.Updater) { u.GOOS = "darwin" }, "no release binary for darwin/amd64"},
		{"no keys", func(u *update.Updater) { u.Keys = nil }, "no release key"},
		{"nix", func(u *update.Updater) { u.Exe = "/nix/store/abc-linnet/bin/linnet" }, "Nix"},
		{"dev build", func(u *update.Updater) { u.Current = "v1.0.0-3-gabcdef" }, "Development builds"},
		{"read-only", func(u *update.Updater) { u.Exe = "/proc/linnet" }, "isn't writable"},
	} {
		in := f.install(t, "v1.0.0")
		tc.mod(in.u)
		if b := in.u.Blocker(); !strings.Contains(b, tc.want) {
			t.Errorf("%s: %q", tc.name, b)
		}
		if err := in.u.Start("v1.1.0"); err == nil {
			t.Errorf("%s: started", tc.name)
		}
	}
}
