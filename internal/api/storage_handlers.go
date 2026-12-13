// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/storage"
	"github.com/kate-0713/linnet/internal/validate"
)

// Where attachments live (ADR 31), for system admins.
type storageHandlers struct {
	svc *storage.Service
	log *slog.Logger
}

type storageJSON struct {
	Backend     string          `json:"backend" enum:"fs,s3" doc:"where attachments are read from now"`
	S3Endpoint  string          `json:"s3_endpoint"`
	S3Region    string          `json:"s3_region"`
	S3Bucket    string          `json:"s3_bucket"`
	S3Prefix    string          `json:"s3_prefix"`
	S3AccessKey string          `json:"s3_access_key"`
	S3HasSecret bool            `json:"s3_has_secret" doc:"the secret key is never returned"`
	Move        storageMoveJSON `json:"move"`
}

type storageMoveJSON struct {
	State      string     `json:"state" enum:"idle,moving,failed,done"`
	To         string     `json:"to" doc:"fs or s3; empty before the first move"`
	Done       int64      `json:"done" doc:"files handled so far"`
	Total      int64      `json:"total"`
	Missing    int64      `json:"missing" doc:"files the database lists but the old store didn't have"`
	Error      string     `json:"error"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

type storageRequest struct {
	S3Endpoint  string  `json:"s3_endpoint" doc:"https://…; use plain http only inside a trusted network"`
	S3Region    string  `json:"s3_region"`
	S3Bucket    string  `json:"s3_bucket"`
	S3Prefix    string  `json:"s3_prefix"`
	S3AccessKey string  `json:"s3_access_key"`
	S3SecretKey *string `json:"s3_secret_key" doc:"omit to keep the stored one; required again if the endpoint or access key changes"`
}

type storageTestJSON struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type storageMoveRequest struct {
	To string `json:"to" enum:"fs,s3"`
}

func toStorageJSON(s storage.Status) storageJSON {
	m := s.Move
	return storageJSON{
		Backend: s.Backend, S3Endpoint: s.S3.Endpoint, S3Region: s.S3.Region, S3Bucket: s.S3.Bucket,
		S3Prefix: s.S3.Prefix, S3AccessKey: s.S3.AccessKey, S3HasSecret: s.HasSecret,
		Move: storageMoveJSON{
			State: m.State, To: m.To, Done: m.Done, Total: m.Total, Missing: m.Missing, Error: m.Error,
			StartedAt: m.StartedAt, FinishedAt: m.FinishedAt,
		},
	}
}

func (h *storageHandlers) fail(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, storage.ErrMoving):
		writeProblem(w, http.StatusConflict, "attachments are being moved")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

func (h *storageHandlers) status(w http.ResponseWriter, r *http.Request, code int) {
	s, err := h.svc.Get(r.Context())
	if err != nil {
		h.fail(w, err, "attachment storage")
		return
	}
	writeJSON(w, code, toStorageJSON(s))
}

// GET /api/v1/settings/storage
func (h *storageHandlers) get(w http.ResponseWriter, r *http.Request) {
	h.status(w, r, http.StatusOK)
}

// PUT /api/v1/settings/storage
func (h *storageHandlers) put(w http.ResponseWriter, r *http.Request) {
	var in storageRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.SaveS3(r.Context(), actorFrom(r), storage.S3Input{
		Endpoint: in.S3Endpoint, Region: in.S3Region, Bucket: in.S3Bucket, Prefix: in.S3Prefix,
		AccessKey: in.S3AccessKey, SecretKey: in.S3SecretKey,
	})
	if err != nil {
		h.fail(w, err, "save attachment storage")
		return
	}
	writeJSON(w, http.StatusOK, toStorageJSON(s))
}

// POST /api/v1/settings/storage/test
func (h *storageHandlers) test(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Test(r.Context()); err != nil {
		// The bucket's own message (AccessDenied, NoSuchBucket…) is what
		// the admin needs; only admins see it.
		writeJSON(w, http.StatusOK, storageTestJSON{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, storageTestJSON{OK: true})
}

// POST /api/v1/settings/storage/move
func (h *storageHandlers) move(w http.ResponseWriter, r *http.Request) {
	var in storageMoveRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.svc.StartMove(r.Context(), actorFrom(r), in.To); err != nil {
		h.fail(w, err, "move attachments")
		return
	}
	h.status(w, r, http.StatusAccepted)
}

// POST /api/v1/settings/storage/move/stop
func (h *storageHandlers) stop(w http.ResponseWriter, r *http.Request) {
	h.svc.StopMove()
	h.status(w, r, http.StatusOK)
}
