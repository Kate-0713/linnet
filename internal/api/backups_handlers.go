// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/backupjob"
	"github.com/kate-0713/linnet/internal/validate"
)

// Scheduled backups (ADR 30), for system admins.
type backupsHandlers struct {
	svc *backupjob.Service
	log *slog.Logger
}

type backupSettingsJSON struct {
	Enabled     bool      `json:"enabled"`
	Frequency   string    `json:"frequency" enum:"daily,weekly"`
	Weekday     int       `json:"weekday" doc:"0 Sunday … 6 Saturday, for weekly"`
	TimeOfDay   string    `json:"time_of_day" doc:"HH:MM in the instance time zone"`
	Keep        int       `json:"keep" doc:"archives kept at each destination"`
	DirEnabled  bool      `json:"dir_enabled"`
	Dir         string    `json:"dir" doc:"an absolute directory on the server, outside the data directory"`
	DirEncrypt  bool      `json:"dir_encrypt"`
	S3Enabled   bool      `json:"s3_enabled" doc:"copies in the bucket are always encrypted"`
	S3Endpoint  string    `json:"s3_endpoint"`
	S3Region    string    `json:"s3_region"`
	S3Bucket    string    `json:"s3_bucket"`
	S3Prefix    string    `json:"s3_prefix"`
	S3AccessKey string    `json:"s3_access_key"`
	S3HasSecret bool      `json:"s3_has_secret" doc:"the secret key is never returned"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type backupSettingsRequest struct {
	Enabled     bool    `json:"enabled"`
	Frequency   string  `json:"frequency" enum:"daily,weekly"`
	Weekday     int     `json:"weekday"`
	TimeOfDay   string  `json:"time_of_day"`
	Keep        int     `json:"keep"`
	DirEnabled  bool    `json:"dir_enabled"`
	Dir         string  `json:"dir"`
	DirEncrypt  bool    `json:"dir_encrypt"`
	S3Enabled   bool    `json:"s3_enabled"`
	S3Endpoint  string  `json:"s3_endpoint"`
	S3Region    string  `json:"s3_region"`
	S3Bucket    string  `json:"s3_bucket"`
	S3Prefix    string  `json:"s3_prefix"`
	S3AccessKey string  `json:"s3_access_key"`
	S3SecretKey *string `json:"s3_secret_key" doc:"omit to keep the stored one; required again if the endpoint or access key changes"`
}

type backupTestJSON struct {
	OK    bool     `json:"ok"`
	Lines []string `json:"lines" doc:"one per destination"`
}

type backupRunJSON struct {
	ID         uuid.UUID  `json:"id"`
	Trigger    string     `json:"trigger" enum:"schedule,manual"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at" doc:"null while running"`
	OK         bool       `json:"ok"`
	File       string     `json:"file"`
	Size       int64      `json:"size"`
	Detail     string     `json:"detail" doc:"one line per destination"`
}

func toBackupSettingsJSON(s backupjob.Schedule) backupSettingsJSON {
	return backupSettingsJSON{
		Enabled: s.Enabled, Frequency: s.Frequency, Weekday: int(s.Weekday), TimeOfDay: s.TimeOfDay, Keep: s.Keep,
		DirEnabled: s.DirEnabled, Dir: s.Dir, DirEncrypt: s.DirEncrypt, S3Enabled: s.S3Enabled,
		S3Endpoint: s.S3.Endpoint, S3Region: s.S3.Region, S3Bucket: s.S3.Bucket, S3Prefix: s.S3.Prefix,
		S3AccessKey: s.S3.AccessKey, S3HasSecret: s.S3HasKey, UpdatedAt: s.UpdatedAt,
	}
}

func (h *backupsHandlers) fail(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, backupjob.ErrBusy):
		writeProblem(w, http.StatusConflict, "a backup is already running")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/settings/backups
func (h *backupsHandlers) get(w http.ResponseWriter, r *http.Request) {
	s, err := h.svc.Get(r.Context())
	if err != nil {
		h.fail(w, err, "backup settings")
		return
	}
	writeJSON(w, http.StatusOK, toBackupSettingsJSON(s))
}

// PUT /api/v1/settings/backups
func (h *backupsHandlers) put(w http.ResponseWriter, r *http.Request) {
	var in backupSettingsRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.Save(r.Context(), actorFrom(r), backupjob.Input{
		Enabled: in.Enabled, Frequency: in.Frequency, Weekday: in.Weekday, TimeOfDay: in.TimeOfDay, Keep: in.Keep,
		DirEnabled: in.DirEnabled, Dir: in.Dir, DirEncrypt: in.DirEncrypt, S3Enabled: in.S3Enabled,
		S3: backupjob.S3{
			Endpoint: in.S3Endpoint, Region: in.S3Region, Bucket: in.S3Bucket, Prefix: in.S3Prefix, AccessKey: in.S3AccessKey,
		},
		S3SecretKey: in.S3SecretKey,
	})
	if err != nil {
		h.fail(w, err, "save backup settings")
		return
	}
	writeJSON(w, http.StatusOK, toBackupSettingsJSON(s))
}

// POST /api/v1/settings/backups/test: write and delete a small file at
// each enabled destination (the saved settings).
func (h *backupsHandlers) test(w http.ResponseWriter, r *http.Request) {
	lines, ok, err := h.svc.Test(r.Context())
	if err != nil {
		h.fail(w, err, "test backups")
		return
	}
	writeJSON(w, http.StatusOK, backupTestJSON{OK: ok, Lines: lines})
}

// POST /api/v1/backups/run: back up now, in the background.
func (h *backupsHandlers) run(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Start("manual"); err != nil {
		h.fail(w, err, "start backup")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// GET /api/v1/backups/runs
func (h *backupsHandlers) runs(w http.ResponseWriter, r *http.Request) {
	rs, err := h.svc.Runs(r.Context())
	if err != nil {
		h.fail(w, err, "backup runs")
		return
	}
	out := make([]backupRunJSON, len(rs))
	for i, x := range rs {
		out[i] = backupRunJSON{ID: x.ID, Trigger: x.Trigger, StartedAt: x.StartedAt, FinishedAt: x.FinishedAt, OK: x.OK, File: x.File, Size: x.Size, Detail: x.Detail}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
