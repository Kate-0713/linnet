// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kate-0713/linnet/internal/attachments"
)

var testPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR not really an image")

type testFile struct {
	name string
	data []byte
}

// upload posts a multipart message. msg nil omits the message part.
func (h *harness) upload(path string, msg any, files []testFile, hdr map[string]string) (*http.Response, map[string]any) {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if msg != nil {
		hd := textproto.MIMEHeader{}
		hd.Set("Content-Disposition", `form-data; name="message"`)
		hd.Set("Content-Type", "application/json")
		pw, _ := mw.CreatePart(hd)
		_ = json.NewEncoder(pw).Encode(msg)
	}
	for _, f := range files {
		hd := textproto.MIMEHeader{}
		hd.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "files", "filename": f.name}))
		hd.Set("Content-Type", "image/png") // a lie for most files; ignored
		pw, _ := mw.CreatePart(hd)
		_, _ = pw.Write(f.data)
	}
	_ = mw.Close()
	if hdr == nil {
		hdr = map[string]string{}
	}
	hdr["Content-Type"] = mw.FormDataContentType()
	return h.do("POST", path, buf.String(), hdr)
}

// get fetches a path without decoding, returning the raw body.
func (h *harness) get(path string, hdr map[string]string) (*http.Response, []byte) {
	h.t.Helper()
	req, _ := http.NewRequestWithContext(h.t.Context(), http.MethodGet, h.srv.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func (h *harness) storedFiles() int {
	n := 0
	_ = filepath.WalkDir(h.attDir, func(p string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(h.attDir, p)
		if err == nil && !d.IsDir() && !strings.HasPrefix(rel, "tmp"+string(filepath.Separator)) {
			n++
		}
		return nil
	})
	return n
}

func TestAttachmentsOverHTTP(t *testing.T) {
	t.Parallel()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)
	req := admin.member("req", "requester")
	tech := admin.member("tech", "technician")
	outsider := admin.member("outsider", "")
	_, body := req.do("GET", "/api/v1/departments", nil, nil)
	base := "/api/v1/departments/" + body["items"].([]any)[0].(map[string]any)["id"].(string) + "/tickets"
	resp, _ = req.do("POST", base, map[string]string{"title": "Broken screen"}, req.withCSRF())
	expect(t, resp, 201)
	msgs := base + "/1/messages"

	// Requester replies with a screenshot and no text.
	resp, body = req.upload(msgs, map[string]any{}, []testFile{{"Screen Shot 2026-12-09.png", testPNG}}, req.withCSRF())
	expect(t, resp, 201)
	atts := body["message"].(map[string]any)["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments = %v", body)
	}
	pub := atts[0].(map[string]any)
	if pub["filename"] != "Screen Shot 2026-12-09.png" || pub["content_type"] != "image/png" || pub["size"] != float64(len(testPNG)) {
		t.Errorf("attachment = %v", pub)
	}
	pubURL := base + "/1/attachments/" + pub["id"].(string)

	// Technician's internal note with a log.
	resp, body = tech.upload(msgs, map[string]any{"body_md": "server log", "visibility": "internal"},
		[]testFile{{"server.log", []byte("password=hunter2\n")}}, tech.withCSRF())
	expect(t, resp, 201)
	noteURL := base + "/1/attachments/" + body["message"].(map[string]any)["attachments"].([]any)[0].(map[string]any)["id"].(string)

	t.Run("download is a hardened attachment", func(t *testing.T) {
		resp, got := req.get(pubURL, nil)
		expect(t, resp, 200)
		if !bytes.Equal(got, testPNG) {
			t.Errorf("body = %q", got)
		}
		want := map[string]string{
			"Content-Type":            "image/png",
			"X-Content-Type-Options":  "nosniff",
			"Content-Security-Policy": "sandbox; default-src 'none'",
			"Content-Disposition":     `attachment; filename="Screen Shot 2026-12-09.png"`,
		}
		for k, v := range want {
			if got := resp.Header.Get(k); got != v {
				t.Errorf("%s = %q, want %q", k, got, v)
			}
		}
		// Revalidation and ranges work through ServeContent.
		resp, _ = req.get(pubURL, map[string]string{"If-None-Match": resp.Header.Get("ETag")})
		expect(t, resp, 304)
		resp, got = req.get(pubURL, map[string]string{"Range": "bytes=0-3"})
		expect(t, resp, 206)
		if string(got) != "\x89PNG" {
			t.Errorf("range = %q", got)
		}
	})

	t.Run("internal note files never reach the requester", func(t *testing.T) {
		resp, _ := req.get(noteURL, nil)
		expect(t, resp, 404)
		_, raw := req.get(msgs, nil)
		if strings.Contains(string(raw), "server.log") {
			t.Errorf("listing leaks the internal file: %s", raw)
		}
		resp, got := tech.get(noteURL, nil)
		expect(t, resp, 200)
		if string(got) != "password=hunter2\n" {
			t.Errorf("technician got %q", got)
		}
	})

	t.Run("outsiders and bad IDs get 404", func(t *testing.T) {
		resp, _ := outsider.get(pubURL, nil)
		expect(t, resp, 404)
		resp, _ = tech.get(base+"/1/attachments/not-a-uuid", nil)
		expect(t, resp, 404)
		resp, _ = tech.get(base+"/1/attachments/0193f3c1-0000-7000-8000-000000000000", nil)
		expect(t, resp, 404)
	})

	before := admin.storedFiles()
	rejects := []struct {
		name   string
		c      *harness
		msg    any
		files  []testFile
		hdr    map[string]string
		status int
	}{
		{"no CSRF token", req, map[string]any{}, []testFile{{"a.png", testPNG}}, map[string]string{}, 403},
		{"requester's internal note is refused before files are read", req,
			map[string]any{"visibility": "internal"}, []testFile{{"a.png", testPNG}}, req.withCSRF(), 403},
		{"HTML disguised as PNG", req, map[string]any{}, []testFile{{"a.png", []byte("<html><script>alert(1)</script>")}}, req.withCSRF(), 422},
		{"SVG", req, map[string]any{}, []testFile{{"logo.svg", []byte("<svg onload=alert(1)>")}}, req.withCSRF(), 422},
		{"good file then bad file stores neither", req, map[string]any{},
			[]testFile{{"ok.png", testPNG}, {"evil.exe", []byte("MZ")}}, req.withCSRF(), 422},
		{"message part missing", req, nil, []testFile{{"a.png", testPNG}}, req.withCSRF(), 400},
		{"unknown message field", req, map[string]any{"bogus": 1}, nil, req.withCSRF(), 400},
		{"empty message", req, map[string]any{}, nil, req.withCSRF(), 422},
		{"too many files", tech, map[string]any{},
			func() []testFile {
				fs := make([]testFile, attachments.MaxFilesPerMessage+1)
				for i := range fs {
					fs[i] = testFile{"a.png", testPNG}
				}
				return fs
			}(), tech.withCSRF(), 422},
		{"file over the size limit", tech, map[string]any{},
			[]testFile{{"huge.log", bytes.Repeat([]byte("a"), attachments.MaxFileSize+1)}}, tech.withCSRF(), 413},
	}
	_, body = req.upload(msgs, map[string]any{}, []testFile{{"a.png", []byte("<html>")}}, req.withCSRF())
	if errs, _ := body["errors"].(map[string]any); errs["files"] != "a.png: the file's content doesn't match its extension" {
		t.Errorf("mismatch error = %v", body)
	}
	for _, tt := range rejects {
		t.Run(tt.name, func(t *testing.T) {
			resp, _ := tt.c.upload(msgs, tt.msg, tt.files, tt.hdr)
			expect(t, resp, tt.status)
			if n := admin.storedFiles(); n != before {
				t.Errorf("stored files %d -> %d", before, n)
			}
		})
	}

	t.Run("non-ASCII filenames", func(t *testing.T) {
		resp, body := req.upload(msgs, map[string]any{"body_md": "CV"}, []testFile{{"Résumé \"final\".pdf", []byte("%PDF-1.7\n")}}, req.withCSRF())
		expect(t, resp, 201)
		a := body["message"].(map[string]any)["attachments"].([]any)[0].(map[string]any)
		if a["filename"] != "Résumé final.pdf" {
			t.Errorf("filename = %v", a["filename"])
		}
		resp, _ = req.get(base+"/1/attachments/"+a["id"].(string), nil)
		cd := resp.Header.Get("Content-Disposition")
		_, params, err := mime.ParseMediaType(cd)
		if err != nil || params["filename"] != "Résumé final.pdf" || !strings.Contains(cd, `filename="R_sum_ final.pdf"`) {
			t.Errorf("Content-Disposition = %q (%v, %v)", cd, params, err)
		}
	})

	t.Run("JSON messages still work", func(t *testing.T) {
		resp, body := req.do("POST", msgs, map[string]string{"body_md": "thanks"}, req.withCSRF())
		expect(t, resp, 201)
		if a, _ := body["message"].(map[string]any)["attachments"].([]any); len(a) != 0 {
			t.Errorf("attachments = %v", a)
		}
	})
}
