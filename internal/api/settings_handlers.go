// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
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
	if _, ok := requirePrincipal(w, r); !ok {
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

type settingsRequest struct {
	Timezone *string `json:"timezone"`
}

// PATCH /api/v1/settings  {timezone}   (system admins)
func (h *settingsHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in settingsRequest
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

func prefixStrings(ps []netip.Prefix) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.String()
	}
	return out
}

// GET /api/v1/settings/private-destinations   (system admins)
func (h *settingsHandlers) privateDestinations(w http.ResponseWriter, r *http.Request) {
	ps, err := h.svc.PrivateDestinations(r.Context())
	if err != nil {
		h.log.Error("private destinations", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, privateDestinationsJSON{PrivateDestinations: prefixStrings(ps)})
}

type privateDestinationsRequest struct {
	PrivateDestinations []string `json:"private_destinations"`
}

// PUT /api/v1/settings/private-destinations  {private_destinations: ["192.168.1.0/24"]}
func (h *settingsHandlers) setPrivateDestinations(w http.ResponseWriter, r *http.Request) {
	var in privateDestinationsRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	ps, err := h.svc.SetPrivateDestinations(r.Context(), actorFrom(r), in.PrivateDestinations)
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
		return
	case err != nil:
		h.log.Error("set private destinations", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, privateDestinationsJSON{PrivateDestinations: prefixStrings(ps)})
}

type metricsSettingsJSON struct {
	Enabled bool `json:"enabled" doc:"whether /metrics answers (to the scrape token)"`
}

type metricsTokenJSON struct {
	Token string `json:"token" doc:"shown once: Prometheus sends it as Authorization: Bearer"`
}

// GET /api/v1/settings/metrics
func (h *settingsHandlers) metrics(w http.ResponseWriter, r *http.Request) {
	on, err := h.svc.MetricsEnabled(r.Context())
	if err != nil {
		h.log.Error("metrics settings", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, metricsSettingsJSON{Enabled: on})
}

// POST /api/v1/settings/metrics/token: turns metrics on, or replaces the
// token.
func (h *settingsHandlers) rotateMetricsToken(w http.ResponseWriter, r *http.Request) {
	tok, err := h.svc.RotateMetricsToken(r.Context(), actorFrom(r))
	if err != nil {
		h.log.Error("rotate metrics token", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	noReplay(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, metricsTokenJSON{Token: tok})
}

// DELETE /api/v1/settings/metrics/token: turns metrics off.
func (h *settingsHandlers) disableMetrics(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DisableMetrics(r.Context(), actorFrom(r)); err != nil {
		h.log.Error("disable metrics", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
