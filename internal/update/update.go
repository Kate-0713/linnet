// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package update installs a newer release over the running binary, when a
// system admin asks (ADR 29). It never starts on its own.
//
// The steps: fetch the latest release; download SHA256SUMS and its
// signature and check the signature against the keys built in; download
// the binary for this platform and check its hash; run it to check it
// reports the expected version; take a backup into the data directory;
// keep the current binary as <name>.previous; move the new one into
// place; restart into it.
package update

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kate-0713/linnet/internal/release"
)

// Limits on downloads.
const (
	maxBinary = 200 << 20
	maxSmall  = 64 << 10
	// keepBackups is how many pre-update backups are kept.
	keepBackups = 2
)

// Phases of an update, for the UI.
const (
	PhaseIdle        = "idle"
	PhaseDownloading = "downloading"
	PhaseBackingUp   = "backing_up"
	PhaseInstalling  = "installing"
	PhaseRestarting  = "restarting"
	PhaseFailed      = "failed"
)

// ErrBusy means an update is already running.
var ErrBusy = errors.New("update: already running")

// ErrNotLatest means the requested version isn't the latest release.
var ErrNotLatest = errors.New("update: that isn't the latest release")

// Updater installs releases over the running binary.
type Updater struct {
	Current string
	Checker *release.Checker
	Keys    []string
	// Exe is the running binary's path (symlinks resolved).
	Exe string
	// Install is LINNET_INSTALL: "container" in the image.
	Install string
	DataDir string
	// Backup writes a backup archive (backup.Create).
	Backup func(ctx context.Context, w io.Writer) error
	// Restart is called once the new binary is in place; it shuts the
	// server down and starts the new binary in its place.
	Restart func()
	Client  *http.Client
	// Hosts that downloads may come from (GitHub's, by default).
	Hosts  []string
	Log    *slog.Logger
	GOOS   string
	GOARCH string
	// allowHTTP lets tests download from a plain-HTTP server.
	allowHTTP bool

	mu    sync.Mutex
	phase string
	err   string
	to    string
}

// New returns an Updater for the running binary.
func New(current string, checker *release.Checker, dataDir string, backup func(context.Context, io.Writer) error, restart func(), log *slog.Logger) *Updater {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		exe = ""
	}
	u := &Updater{
		Current: current, Checker: checker, Keys: release.PublicKeys, Exe: exe,
		Install: os.Getenv("LINNET_INSTALL"), DataDir: dataDir, Backup: backup, Restart: restart, Log: log,
		Hosts: []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"},
		GOOS:  runtime.GOOS, GOARCH: runtime.GOARCH, phase: PhaseIdle,
	}
	u.Client = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: u.redirect}
	return u
}

func (u *Updater) allowed(raw string) bool {
	p, err := url.Parse(raw)
	if err != nil || p.User != nil {
		return false
	}
	switch {
	case p.Scheme == "https":
		return slices.Contains(u.Hosts, p.Hostname())
	case p.Scheme == "http" && u.allowHTTP:
		return slices.Contains(u.Hosts, p.Host) // tests: host:port
	}
	return false
}

func (u *Updater) redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if !u.allowed(req.URL.String()) {
		return fmt.Errorf("redirected to %s, which isn't GitHub", req.URL.Host)
	}
	return nil
}

// UseMirror makes downloads come from the host serving the releases API
// (LINNET_RELEASE_API): a mirror, or the tests' stand-in for GitHub.
// Signatures are checked all the same.
func (u *Updater) UseMirror(api string) {
	p, err := url.Parse(api)
	if err != nil || p.Host == "" {
		return
	}
	if p.Scheme == "http" {
		u.Hosts, u.allowHTTP = []string{p.Host}, true
		return
	}
	u.Hosts = []string{p.Hostname()}
}

// Asset is this platform's binary's name.
func (u *Updater) Asset() string { return "linnet-" + u.GOOS + "-" + u.GOARCH }

// Blocker says why this install can't update itself, or "" if it can.
func (u *Updater) Blocker() string {
	switch {
	case u.Install == "container":
		return "Linnet runs in a container: pull the new image instead."
	case u.GOOS != "linux" || (u.GOARCH != "amd64" && u.GOARCH != "arm64"):
		return "There's no release binary for " + u.GOOS + "/" + u.GOARCH + "."
	case len(u.Keys) == 0:
		return "This build has no release key, so it can't check a download."
	case u.Exe == "":
		return "Linnet can't tell where its binary is."
	case strings.HasPrefix(u.Exe, "/nix/store/"):
		return "Linnet was installed by Nix: update it in your configuration."
	}
	if _, ok := release.ParseVersion(u.Current); !ok {
		return "Development builds can't be updated from the app."
	}
	if err := writable(filepath.Dir(u.Exe)); err != nil {
		return "Linnet can't replace its binary: " + filepath.Dir(u.Exe) + " isn't writable by the account it runs as."
	}
	return ""
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".linnet-write-test-")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// State is the current update, for the UI.
type State struct {
	Phase string
	To    string
	Err   string
}

// State returns where an update is.
func (u *Updater) State() State {
	u.mu.Lock()
	defer u.mu.Unlock()
	return State{Phase: u.phase, To: u.to, Err: u.err}
}

func (u *Updater) set(phase string) {
	u.mu.Lock()
	u.phase = phase
	u.mu.Unlock()
}

// Start begins installing version, which must be the latest release and
// newer than this one. It returns once the update has started; State
// follows it. On success the process restarts.
func (u *Updater) Start(version string) error {
	if b := u.Blocker(); b != "" {
		return errors.New(b)
	}
	u.mu.Lock()
	if u.phase != PhaseIdle && u.phase != PhaseFailed {
		u.mu.Unlock()
		return ErrBusy
	}
	u.phase, u.to, u.err = PhaseDownloading, version, ""
	u.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if err := u.run(ctx, version); err != nil {
			u.Log.Error("update failed", "to", version, "err", err)
			u.mu.Lock()
			u.phase, u.err = PhaseFailed, err.Error()
			u.mu.Unlock()
			return
		}
		u.set(PhaseRestarting)
		u.Log.Info("update installed: restarting", "from", u.Current, "to", version)
		// Give the UI a moment to see "restarting".
		time.Sleep(time.Second)
		u.Restart()
	}()
	return nil
}

func (u *Updater) run(ctx context.Context, version string) error {
	if err := u.Checker.Check(ctx); err != nil {
		return fmt.Errorf("check for releases: %w", err)
	}
	st := u.Checker.Status()
	if st.Latest == nil || st.Latest.Version.String() != version {
		return ErrNotLatest
	}
	if !st.UpdateAvailable() {
		return errors.New("that release isn't newer than this one")
	}
	assets := st.Latest.Assets
	asset := u.Asset()
	for _, n := range []string{"SHA256SUMS", "SHA256SUMS.sig", asset} {
		if !u.allowed(assets[n]) {
			return fmt.Errorf("the release has no %s on GitHub", n)
		}
	}

	sums, err := u.get(ctx, assets["SHA256SUMS"], maxSmall)
	if err != nil {
		return err
	}
	sig, err := u.get(ctx, assets["SHA256SUMS.sig"], maxSmall)
	if err != nil {
		return err
	}
	if err := release.Verify(u.Keys, sums, sig); err != nil {
		return fmt.Errorf("SHA256SUMS: %w", err)
	}
	table, err := release.Sums(sums)
	if err != nil {
		return err
	}
	want, ok := table[asset]
	if !ok {
		return fmt.Errorf("SHA256SUMS doesn't list %s", asset)
	}

	dir := filepath.Dir(u.Exe)
	tmp, err := os.CreateTemp(dir, ".linnet-update-")
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	tmpName := tmp.Name()
	installed := false
	defer func() {
		if !installed {
			_ = os.Remove(tmpName)
		}
	}()
	h := sha256.New()
	if err := u.download(ctx, assets[asset], io.MultiWriter(tmp, h)); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), want) != 1 {
		return fmt.Errorf("%s doesn't match SHA256SUMS", asset)
	}
	if err := os.Chmod(tmpName, 0o755); err != nil { //nolint:gosec // an executable
		return err
	}
	out, err := exec.CommandContext(ctx, tmpName, "version").Output() //nolint:gosec // verified above
	if err != nil {
		return fmt.Errorf("the new binary doesn't run here: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != version {
		return fmt.Errorf("the new binary reports %q, not %s", got, version)
	}

	u.set(PhaseBackingUp)
	if err := u.backup(ctx); err != nil {
		return fmt.Errorf("backup before updating: %w", err)
	}

	u.set(PhaseInstalling)
	if fi, err := os.Stat(u.Exe); err == nil {
		_ = os.Chmod(tmpName, fi.Mode().Perm())
	}
	prev := u.Exe + ".previous"
	_ = os.Remove(prev)
	if err := os.Link(u.Exe, prev); err != nil {
		// Hard links fail across some filesystems: copy instead.
		if err := copyFile(u.Exe, prev); err != nil {
			return fmt.Errorf("keep the current binary: %w", err)
		}
	}
	// rename is atomic: the path always holds a complete binary.
	if err := os.Rename(tmpName, u.Exe); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	installed = true
	return nil
}

func (u *Updater) get(ctx context.Context, raw string, limit int64) ([]byte, error) {
	var b strings.Builder
	if err := u.fetch(ctx, raw, &b, limit); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func (u *Updater) download(ctx context.Context, raw string, w io.Writer) error {
	return u.fetch(ctx, raw, w, maxBinary)
}

func (u *Updater) fetch(ctx context.Context, raw string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "linnet/"+u.Current)
	resp, err := u.Client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", path(raw), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: GitHub answered %d", path(raw), resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("download %s: %w", path(raw), err)
	}
	if n > limit {
		return fmt.Errorf("download %s: larger than expected", path(raw))
	}
	return nil
}

func path(raw string) string {
	if p, err := url.Parse(raw); err == nil {
		return filepath.Base(p.Path)
	}
	return raw
}

// backup writes <data>/backups/pre-update-<from>-<time>.tar.gz, keeping
// the newest few.
func (u *Updater) backup(ctx context.Context) error {
	dir := filepath.Join(u.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := filepath.Join(dir, "pre-update-"+u.Current+"-"+time.Now().UTC().Format("20060102T150405Z")+".tar.gz")
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // our own name
	if err != nil {
		return err
	}
	err = u.Backup(ctx, f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	old, _ := filepath.Glob(filepath.Join(dir, "pre-update-*.tar.gz"))
	sort.SliceStable(old, func(i, j int) bool { return modTime(old[i]).Before(modTime(old[j])) })
	for len(old) > keepBackups {
		_ = os.Remove(old[0])
		old = old[1:]
	}
	u.Log.Info("pre-update backup written", "file", name)
	return nil
}

func modTime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // our own binary
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) //nolint:gosec // an executable
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
