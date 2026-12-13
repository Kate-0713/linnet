// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/kate-0713/linnet/internal/idempotency"
)

// IdempotencyHeader makes a POST safe to retry (ADR 22).
const IdempotencyHeader = "Idempotency-Key"

const (
	maxKeptResponse = 1 << 20  // larger responses aren't kept for replay
	maxHashedBody   = 64 << 20 // bigger bodies than any upload Linnet takes
)

// Idempotency replays the stored response to a POST retried with the same
// Idempotency-Key, instead of running it again. Keys belong to the
// signed-in user (or token owner) and last 24 hours.
//
//   - First use: the key is reserved, the request runs, and its response
//     is kept (unless it's a 5xx, which frees the key for a retry).
//   - Retry while the first is running: 409.
//   - Retry of the same request: the kept response, with
//     Idempotent-Replayed: true.
//   - Same key, different method, path or body: 422.
//   - Responses that carry a secret (new API tokens, webhook secrets,
//     invite and reset links) call noReplay and are never kept, so no
//     secret is stored; a retry gets 409 telling the client to check what
//     happened instead.
type Idempotency struct {
	Keys *idempotency.Service
	Log  *slog.Logger
}

func validKey(k string) bool {
	if k == "" || len(k) > 255 {
		return false
	}
	for _, c := range k {
		if c < '!' || c > '~' {
			return false
		}
	}
	return true
}

// hashingBody hashes a request body as the handler reads it, so nothing
// is buffered.
type hashingBody struct {
	r io.ReadCloser
	h hash.Hash
	n int64
}

func (b *hashingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.h.Write(p[:n])
	b.n += int64(n)
	return n, err
}

func (b *hashingBody) Close() error { return b.r.Close() }

// finish reads what the handler left unread, and returns the hash; ok is
// false if the body was too big to hash.
func (b *hashingBody) finish() ([]byte, bool) {
	n, _ := io.Copy(b.h, io.LimitReader(b.r, maxHashedBody-b.n+1))
	if b.n+n > maxHashedBody {
		return nil, false
	}
	return b.h.Sum(nil), true
}

func hashBody(r io.Reader) ([]byte, bool) {
	h := sha256.New()
	n, _ := io.Copy(h, io.LimitReader(r, maxHashedBody+1))
	return h.Sum(nil), n <= maxHashedBody
}

// recorder keeps a copy of the response while passing it through.
type recorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
	over   bool
	secret bool
}

func (r *recorder) markSecret() { r.secret = true }

// noReplay marks a response as carrying a secret: it's never kept for
// Idempotency-Key replays. Call it before writing the response.
func noReplay(w http.ResponseWriter) {
	for {
		if m, ok := w.(interface{ markSecret() }); ok {
			m.markSecret()
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if !r.over {
		if r.body.Len()+len(p) > maxKeptResponse {
			r.over = true
			r.body.Reset()
		} else {
			r.body.Write(p)
		}
	}
	return r.ResponseWriter.Write(p)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Middleware: see Idempotency.
func (m *Idempotency) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get(IdempotencyHeader)
		if key == "" || r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/v1/") ||
			strings.HasPrefix(r.URL.Path, "/api/v1/auth/") || strings.HasPrefix(r.URL.Path, "/api/v1/setup") {
			next.ServeHTTP(w, r)
			return
		}
		p, ok := PrincipalFrom(r.Context())
		if !ok {
			next.ServeHTTP(w, r) // the handler answers 401
			return
		}
		if !validKey(key) {
			writeProblem(w, http.StatusBadRequest, "Idempotency-Key must be 1 to 255 visible ASCII characters")
			return
		}
		// Bookkeeping outlives the client: a dropped connection must still
		// free or finish the key.
		ctx := context.WithoutCancel(r.Context())
		path := r.URL.RequestURI()
		reserved, err := m.Keys.Reserve(ctx, p.UserID, key, r.Method, path)
		if err != nil {
			m.Log.Error("idempotency", "err", err)
			writeProblem(w, http.StatusInternalServerError, "")
			return
		}
		if !reserved {
			m.replay(w, r, p, key, path)
			return
		}

		body := &hashingBody{r: r.Body, h: sha256.New()}
		r.Body = body
		rec := &recorder{ResponseWriter: w}
		done := false
		defer func() {
			if !done {
				// A panic or an aborted request: free the key.
				_ = m.Keys.Release(ctx, p.UserID, key)
			}
		}()
		next.ServeHTTP(rec, r)
		done = true
		sum, hashed := body.finish()
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		if rec.status >= 500 || !hashed {
			_ = m.Keys.Release(ctx, p.UserID, key)
			return
		}
		h := rec.Header()
		resp := idempotency.Response{
			Status:      rec.status,
			Replayable:  !rec.over && !rec.secret,
			ContentType: h.Get("Content-Type"),
			Location:    h.Get("Location"),
			Body:        rec.body.Bytes(),
		}
		if err := m.Keys.Finish(ctx, p.UserID, key, sum, resp); err != nil {
			m.Log.Error("idempotency: keep response", "err", err)
		}
	})
}

func (m *Idempotency) replay(w http.ResponseWriter, r *http.Request, p Principal, key, path string) {
	rec, err := m.Keys.Get(r.Context(), p.UserID, key)
	if errors.Is(err, idempotency.ErrExpired) {
		writeProblem(w, http.StatusConflict, "this Idempotency-Key expired; use a new one")
		return
	}
	if err != nil {
		m.Log.Error("idempotency", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	if rec.Status == 0 {
		w.Header().Set("Retry-After", "1")
		writeProblem(w, http.StatusConflict, "a request with this Idempotency-Key is still running")
		return
	}
	sum, ok := hashBody(r.Body)
	if !ok || rec.Method != r.Method || rec.Path != path || !bytes.Equal(sum, rec.RequestHash) {
		writeProblem(w, http.StatusUnprocessableEntity, "this Idempotency-Key was used for a different request")
		return
	}
	if !rec.Replayable {
		writeProblem(w, http.StatusConflict, "this request already ran, and its response can't be shown again; check its result before retrying with a new key")
		return
	}
	h := w.Header()
	if rec.ContentType != "" {
		h.Set("Content-Type", rec.ContentType)
	}
	if rec.Location != "" {
		h.Set("Location", rec.Location)
	}
	h.Set("Idempotent-Replayed", "true")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(rec.Status)
	_, _ = w.Write(rec.Body)
}
