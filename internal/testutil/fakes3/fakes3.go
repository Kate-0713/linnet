// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fakes3 is just enough of S3 for tests: one bucket, PUT, HEAD,
// GET (with ranges), list (V2) and DELETE of objects, with the access key
// checked but not the signature.
package fakes3

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// AccessKey is the only access key accepted.
const AccessKey = "AKIATEST"

// Server is a fake S3 endpoint at URL.
type Server struct {
	*httptest.Server
	Bucket string

	mu      sync.Mutex
	objects map[string][]byte
	fail    string
	gets    int
}

// New starts a fake with one bucket.
func New(t *testing.T, bucket string) *Server {
	t.Helper()
	f := &Server{objects: map[string][]byte{}, Bucket: bucket}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

// Fail makes every request answer this S3 error code ("" to stop).
func (f *Server) Fail(code string) { f.mu.Lock(); f.fail = code; f.mu.Unlock() }

// Keys lists the stored objects.
func (f *Server) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Get returns an object's bytes.
func (f *Server) Get(key string) []byte { f.mu.Lock(); defer f.mu.Unlock(); return f.objects[key] }

// Set replaces an object's bytes (tampering tests).
func (f *Server) Set(key string, b []byte) { f.mu.Lock(); f.objects[key] = b; f.mu.Unlock() }

// Gets counts object downloads.
func (f *Server) Gets() int { f.mu.Lock(); defer f.mu.Unlock(); return f.gets }

func s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>`+code+`</Code><Message>`+code+` (fake)</Message></Error>`)
}

var lastModified = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func (f *Server) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(r.Header.Get("Authorization"), "Credential="+AccessKey+"/") {
		s3Error(w, http.StatusForbidden, "InvalidAccessKeyId")
		return
	}
	if f.fail != "" {
		s3Error(w, http.StatusForbidden, f.fail)
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != f.Bucket {
		s3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	switch {
	case r.Method == http.MethodPut && key != "":
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
			body = unchunk(body)
		}
		f.objects[key] = body
		w.Header().Set("ETag", `"`+strconv.Itoa(len(body))+`"`)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && key != "":
		b, ok := f.objects[key]
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Last-Modified", lastModified.Format(http.TimeFormat))
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		start, end := int64(0), int64(len(b))-1
		if rg := r.Header.Get("Range"); rg != "" {
			s, e, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
			start, _ = strconv.ParseInt(s, 10, 64)
			if e != "" {
				end, _ = strconv.ParseInt(e, 10, 64)
			}
			end = min(end, int64(len(b))-1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(b)))
			w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
			if r.Method == http.MethodGet {
				f.gets++
			}
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			if r.Method == http.MethodGet {
				f.gets++
			}
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write(b[start : end+1])
		}
	case r.Method == http.MethodGet && key == "":
		prefix := r.URL.Query().Get("prefix")
		type content struct {
			Key          string
			LastModified string
			Size         int
		}
		res := struct {
			XMLName     xml.Name `xml:"ListBucketResult"`
			Name        string
			Prefix      string
			KeyCount    int
			IsTruncated bool
			Contents    []content
		}{Name: f.Bucket, Prefix: prefix}
		var keys []string
		for k := range f.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			res.Contents = append(res.Contents, content{Key: k, LastModified: lastModified.Format(time.RFC3339), Size: len(f.objects[k])})
		}
		res.KeyCount = len(keys)
		w.Header().Set("Content-Type", "application/xml")
		_ = xml.NewEncoder(w).Encode(res)
	case r.Method == http.MethodDelete && key != "":
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		s3Error(w, http.StatusNotImplemented, "NotImplemented")
	}
}

// unchunk decodes aws-chunked bodies: "<hex size>;chunk-signature=…\r\n<data>\r\n".
func unchunk(b []byte) []byte {
	var out bytes.Buffer
	r := bufio.NewReader(bytes.NewReader(b))
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return out.Bytes()
		}
		size, _ := strconv.ParseInt(strings.SplitN(strings.TrimSpace(line), ";", 2)[0], 16, 64)
		if size == 0 {
			return out.Bytes()
		}
		chunk := make([]byte, size)
		_, _ = io.ReadFull(r, chunk)
		out.Write(chunk)
		_, _ = r.ReadString('\n')
	}
}
