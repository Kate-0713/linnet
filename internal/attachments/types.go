// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package attachments stores uploaded files and decides which are allowed.
package attachments

import (
	"errors"
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits. Generous for screenshots, logs and documents; small enough that
// a burst of uploads can't fill a modest disk.
const (
	MaxFileSize        = 25 << 20 // 25 MiB per file
	MaxFilesPerMessage = 10
	MaxFilenameLen     = 200
)

// kind describes an allowed extension: the type it is stored and served
// as, and the types http.DetectContentType may report for genuine files.
type kind struct {
	contentType string
	sniffed     []string // prefixes of acceptable sniffed types
}

var (
	textSniff   = []string{"text/plain"}
	zipSniff    = []string{"application/zip"}
	binarySniff = []string{"application/octet-stream"}
)

// allowed is the extension allowlist. Deliberately absent: anything a
// browser may run or render as a page (html, svg, xml, js), executables
// and scripts, and macro-enabled Office formats.
var allowed = map[string]kind{
	".png":  {"image/png", []string{"image/png"}},
	".jpg":  {"image/jpeg", []string{"image/jpeg"}},
	".jpeg": {"image/jpeg", []string{"image/jpeg"}},
	".gif":  {"image/gif", []string{"image/gif"}},
	".webp": {"image/webp", []string{"image/webp"}},
	".pdf":  {"application/pdf", []string{"application/pdf"}},
	".txt":  {"text/plain; charset=utf-8", textSniff},
	".log":  {"text/plain; charset=utf-8", textSniff},
	".md":   {"text/plain; charset=utf-8", textSniff},
	".csv":  {"text/csv; charset=utf-8", textSniff},
	".json": {"application/json", textSniff},
	".eml":  {"message/rfc822", textSniff},
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", zipSniff},
	".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", zipSniff},
	".pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", zipSniff},
	".odt":  {"application/vnd.oasis.opendocument.text", zipSniff},
	".ods":  {"application/vnd.oasis.opendocument.spreadsheet", zipSniff},
	".odp":  {"application/vnd.oasis.opendocument.presentation", zipSniff},
	".zip":  {"application/zip", zipSniff},
	// Outlook messages are OLE compound files, which sniff as generic binary.
	".msg": {"application/vnd.ms-outlook", binarySniff},
}

var (
	// ErrTypeNotAllowed means the extension isn't on the allowlist.
	ErrTypeNotAllowed = errors.New("attachments: file type not allowed")
	// ErrContentMismatch means the bytes don't look like the extension says.
	ErrContentMismatch = errors.New("attachments: file content doesn't match its extension")
)

// AllowedExtensions lists the allowlist, for error messages and the UI.
func AllowedExtensions() []string {
	out := make([]string, 0, len(allowed))
	for ext := range allowed {
		out = append(out, ext)
	}
	return out
}

// Classify checks a file against the allowlist using its name and its
// first bytes (up to 512), and returns the content type to store and serve.
func Classify(filename string, head []byte) (string, error) {
	ext := strings.ToLower(path.Ext(filename))
	k, ok := allowed[ext]
	if !ok {
		return "", ErrTypeNotAllowed
	}
	if len(head) == 0 {
		return k.contentType, nil // empty files are harmless
	}
	sniffed := http.DetectContentType(head)
	for _, want := range k.sniffed {
		if strings.HasPrefix(sniffed, want) {
			return k.contentType, nil
		}
	}
	return "", ErrContentMismatch
}

// CleanFilename makes a client-supplied name safe to store and show: no
// directories, no control or bidirectional-override characters, valid
// UTF-8, at most MaxFilenameLen bytes, extension kept.
func CleanFilename(name string) string {
	name = strings.ToValidUTF8(name, "")
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == '"':
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(strings.Trim(name, ". "))
	if len(name) > MaxFilenameLen {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		base := name[:MaxFilenameLen-len(ext)]
		for !utf8.ValidString(base) {
			base = base[:len(base)-1]
		}
		name = base + ext
	}
	if name == "" || strings.HasPrefix(name, ".") {
		name = "file" + name
	}
	return name
}
