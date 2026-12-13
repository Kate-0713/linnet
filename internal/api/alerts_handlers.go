// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/alerts"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// Inbound alert webhooks (ADR 26): sources are managed by department
// admins; monitoring tools post to /api/v1/alerts/{token}.
type alertsHandlers struct {
	svc *alerts.Service
	log *slog.Logger
}

type alertSourceJSON struct {
	ID             uuid.UUID     `json:"id"`
	Name           string        `json:"name"`
	Format         string        `json:"format" enum:"generic,grafana,uptime_kuma,beszel"`
	RequesterID    uuid.UUID     `json:"requester_id" doc:"the account alert tickets are raised for"`
	RequesterName  string        `json:"requester_name"`
	Impact         tickets.Level `json:"impact" enum:"high,medium,low"`
	Urgency        tickets.Level `json:"urgency" enum:"high,medium,low"`
	Active         bool          `json:"active"`
	LastReceivedAt *time.Time    `json:"last_received_at"`
	LastError      string        `json:"last_error"`
	Firing         int64         `json:"firing" doc:"alerts currently firing"`
	Token          string        `json:"token,omitempty" doc:"shown once, when made: post alerts to /api/v1/alerts/{token}"`
}

func toAlertSourceJSON(s alerts.Source) alertSourceJSON {
	return alertSourceJSON{
		ID: s.ID, Name: s.Name, Format: s.Format, RequesterID: s.Requester, RequesterName: s.RequesterName,
		Impact: s.Impact, Urgency: s.Urgency, Active: s.Active, LastReceivedAt: s.LastReceivedAt,
		LastError: s.LastError, Firing: s.Firing,
	}
}

type alertSourceListJSON struct {
	Items []alertSourceJSON `json:"items"`
}

type alertSourceRequest struct {
	Name        string        `json:"name"`
	Format      string        `json:"format" enum:"generic,grafana,uptime_kuma,beszel"`
	RequesterID uuid.UUID     `json:"requester_id" doc:"an active member of the department"`
	Impact      tickets.Level `json:"impact" enum:"high,medium,low" doc:"default medium"`
	Urgency     tickets.Level `json:"urgency" enum:"high,medium,low" doc:"default medium"`
	Active      bool          `json:"active"`
}

func (in alertSourceRequest) input() alerts.Input {
	return alerts.Input{Name: in.Name, Format: in.Format, Requester: in.RequesterID, Impact: in.Impact, Urgency: in.Urgency, Active: in.Active}
}

type alertTokenJSON struct {
	Token string `json:"token" doc:"shown once: post alerts to /api/v1/alerts/{token}"`
}

type alertJSON struct {
	ID           uuid.UUID      `json:"id"`
	Key          string         `json:"key"`
	State        string         `json:"state" enum:"firing,resolved"`
	Count        int64          `json:"count" doc:"notifications for the current ticket, repeats included"`
	OpenedAt     time.Time      `json:"opened_at"`
	LastSeenAt   time.Time      `json:"last_seen_at"`
	TicketKey    string         `json:"ticket_key"`
	TicketTitle  string         `json:"ticket_title"`
	TicketStatus tickets.Status `json:"ticket_status"`
}

// The bodies monitoring tools send: the generic format is documented
// here; the others are each tool's own.
type genericAlertRequest struct {
	Key     string `json:"key" doc:"what makes two notifications the same alert; default: the title"`
	Status  string `json:"status" doc:"firing (default) or resolved; problem/down/ok/up and similar also work"`
	Title   string `json:"title"`
	Message string `json:"message" doc:"Markdown"`
}

type alertResultJSON struct {
	Key       string `json:"key"`
	Outcome   string `json:"outcome" enum:"created,repeat,reopened,noted,resolved,unknown,rate_limited,test"`
	TicketKey string `json:"ticket_key,omitempty"`
}

type alertResultsJSON struct {
	Results []alertResultJSON `json:"results"`
}

func (h *alertsHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, alerts.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/departments/{dept}/alert-sources
func (h *alertsHandlers) list(w http.ResponseWriter, r *http.Request) {
	ss, err := h.svc.List(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "alert sources")
		return
	}
	out := alertSourceListJSON{Items: make([]alertSourceJSON, len(ss))}
	for i, s := range ss {
		out.Items[i] = toAlertSourceJSON(s)
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/departments/{dept}/alert-sources
func (h *alertsHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in alertSourceRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, tok, err := h.svc.Create(r.Context(), actorFrom(r), caller(r).DepartmentID, in.input())
	if err != nil {
		h.writeError(w, err, "create alert source")
		return
	}
	out := toAlertSourceJSON(s)
	out.Token = tok
	noReplay(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, out)
}

// PUT /api/v1/departments/{dept}/alert-sources/{id}
func (h *alertsHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in alertSourceRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.Update(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.input())
	if err != nil {
		h.writeError(w, err, "update alert source")
		return
	}
	writeJSON(w, http.StatusOK, toAlertSourceJSON(s))
}

// DELETE /api/v1/departments/{dept}/alert-sources/{id}
func (h *alertsHandlers) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete alert source")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/departments/{dept}/alert-sources/{id}/rotate-token
func (h *alertsHandlers) rotate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	tok, err := h.svc.RotateToken(r.Context(), actorFrom(r), caller(r).DepartmentID, id)
	if err != nil {
		h.writeError(w, err, "rotate alert token")
		return
	}
	noReplay(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, alertTokenJSON{Token: tok})
}

// GET /api/v1/departments/{dept}/alert-sources/{id}/alerts
func (h *alertsHandlers) alerts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	as, err := h.svc.Alerts(r.Context(), caller(r).DepartmentID, id)
	if err != nil {
		h.writeError(w, err, "alerts")
		return
	}
	out := make([]alertJSON, len(as))
	for i, a := range as {
		out[i] = alertJSON{ID: a.ID, Key: a.Key, State: a.State, Count: a.Count, OpenedAt: a.OpenedAt, LastSeenAt: a.LastSeenAt,
			TicketKey: a.TicketKey, TicketTitle: a.TicketTitle, TicketStatus: a.TicketStatus}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// POST /api/v1/alerts/{token}: the token is the only credential, so
// monitoring tools need nothing but a URL. Any Content-Type is read as
// JSON: tools differ in what they send.
func (h *alertsHandlers) receive(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, alerts.MaxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeProblem(w, http.StatusRequestEntityTooLarge, "the body is larger than 1 MB")
			return
		}
		writeProblem(w, http.StatusBadRequest, "")
		return
	}
	rs, err := h.svc.Receive(r.Context(), r.PathValue("token"), body)
	var pe *alerts.ErrPayload
	switch {
	case errors.Is(err, alerts.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "no active alert source has this URL")
		return
	case errors.As(err, &pe):
		writeProblem(w, http.StatusBadRequest, pe.Msg)
		return
	case err != nil && !errors.Is(err, alerts.ErrRateLimited):
		h.log.Error("receive alert", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	out := alertResultsJSON{Results: make([]alertResultJSON, len(rs))}
	for i, x := range rs {
		out.Results[i] = alertResultJSON{Key: x.Key, Outcome: x.Outcome, TicketKey: x.TicketKey}
	}
	status := http.StatusOK
	if errors.Is(err, alerts.ErrRateLimited) {
		w.Header().Set("Retry-After", "3600")
		status = http.StatusTooManyRequests
	}
	writeJSON(w, status, out)
}
