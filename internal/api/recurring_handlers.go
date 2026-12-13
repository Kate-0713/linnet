// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// Every route here needs recurring.manage in the department.
type recurringHandlers struct {
	svc *recurring.Service
	log *slog.Logger
}

func (h *recurringHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, recurring.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, recurring.ErrForbidden):
		writeProblem(w, http.StatusForbidden, "")
	case errors.Is(err, recurring.ErrInUse):
		writeProblem(w, http.StatusConflict, "the template is used by a schedule; delete or move the schedule first")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// ---- Templates ----

type templateJSON struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Title         string     `json:"title"`
	DescriptionMD string     `json:"description_md"`
	Impact        string     `json:"impact"`
	Urgency       string     `json:"urgency"`
	Priority      *string    `json:"priority"`
	CategoryID    *uuid.UUID `json:"category_id"`
	AssigneeID    *uuid.UUID `json:"assignee_id"`
	RequesterID   uuid.UUID  `json:"requester_id"`
	DueAfterHours *int64     `json:"due_after_hours"`
	// Staff only (tags are internal): absent without ticket.read_internal.
	TagIDs    *[]uuid.UUID `json:"tag_ids,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

func toTemplateJSON(t recurring.Template) templateJSON {
	out := templateJSON{
		ID: t.ID.String(), Name: t.Name, Title: t.Title, DescriptionMD: t.DescriptionMD,
		Impact: string(t.Impact), Urgency: string(t.Urgency), CategoryID: t.CategoryID, AssigneeID: t.AssigneeID,
		RequesterID: t.RequesterID, DueAfterHours: t.DueAfterHours, CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC(),
	}
	if t.Priority != nil {
		p := string(*t.Priority)
		out.Priority = &p
	}
	if t.TagIDs != nil {
		ids := t.TagIDs
		out.TagIDs = &ids
	}
	return out
}

// seesTags reports whether the caller may see and set tags.
func seesTags(r *http.Request) bool { return caller(r).Perms.Has(rbac.TicketReadInternal) }

// templateRequest is the body for create (POST) and change (PATCH).
// Nullable fields take null to clear; a null priority means "from the
// impact × urgency matrix".
type templateRequest struct {
	Name          *string             `json:"name"`
	Title         *string             `json:"title"`
	DescriptionMD *string             `json:"description_md"`
	Impact        *string             `json:"impact"`
	Urgency       *string             `json:"urgency"`
	RequesterID   *uuid.UUID          `json:"requester_id"`
	Priority      optional[string]    `json:"priority"`
	CategoryID    optional[uuid.UUID] `json:"category_id"`
	AssigneeID    optional[uuid.UUID] `json:"assignee_id"`
	DueAfterHours optional[int64]     `json:"due_after_hours"`
	TagIDs        *[]uuid.UUID        `json:"tag_ids"` // the full set; staff only
}

func (in templateRequest) patch() recurring.TemplatePatch {
	p := recurring.TemplatePatch{Name: in.Name, Title: in.Title, Description: in.DescriptionMD, Requester: in.RequesterID, Tags: in.TagIDs}
	if in.Impact != nil {
		l := tickets.Level(*in.Impact)
		p.Impact = &l
	}
	if in.Urgency != nil {
		l := tickets.Level(*in.Urgency)
		p.Urgency = &l
	}
	if in.Priority.Set {
		p.Priority.Set = true
		if !in.Priority.Null {
			pr := tickets.Priority(in.Priority.Value)
			p.Priority.Value = &pr
		}
	}
	if in.CategoryID.Set {
		p.Category = tickets.Field[uuid.UUID]{Set: true, Value: in.CategoryID.ptr()}
	}
	if in.AssigneeID.Set {
		p.Assignee = tickets.Field[uuid.UUID]{Set: true, Value: in.AssigneeID.ptr()}
	}
	if in.DueAfterHours.Set {
		p.DueAfterHours = tickets.Field[int64]{Set: true, Value: in.DueAfterHours.ptr()}
	}
	return p
}

// GET /api/v1/departments/{dept}/templates
func (h *recurringHandlers) templates(w http.ResponseWriter, r *http.Request) {
	ts, err := h.svc.Templates(r.Context(), caller(r).DepartmentID, seesTags(r))
	if err != nil {
		h.writeError(w, err, "list templates")
		return
	}
	out := make([]templateJSON, len(ts))
	for i, t := range ts {
		out[i] = toTemplateJSON(t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// GET /api/v1/departments/{dept}/templates/{id}
func (h *recurringHandlers) template(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	t, err := h.svc.GetTemplate(r.Context(), caller(r).DepartmentID, id, seesTags(r))
	if err != nil {
		h.writeError(w, err, "get template")
		return
	}
	writeJSON(w, http.StatusOK, toTemplateJSON(t))
}

// POST /api/v1/departments/{dept}/templates
//
//	{name, title, description_md?, impact?, urgency?, priority?,
//	 category_id?, assignee_id?, requester_id? (default: you), due_after_hours?,
//	 tag_ids? (staff only)}
func (h *recurringHandlers) createTemplate(w http.ResponseWriter, r *http.Request) {
	var in templateRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	t, err := h.svc.CreateTemplate(r.Context(), actorFrom(r), caller(r).DepartmentID, in.patch(), seesTags(r))
	if err != nil {
		h.writeError(w, err, "create template")
		return
	}
	w.Header().Set("Location", r.URL.Path+"/"+t.ID.String())
	writeJSON(w, http.StatusCreated, toTemplateJSON(t))
}

// PATCH /api/v1/departments/{dept}/templates/{id}
func (h *recurringHandlers) updateTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in templateRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	t, err := h.svc.UpdateTemplate(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.patch(), seesTags(r))
	if err != nil {
		h.writeError(w, err, "update template")
		return
	}
	writeJSON(w, http.StatusOK, toTemplateJSON(t))
}

// DELETE /api/v1/departments/{dept}/templates/{id}
func (h *recurringHandlers) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteTemplate(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete template")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- Schedules ----

type scheduleJSON struct {
	ID               string      `json:"id"`
	TemplateID       string      `json:"template_id"`
	TemplateName     string      `json:"template_name"`
	RRule            string      `json:"rrule"`
	Timezone         string      `json:"timezone"`
	StartsAt         string      `json:"starts_at"` // local, in timezone
	Active           bool        `json:"active"`
	SkipIfOpen       bool        `json:"skip_if_open"`
	NextRunAt        *time.Time  `json:"next_run_at"`
	LastRunAt        *time.Time  `json:"last_run_at"`
	LastResult       *string     `json:"last_result"`
	LastTicketNumber *int64      `json:"last_ticket_number"`
	Upcoming         []time.Time `json:"upcoming"` // with the zone's offset
}

func toScheduleJSON(s recurring.Schedule) scheduleJSON {
	out := scheduleJSON{
		ID: s.ID.String(), TemplateID: s.TemplateID.String(), TemplateName: s.TemplateName,
		RRule: s.Rule, Timezone: s.Timezone, StartsAt: s.StartsAt.Format(recurring.LocalLayout),
		Active: s.Active, SkipIfOpen: s.SkipIfOpen, NextRunAt: utc(s.NextRunAt), LastRunAt: utc(s.LastRunAt),
		LastTicketNumber: s.LastTicketNumber, Upcoming: s.Upcoming,
	}
	if s.LastResult != "" {
		out.LastResult = &s.LastResult
	}
	if out.Upcoming == nil {
		out.Upcoming = []time.Time{}
	}
	return out
}

type scheduleRequest struct {
	TemplateID *uuid.UUID `json:"template_id"`
	RRule      *string    `json:"rrule"`
	Timezone   *string    `json:"timezone"`
	StartsAt   *string    `json:"starts_at"`
	Active     *bool      `json:"active"`
	SkipIfOpen *bool      `json:"skip_if_open"`
}

func (in scheduleRequest) patch() recurring.SchedulePatch {
	return recurring.SchedulePatch{
		Template: in.TemplateID, Rule: in.RRule, Timezone: in.Timezone, StartsAt: in.StartsAt,
		Active: in.Active, SkipIfOpen: in.SkipIfOpen,
	}
}

// GET /api/v1/departments/{dept}/schedules
func (h *recurringHandlers) schedules(w http.ResponseWriter, r *http.Request) {
	ss, err := h.svc.Schedules(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "list schedules")
		return
	}
	out := make([]scheduleJSON, len(ss))
	for i, s := range ss {
		out[i] = toScheduleJSON(s)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// GET /api/v1/departments/{dept}/schedules/{id}
func (h *recurringHandlers) schedule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	s, err := h.svc.GetSchedule(r.Context(), caller(r).DepartmentID, id)
	if err != nil {
		h.writeError(w, err, "get schedule")
		return
	}
	writeJSON(w, http.StatusOK, toScheduleJSON(s))
}

// POST /api/v1/departments/{dept}/schedules
//
//	{template_id, rrule, starts_at: "2026-01-14T09:00", timezone? (default:
//	 the instance's), active? (default true), skip_if_open? (default false)}
func (h *recurringHandlers) createSchedule(w http.ResponseWriter, r *http.Request) {
	var in scheduleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.CreateSchedule(r.Context(), actorFrom(r), caller(r).DepartmentID, in.patch())
	if err != nil {
		h.writeError(w, err, "create schedule")
		return
	}
	w.Header().Set("Location", r.URL.Path+"/"+s.ID.String())
	writeJSON(w, http.StatusCreated, toScheduleJSON(s))
}

// PATCH /api/v1/departments/{dept}/schedules/{id}
func (h *recurringHandlers) updateSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in scheduleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	s, err := h.svc.UpdateSchedule(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.patch())
	if err != nil {
		h.writeError(w, err, "update schedule")
		return
	}
	writeJSON(w, http.StatusOK, toScheduleJSON(s))
}

// DELETE /api/v1/departments/{dept}/schedules/{id}
func (h *recurringHandlers) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteSchedule(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete schedule")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type schedulePreviewRequest struct {
	RRule    string `json:"rrule"`
	Timezone string `json:"timezone"`
	StartsAt string `json:"starts_at"`
}

// POST /api/v1/departments/{dept}/schedules/preview
//
//	{rrule, starts_at, timezone?} → {upcoming: [...]}
//
// Shows what a rule means before saving it. POST because it is a
// computation on a body, not a resource; nothing is stored.
func (h *recurringHandlers) preview(w http.ResponseWriter, r *http.Request) {
	var in schedulePreviewRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	ts, err := h.svc.Preview(r.Context(), in.RRule, in.Timezone, in.StartsAt)
	if err != nil {
		h.writeError(w, err, "preview schedule")
		return
	}
	if ts == nil {
		ts = []time.Time{}
	}
	writeJSON(w, http.StatusOK, schedulePreviewJSON{Upcoming: ts})
}
