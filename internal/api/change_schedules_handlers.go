// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
)

// Recurring standard changes (ADR 39). Every route needs recurring.manage;
// reading also needs change.read, and saving change.create.

type changeScheduleJSON struct {
	ID               string      `json:"id"`
	TemplateID       string      `json:"template_id"`
	TemplateName     string      `json:"template_name"`
	TemplateApproved bool        `json:"template_approved" doc:"false: nothing is raised until it's approved again"`
	RRule            string      `json:"rrule"`
	Timezone         string      `json:"timezone"`
	StartsAt         string      `json:"starts_at"` // local, in timezone
	LeadMinutes      int64       `json:"lead_minutes" doc:"how far ahead of the planned start a change is raised"`
	Active           bool        `json:"active"`
	NextPlannedStart *time.Time  `json:"next_planned_start"`
	NextRaiseAt      *time.Time  `json:"next_raise_at"`
	LastRunAt        *time.Time  `json:"last_run_at"`
	LastResult       *string     `json:"last_result" doc:"created, or missed when its window passed with nothing raised"`
	LastChangeNumber *int64      `json:"last_change_number"`
	RaisedBy         string      `json:"raised_by" doc:"whose name the changes are raised in"`
	Upcoming         []time.Time `json:"upcoming" doc:"planned starts, with the zone's offset"`
}

func toChangeScheduleJSON(s recurring.ChangeSchedule) changeScheduleJSON {
	out := changeScheduleJSON{
		ID: s.ID.String(), TemplateID: s.TemplateID.String(), TemplateName: s.TemplateName,
		TemplateApproved: s.TemplateApproved, RRule: s.Rule, Timezone: s.Timezone,
		StartsAt: s.StartsAt.Format(recurring.LocalLayout), LeadMinutes: s.LeadMinutes, Active: s.Active,
		NextPlannedStart: utc(s.NextPlannedAt), NextRaiseAt: utc(s.NextRaiseAt), LastRunAt: utc(s.LastRunAt),
		LastChangeNumber: s.LastChangeNumber, RaisedBy: s.RaisedByName, Upcoming: s.Upcoming,
	}
	if s.LastResult != "" {
		out.LastResult = &s.LastResult
	}
	if out.Upcoming == nil {
		out.Upcoming = []time.Time{}
	}
	return out
}

type changeScheduleRequest struct {
	TemplateID  *uuid.UUID `json:"template_id,omitempty" doc:"an approved standard change template"`
	RRule       *string    `json:"rrule,omitempty" doc:"at most daily"`
	Timezone    *string    `json:"timezone,omitempty"`
	StartsAt    *string    `json:"starts_at,omitempty" doc:"the first planned start, local: 2027-01-09T09:00"`
	LeadMinutes *int64     `json:"lead_minutes,omitempty" doc:"0 to 43200 (30 days); 0 raises at the planned start"`
	Active      *bool      `json:"active,omitempty"`
}

func (in changeScheduleRequest) patch() recurring.ChangeSchedulePatch {
	return recurring.ChangeSchedulePatch{
		Template: in.TemplateID, Rule: in.RRule, Timezone: in.Timezone, StartsAt: in.StartsAt,
		LeadMinutes: in.LeadMinutes, Active: in.Active,
	}
}

func seesChanges(w http.ResponseWriter, r *http.Request) bool {
	if !caller(r).Perms.Has(rbac.ChangeRead) {
		writeProblem(w, http.StatusForbidden, "")
		return false
	}
	return true
}

func mayRaiseChanges(r *http.Request) bool {
	p := caller(r).Perms
	return p.Has(rbac.ChangeRead) && p.Has(rbac.ChangeCreate)
}

// GET /api/v1/departments/{dept}/change-schedules
func (h *recurringHandlers) changeSchedules(w http.ResponseWriter, r *http.Request) {
	if !seesChanges(w, r) {
		return
	}
	list, err := h.svc.ChangeSchedules(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "list change schedules")
		return
	}
	out := make([]changeScheduleJSON, len(list))
	for i, s := range list {
		out[i] = toChangeScheduleJSON(s)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// GET /api/v1/departments/{dept}/change-schedules/{id}
func (h *recurringHandlers) changeSchedule(w http.ResponseWriter, r *http.Request) {
	if !seesChanges(w, r) {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	s, err := h.svc.GetChangeSchedule(r.Context(), caller(r).DepartmentID, id)
	if err != nil {
		h.writeError(w, err, "get change schedule")
		return
	}
	writeJSON(w, http.StatusOK, toChangeScheduleJSON(s))
}

// POST /api/v1/departments/{dept}/change-schedules
func (h *recurringHandlers) createChangeSchedule(w http.ResponseWriter, r *http.Request) {
	var in changeScheduleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.CreateChangeSchedule(r.Context(), actorFrom(r), caller(r).DepartmentID, in.patch(), mayRaiseChanges(r))
	if err != nil {
		h.writeError(w, err, "create change schedule")
		return
	}
	w.Header().Set("Location", r.URL.Path+"/"+s.ID.String())
	writeJSON(w, http.StatusCreated, toChangeScheduleJSON(s))
}

// PATCH /api/v1/departments/{dept}/change-schedules/{id}
func (h *recurringHandlers) updateChangeSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in changeScheduleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.UpdateChangeSchedule(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.patch(), mayRaiseChanges(r))
	if err != nil {
		h.writeError(w, err, "update change schedule")
		return
	}
	writeJSON(w, http.StatusOK, toChangeScheduleJSON(s))
}

// DELETE /api/v1/departments/{dept}/change-schedules/{id}
//
// Stopping a schedule needs no change permission.
func (h *recurringHandlers) deleteChangeSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteChangeSchedule(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete change schedule")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
