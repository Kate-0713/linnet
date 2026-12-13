// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"

	"github.com/kate-0713/linnet/internal/openapi"
)

// Document returns the OpenAPI document for this build's API, without a
// database or services: `linnet openapi` and the docs test use it.
func Document(version string) (*openapi.Document, error) {
	rt, _ := routesFor(Deps{Log: slog.New(slog.DiscardHandler)})
	return rt.Document(version)
}

// specHandler serves the document, built once on first use.
type specHandler struct {
	rt      *router
	version string
	log     *slog.Logger
	once    sync.Once
	body    []byte
	err     error
}

func newSpecHandler(rt *router, version string, log *slog.Logger) *specHandler {
	if version == "" {
		version = "dev"
	}
	return &specHandler{rt: rt, version: version, log: log}
}

func (s *specHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.once.Do(func() {
		var d *openapi.Document
		if d, s.err = s.rt.Document(s.version); s.err == nil {
			s.body, s.err = json.MarshalIndent(d, "", "  ")
		}
	})
	if s.err != nil {
		s.log.Error("openapi document", "err", s.err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// Public and the same for everyone; it changes only with a release.
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(s.body)
}
