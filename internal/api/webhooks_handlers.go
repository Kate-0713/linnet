// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/validate"
)

// Webhooks: per department, run by department admins (ADR 17).
type webhooksHandlers struct {
	svc *notify.Service
	log *slog.Logger
}

type webhookJSON struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	URL      string   `json:"url"`
	Room     string   `json:"room,omitempty"`
	Events   []string `json:"events"`
	Internal bool     `json:"internal"`
	Active   bool     `json:"active"`
	// Secret appears only when a generic webhook is made or its secret
	// rotated. A Matrix access token is never returned.
	Secret string `json:"secret,omitempty"`
}

func toWebhookJSON(w notify.Webhook) webhookJSON {
	return webhookJSON{ID: w.ID.String(), Kind: w.Kind, Room: w.Room, Name: w.Name, URL: w.URL, Events: w.Events, Internal: w.Internal, Active: w.Active}
}

func (h *webhooksHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, notify.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/departments/{dept}/webhooks
func (h *webhooksHandlers) list(w http.ResponseWriter, r *http.Request) {
	ws, err := h.svc.Webhooks(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "list webhooks")
		return
	}
	out := make([]webhookJSON, len(ws))
	for i, x := range ws {
		out[i] = toWebhookJSON(x)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "event_types": notify.EventTypes})
}

type webhookRequest struct {
	Kind        *string   `json:"kind"`
	Room        *string   `json:"room"`
	AccessToken *string   `json:"access_token"`
	Name        *string   `json:"name"`
	URL         *string   `json:"url"`
	Events      *[]string `json:"events"`
	Internal    *bool     `json:"internal"`
	Active      *bool     `json:"active"`
}

func (in webhookRequest) input() notify.WebhookInput {
	return notify.WebhookInput{Kind: in.Kind, Room: in.Room, AccessToken: in.AccessToken, Name: in.Name, URL: in.URL, Events: in.Events, Internal: in.Internal, Active: in.Active}
}

// POST /api/v1/departments/{dept}/webhooks
func (h *webhooksHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in webhookRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, secret, err := h.svc.CreateWebhook(r.Context(), actorFrom(r), caller(r).DepartmentID, in.input())
	if err != nil {
		h.writeError(w, err, "create webhook")
		return
	}
	out := toWebhookJSON(x)
	out.Secret = secret
	noReplay(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, out)
}

// PATCH /api/v1/departments/{dept}/webhooks/{id}
func (h *webhooksHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in webhookRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.UpdateWebhook(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.input())
	if err != nil {
		h.writeError(w, err, "update webhook")
		return
	}
	writeJSON(w, http.StatusOK, toWebhookJSON(x))
}

// DELETE /api/v1/departments/{dept}/webhooks/{id}
func (h *webhooksHandlers) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteWebhook(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete webhook")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/departments/{dept}/webhooks/{id}/rotate-secret
func (h *webhooksHandlers) rotate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	secret, err := h.svc.RotateSecret(r.Context(), actorFrom(r), caller(r).DepartmentID, id)
	if err != nil {
		h.writeError(w, err, "rotate webhook secret")
		return
	}
	noReplay(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret})
}

// POST /api/v1/departments/{dept}/webhooks/{id}/test: sends now and
// reports the outcome (200 either way; ok says whether it was accepted).
func (h *webhooksHandlers) test(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	status, err := h.svc.Test(r.Context(), caller(r).DepartmentID, id)
	if errors.Is(err, notify.ErrNotFound) {
		h.writeError(w, err, "test webhook")
		return
	}
	out := map[string]any{"ok": err == nil, "status": status}
	if err != nil {
		out["error"] = err.Error()
		out["permanent"] = outbox.IsPermanent(err)
	}
	writeJSON(w, http.StatusOK, out)
}

type deliveryJSON struct {
	EventID     string     `json:"event_id"`
	EventType   string     `json:"event_type"`
	State       string     `json:"state"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	FinishedAt  *time.Time `json:"finished_at"`
	NextAttempt *time.Time `json:"next_attempt_at"`
}

// GET /api/v1/departments/{dept}/webhooks/{id}/deliveries
func (h *webhooksHandlers) deliveries(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	ds, err := h.svc.Deliveries(r.Context(), caller(r).DepartmentID, id)
	if err != nil {
		h.writeError(w, err, "list deliveries")
		return
	}
	out := make([]deliveryJSON, len(ds))
	for i, d := range ds {
		out[i] = deliveryJSON{
			EventID: d.EventID.String(), EventType: d.EventType, State: d.State, Attempts: d.Attempts, LastError: d.LastError,
			CreatedAt: d.CreatedAt.UTC(), FinishedAt: utc(d.FinishedAt), NextAttempt: utc(d.NextAttempt),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
