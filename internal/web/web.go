// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package web serves the Svelte UI, built into dist/ by `make web` and
// embedded in the binary.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

//go:embed all:dist
var dist embed.FS

// fallbackPage is the SPA entry point the static adapter writes; every
// path that isn't a file gets it, and the app routes in the browser.
const fallbackPage = "200.html"

// Handler serves the UI.
type Handler struct {
	files    fs.FS
	fallback []byte
	csp      string
}

// New returns the embedded UI's handler.
func New() (*Handler, error) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, err
	}
	return NewFromFS(sub)
}

// NewFromFS serves a UI build from files (tests).
func NewFromFS(files fs.FS) (*Handler, error) {
	h := &Handler{files: files}
	b, err := fs.ReadFile(files, fallbackPage)
	if err == nil {
		h.fallback = b
		h.csp = policy(b)
	}
	return h, nil
}

// Built reports whether a UI build is embedded.
func (h *Handler) Built() bool { return h.fallback != nil }

var inlineScript = regexp.MustCompile(`(?is)<script(\s[^>]*)?>(.*?)</script>`)

// policy builds the Content-Security-Policy for the app page. Scripts are
// limited to this origin plus the page's own inline bootstrap scripts, by
// hash, computed from the build actually embedded. Inline styles are
// allowed: the menu and dialog components position themselves with them,
// and style injection is far less dangerous than script.
func policy(page []byte) string {
	hashes := []string{"'self'"}
	for _, m := range inlineScript.FindAllSubmatch(page, -1) {
		if bytes.Contains(bytes.ToLower(m[1]), []byte("src=")) {
			continue
		}
		sum := sha256.Sum256(m[2])
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return strings.Join([]string{
		"default-src 'self'",
		"script-src " + strings.Join(hashes, " "),
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:",
		"font-src 'self'",
		"connect-src 'self'",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "same-origin")
	hd.Set("X-Frame-Options", "DENY")

	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name != "" && name != fallbackPage {
		if st, err := fs.Stat(h.files, name); err == nil && !st.IsDir() {
			if strings.HasPrefix(name, "_app/immutable/") {
				// Content-hashed file names: cache forever.
				hd.Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				hd.Set("Cache-Control", "no-cache")
			}
			f, err := h.files.Open(name)
			if err != nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			defer f.Close()
			http.ServeContent(w, r, name, time.Time{}, f.(readSeeker))
			return
		}
		// A missing asset is a 404, not the app: a stale tab asking for an
		// old bundle should fail loudly, not get HTML as JavaScript.
		if strings.HasPrefix(name, "_app/") || path.Ext(name) != "" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
	}
	if h.fallback == nil {
		hd.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("This build of Linnet has no web UI. Build it with `make web` and rebuild, or use the API at /api/v1.\n"))
		return
	}
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-cache")
	hd.Set("Content-Security-Policy", h.csp)
	hd.Set("Cross-Origin-Opener-Policy", "same-origin")
	_, _ = w.Write(h.fallback)
}

type readSeeker interface {
	Read(p []byte) (int, error)
	Seek(offset int64, whence int) (int64, error)
}
