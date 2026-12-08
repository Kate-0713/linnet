// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/validate"
)

type settingsHandlers struct {
	svc *settings.Service
	log *slog.Logger
}

type settingsJSON struct {
	Timezone  string    `json:"timezone"`
	UpdatedAt time.Time `json:"updated_at"`
}

// GET /api/v1/settings   (any signed-in user: the UI needs the timezone)
func (h *settingsHandlers) get(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireSession(w, r); !ok {
		return
	}
	st, err := h.svc.Get(r.Context())
	if err != nil {
		h.log.Error("get settings", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, settingsJSON{Timezone: st.Timezone, UpdatedAt: st.UpdatedAt.UTC()})
}

// PATCH /api/v1/settings  {timezone}   (system admins)
func (h *settingsHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Timezone *string `json:"timezone"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	st, err := h.svc.Get(r.Context())
	if err == nil && in.Timezone != nil {
		st, err = h.svc.SetTimezone(r.Context(), actorFrom(r), *in.Timezone)
	}
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case err != nil:
		h.log.Error("update settings", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	default:
		writeJSON(w, http.StatusOK, settingsJSON{Timezone: st.Timezone, UpdatedAt: st.UpdatedAt.UTC()})
	}
}
