// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// SLA policies: per department, run by department admins.
type slaHandlers struct {
	svc *sla.Service
	log *slog.Logger
}

type policyJSON struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Position     int        `json:"position"`
	Active       bool       `json:"active"`
	Priorities   []string   `json:"priorities"`
	CategoryIDs  []string   `json:"category_ids"`
	TagIDs       []string   `json:"tag_ids"`
	ResponseMins *int       `json:"response_mins"`
	ResolveMins  *int       `json:"resolve_mins"`
	CalendarID   *uuid.UUID `json:"calendar_id"`
	CalendarName string     `json:"calendar_name,omitempty"`
}

func toPolicyJSON(p sla.Policy) policyJSON {
	out := policyJSON{
		ID: p.ID.String(), Name: p.Name, Position: p.Position, Active: p.Active,
		Priorities: []string{}, CategoryIDs: []string{}, TagIDs: []string{},
		ResponseMins: p.ResponseMins, ResolveMins: p.ResolveMins, CalendarID: p.CalendarID, CalendarName: p.CalendarName,
	}
	for _, x := range p.Priorities {
		out.Priorities = append(out.Priorities, string(x))
	}
	for _, x := range p.CategoryIDs {
		out.CategoryIDs = append(out.CategoryIDs, x.String())
	}
	for _, x := range p.TagIDs {
		out.TagIDs = append(out.TagIDs, x.String())
	}
	return out
}

func (h *slaHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, sla.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, sla.ErrPolicyInUse):
		writeProblem(w, http.StatusConflict, "open tickets use this policy; deactivate it instead")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/departments/{dept}/sla-policies
func (h *slaHandlers) list(w http.ResponseWriter, r *http.Request) {
	ps, err := h.svc.Policies(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "list policies")
		return
	}
	out := make([]policyJSON, len(ps))
	for i, p := range ps {
		out[i] = toPolicyJSON(p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type policyRequest struct {
	Name         *string             `json:"name"`
	Active       *bool               `json:"active"`
	Priorities   *[]string           `json:"priorities"`
	CategoryIDs  *[]uuid.UUID        `json:"category_ids"`
	TagIDs       *[]uuid.UUID        `json:"tag_ids"`
	ResponseMins optional[int]       `json:"response_mins"`
	ResolveMins  optional[int]       `json:"resolve_mins"`
	CalendarID   optional[uuid.UUID] `json:"calendar_id"`
}

func (in policyRequest) input() sla.PolicyInput {
	out := sla.PolicyInput{Name: in.Name, Active: in.Active, CategoryIDs: in.CategoryIDs, TagIDs: in.TagIDs}
	if in.Priorities != nil {
		ps := []tickets.Priority{}
		for _, p := range *in.Priorities {
			ps = append(ps, tickets.Priority(p))
		}
		out.Priorities = &ps
	}
	if in.ResponseMins.Set {
		out.ResponseMins = tickets.Field[int]{Set: true, Value: in.ResponseMins.ptr()}
	}
	if in.ResolveMins.Set {
		out.ResolveMins = tickets.Field[int]{Set: true, Value: in.ResolveMins.ptr()}
	}
	if in.CalendarID.Set {
		out.Calendar = tickets.Field[uuid.UUID]{Set: true, Value: in.CalendarID.ptr()}
	}
	return out
}

// POST /api/v1/departments/{dept}/sla-policies
func (h *slaHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in policyRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p, err := h.svc.CreatePolicy(r.Context(), actorFrom(r), caller(r).DepartmentID, in.input())
	if err != nil {
		h.writeError(w, err, "create policy")
		return
	}
	writeJSON(w, http.StatusCreated, toPolicyJSON(p))
}

// PATCH /api/v1/departments/{dept}/sla-policies/{id}
func (h *slaHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in policyRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p, err := h.svc.UpdatePolicy(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.input())
	if err != nil {
		h.writeError(w, err, "update policy")
		return
	}
	writeJSON(w, http.StatusOK, toPolicyJSON(p))
}

// DELETE /api/v1/departments/{dept}/sla-policies/{id}
func (h *slaHandlers) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeletePolicy(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete policy")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type policyOrderRequest struct {
	IDs []uuid.UUID `json:"ids"`
}

// PUT /api/v1/departments/{dept}/sla-policies/order  {ids: [...]}
func (h *slaHandlers) reorder(w http.ResponseWriter, r *http.Request) {
	var in policyOrderRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.svc.ReorderPolicies(r.Context(), actorFrom(r), caller(r).DepartmentID, in.IDs); err != nil {
		h.writeError(w, err, "reorder policies")
		return
	}
	h.list(w, r)
}
