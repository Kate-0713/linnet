// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/kate-0713/linnet/internal/release"
)

// The whole in-app update, with real processes (ADR 29): v1.0.0 serves,
// an admin asks it to update, it downloads v1.1.0 from a stand-in for
// GitHub, checks it, backs up, swaps the binary and restarts into it,
// keeping the same process, port and sessions.
func TestInAppUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Linnet twice")
	}
	pub, priv, err := release.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	build := func(version, out string) []byte {
		t.Helper()
		ld := "-X main.version=" + version + " -X github.com/kate-0713/linnet/internal/release.buildKey=" + pub
		cmd := exec.CommandContext(t.Context(), "go", "build", "-ldflags", ld, "-o", out, ".") //nolint:gosec // test build
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", version, err, b)
		}
		b, err := os.ReadFile(out) //nolint:gosec // our build
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	exe := filepath.Join(dir, "bin", "linnet")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil { //nolint:gosec // a bin directory
		t.Fatal(err)
	}
	build("v1.0.0", exe)
	newBin := build("v1.1.0", filepath.Join(dir, "new"))

	asset := "linnet-linux-amd64"
	if out, _ := exec.CommandContext(t.Context(), "go", "env", "GOARCH").Output(); strings.TrimSpace(string(out)) == "arm64" {
		asset = "linnet-linux-arm64"
	}
	h := sha256.Sum256(newBin)
	sums := []byte(hex.EncodeToString(h[:]) + "  " + asset + "\n")
	key, _ := release.PrivateKey(priv)
	sig := release.Sign(key, sums)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host + "/dl/"
		switch r.URL.Path {
		case "/repos/kate-0713/linnet/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.1.0", "assets": []map[string]string{
				{"name": "SHA256SUMS", "browser_download_url": base + "SHA256SUMS"},
				{"name": "SHA256SUMS.sig", "browser_download_url": base + "SHA256SUMS.sig"},
				{"name": asset, "browser_download_url": base + asset},
			}})
		case "/dl/SHA256SUMS":
			_, _ = w.Write(sums)
		case "/dl/SHA256SUMS.sig":
			_, _ = w.Write(sig)
		case "/dl/" + asset:
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	secret := make([]byte, 48)
	_, _ = rand.Read(secret)
	srv := exec.CommandContext(t.Context(), exe, "serve") //nolint:gosec // our build
	srv.Env = append(os.Environ(),
		"LINNET_BASE_URL=http://"+addr, "LINNET_LISTEN_ADDR="+addr,
		"LINNET_DATA_DIR="+filepath.Join(dir, "data"),
		"LINNET_SECRET_KEY="+base64.StdEncoding.EncodeToString(secret),
		"LINNET_RELEASE_API="+gh.URL, "LINNET_INSTALL=")
	stderr, _ := srv.StderrPipe()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	pid := srv.Process.Pid
	defer func() {
		_ = srv.Process.Signal(syscall.SIGTERM)
		_ = srv.Wait()
	}()
	logs := make(chan string, 1000)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			logs <- sc.Text()
		}
		close(logs)
	}()
	var log strings.Builder
	token := ""
	for token == "" {
		select {
		case l, ok := <-logs:
			if !ok {
				t.Fatalf("linnet exited:\n%s", log.String())
			}
			log.WriteString(l + "\n")
			if m := regexp.MustCompile(`"setup_token":"([^"]+)"`).FindStringSubmatch(l); m != nil {
				token = m[1]
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("no setup token:\n%s", log.String())
		}
	}
	go func() {
		for range logs { //nolint:revive // drain
		}
	}()

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	csrf := ""
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://"+addr+"/api/v1"+path, r)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		resp, err := c.Do(req)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	for i := 0; ; i++ {
		resp, err := c.Get("http://" + addr + "/readyz") //nolint:noctx // a test probe
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if i > 100 {
			t.Fatalf("not listening: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	pw := "a long password for the admin"
	code, sess := call("POST", "/setup", map[string]any{"setup_token": token, "username": "admin", "display_name": "Admin",
		"password": pw, "department": map[string]string{"name": "IT", "slug": "it", "ticket_prefix": "IT"}})
	if code != 201 {
		t.Fatalf("setup: %d %v", code, sess)
	}
	csrf = sess["csrf_token"].(string)
	_, enrol := call("POST", "/auth/mfa/totp", map[string]string{"password": pw})
	otp, _ := totp.GenerateCode(enrol["secret"].(string), time.Now())
	if code, out := call("POST", "/auth/mfa/totp/confirm", map[string]string{"code": otp}); code != 200 {
		t.Fatalf("confirm TOTP: %d %v", code, out)
	}

	if code, out := call("POST", "/system/release/check", nil); code != 200 || out["can_update"] != true {
		t.Fatalf("check: %d %v", code, out)
	}
	if code, out := call("POST", "/system/update", map[string]string{"version": "v1.1.0"}); code != 202 {
		t.Fatalf("update: %d %v", code, out)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		code, out := call("GET", "/system/release", nil)
		if code == 200 && out["current"] == "v1.1.0" {
			break
		}
		if out["update_phase"] == "failed" {
			t.Fatalf("update failed: %v", out["update_error"])
		}
		if time.Now().After(deadline) {
			t.Fatalf("still %d %v", code, out)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// The same process, now running the new binary.
	if srv.ProcessState != nil || srv.Process.Pid != pid {
		t.Error("the process was replaced, not restarted in place")
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, newBin) { //nolint:gosec // our build
		t.Error("the binary wasn't replaced")
	}
	if out, err := exec.CommandContext(t.Context(), exe+".previous", "version").Output(); err != nil || strings.TrimSpace(string(out)) != "v1.0.0" { //nolint:gosec // our build
		t.Errorf("previous: %q %v", out, err)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "data", "backups", "pre-update-v1.0.0-*.tar.gz"))
	if len(backups) != 1 {
		t.Errorf("backups %v", backups)
	}
}
