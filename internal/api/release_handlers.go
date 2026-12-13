// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/release"
	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/update"
)

// New releases (ADR 28): system admins see a banner when one is out.
type releaseHandlers struct {
	checker  *release.Checker
	updater  *update.Updater
	settings *settings.Service
	log      *slog.Logger
}

type releaseJSON struct {
	Current         string     `json:"current" doc:"this build's version"`
	ReleaseBuild    bool       `json:"release_build" doc:"false for development builds, which never compare as older"`
	Latest          string     `json:"latest" doc:"the newest published release; empty until a check succeeds"`
	LatestURL       string     `json:"latest_url" doc:"its release notes"`
	PublishedAt     *time.Time `json:"published_at"`
	UpdateAvailable bool       `json:"update_available"`
	CheckEnabled    bool       `json:"check_enabled" doc:"whether Linnet asks GitHub daily"`
	CheckedAt       *time.Time `json:"checked_at"`
	Error           string     `json:"error" doc:"why the last check failed"`
	// In-app updates (ADR 29).
	CanUpdate     bool   `json:"can_update" doc:"an update is available and this install can install it"`
	UpdateBlocker string `json:"update_blocker" doc:"why this install can't update itself (containers, Nix, development builds…)"`
	UpdatePhase   string `json:"update_phase" enum:"idle,downloading,backing_up,installing,restarting,failed"`
	UpdateTo      string `json:"update_to"`
	UpdateError   string `json:"update_error"`
}

type updateRequest struct {
	Version string `json:"version" doc:"the release to install: must be the latest, as shown"`
}

type releaseCheckRequest struct {
	Enabled bool `json:"enabled"`
}

func (h *releaseHandlers) status(w http.ResponseWriter, r *http.Request) {
	h.statusWith(w, r, http.StatusOK)
}

func (h *releaseHandlers) statusWith(w http.ResponseWriter, r *http.Request, code int) {
	on, err := h.settings.ReleaseCheck(r.Context())
	if err != nil {
		h.log.Error("release check setting", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	s := h.checker.Status()
	_, isRelease := release.ParseVersion(s.Current)
	out := releaseJSON{Current: s.Current, ReleaseBuild: isRelease, CheckEnabled: on, Error: s.Err, UpdateAvailable: s.UpdateAvailable()}
	if s.Latest != nil {
		out.Latest, out.LatestURL = s.Latest.Version.String(), s.Latest.URL
		if !s.Latest.PublishedAt.IsZero() {
			out.PublishedAt = &s.Latest.PublishedAt
		}
	}
	if !s.CheckedAt.IsZero() {
		out.CheckedAt = &s.CheckedAt
	}
	out.UpdatePhase = update.PhaseIdle
	if h.updater != nil {
		out.UpdateBlocker = h.updater.Blocker()
		out.CanUpdate = out.UpdateAvailable && out.UpdateBlocker == ""
		st := h.updater.State()
		out.UpdatePhase, out.UpdateTo, out.UpdateError = st.Phase, st.To, st.Err
	} else {
		out.UpdateBlocker = "In-app updates aren't available."
	}
	writeJSON(w, code, out)
}

// POST /api/v1/system/update: install the latest release and restart.
// Signed-in admins only, not API tokens: it replaces the server's binary.
// The work runs in the background; GET /system/release follows it.
func (h *releaseHandlers) update(w http.ResponseWriter, r *http.Request) {
	if p, _ := PrincipalFrom(r.Context()); p.Token != nil {
		writeProblem(w, http.StatusForbidden, "updating needs a signed-in admin, not an API token")
		return
	}
	var in updateRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if h.updater == nil {
		writeProblem(w, http.StatusConflict, "In-app updates aren't available.")
		return
	}
	if b := h.updater.Blocker(); b != "" {
		writeProblem(w, http.StatusConflict, b)
		return
	}
	s := h.checker.Status()
	if s.Latest == nil || s.Latest.Version.String() != in.Version || !s.UpdateAvailable() {
		writeProblem(w, http.StatusConflict, "that isn't the newest release: check again")
		return
	}
	if err := h.settings.RecordUpdate(r.Context(), actorFrom(r), s.Current, in.Version); err != nil {
		h.log.Error("audit update", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	if err := h.updater.Start(in.Version); err != nil {
		writeProblem(w, http.StatusConflict, err.Error())
		return
	}
	h.statusWith(w, r, http.StatusAccepted)
}

// GET /api/v1/system/release
func (h *releaseHandlers) get(w http.ResponseWriter, r *http.Request) { h.status(w, r) }

// POST /api/v1/system/release/check: ask GitHub now. A failure is in the
// answer's error, not the status code.
func (h *releaseHandlers) check(w http.ResponseWriter, r *http.Request) {
	_ = h.checker.Check(r.Context())
	h.status(w, r)
}

// PUT /api/v1/settings/release-check
func (h *releaseHandlers) setCheck(w http.ResponseWriter, r *http.Request) {
	var in releaseCheckRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.settings.SetReleaseCheck(r.Context(), actorFrom(r), in.Enabled); err != nil {
		h.log.Error("set release check", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	if in.Enabled && h.checker.Status().CheckedAt.IsZero() {
		_ = h.checker.Check(r.Context())
	}
	h.status(w, r)
}
