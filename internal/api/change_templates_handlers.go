// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/markdown"
)

// Standard change templates (ADR 39).

type changeTemplateSummaryJSON struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Title           string    `json:"title" doc:"what changes raised from it are called"`
	Risk            string    `json:"risk" enum:"low,medium,high"`
	DurationMinutes int64     `json:"duration_minutes"`
	Status          string    `json:"status" enum:"draft,awaiting_approval,approved"`
	CanRaise        bool      `json:"can_raise" doc:"whether you can raise a change from it now"`
	CanDecide       bool      `json:"can_decide" doc:"it is waiting for you to approve or reject it"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type changeTemplateJSON struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Title              string         `json:"title" doc:"what changes raised from it are called"`
	Risk               string         `json:"risk" enum:"low,medium,high"`
	ImplementationMD   string         `json:"implementation_md"`
	ImplementationHTML string         `json:"implementation_html"`
	RollbackMD         string         `json:"rollback_md"`
	RollbackHTML       string         `json:"rollback_html"`
	DurationMinutes    int64          `json:"duration_minutes"`
	Status             string         `json:"status" enum:"draft,awaiting_approval,approved"`
	CreatedBy          authorJSON     `json:"created_by"`
	SubmittedBy        *authorJSON    `json:"submitted_by" doc:"who asked for this version's approval"`
	Version            int64          `json:"version"`
	PlanVersion        int64          `json:"plan_version" doc:"goes up when what an approver approves changes"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
	Editable           bool           `json:"editable" doc:"whether you can edit or delete it"`
	CanSubmit          bool           `json:"can_submit"`
	CanWithdraw        bool           `json:"can_withdraw"`
	CanRaise           bool           `json:"can_raise" doc:"whether you can raise a change from it now"`
	Approvals          []approvalJSON `json:"approvals" doc:"the listed approvers"`
	NeedsApprover      bool           `json:"needs_approver" doc:"nobody is listed, or someone waiting can no longer approve"`
	CanDecide          bool           `json:"can_decide" doc:"whether you can approve or reject it now"`
	CanSetApprovers    bool           `json:"can_set_approvers" doc:"whether you can change who approves it now"`
}

func toApprovalsJSON(list []changes.Approval) []approvalJSON {
	out := make([]approvalJSON, len(list))
	for i, a := range list {
		decision := string(a.Decision)
		if a.Decision == changes.Pending {
			decision = "pending"
		}
		out[i] = approvalJSON{
			Approver: authorJSON{ID: a.UserID.String(), DisplayName: a.Name}, Decision: decision,
			Comment: a.Comment, DecidedAt: utc(a.DecidedAt), Eligible: a.Eligible, Self: a.Self,
		}
	}
	return out
}

func toChangeTemplateJSON(t changes.Template) changeTemplateJSON {
	out := changeTemplateJSON{
		ID: t.ID.String(), Name: t.Name, Title: t.Title, Risk: string(t.Risk),
		ImplementationMD: t.Implementation, ImplementationHTML: markdown.ToHTML(t.Implementation),
		RollbackMD: t.Rollback, RollbackHTML: markdown.ToHTML(t.Rollback),
		DurationMinutes: int64(t.Duration / time.Minute), Status: string(t.Status),
		CreatedBy: authorJSON{ID: t.CreatedBy.String(), DisplayName: t.CreatedByName},
		Version:   t.Version, PlanVersion: t.PlanVersion, CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC(),
		Editable: t.Editable, CanSubmit: t.CanSubmit, CanWithdraw: t.CanWithdraw, CanRaise: t.CanRaise,
		Approvals: toApprovalsJSON(t.Approvals), NeedsApprover: t.NeedsApprover, CanDecide: t.CanDecide,
		CanSetApprovers: t.CanSetApprovers,
	}
	if t.SubmittedBy.Valid {
		out.SubmittedBy = &authorJSON{ID: t.SubmittedBy.UUID.String(), DisplayName: t.SubmittedByName}
	}
	return out
}

func (h *changesHandlers) writeTemplateError(w http.ResponseWriter, err error, op string) {
	switch {
	case errors.Is(err, changes.ErrStale):
		writeProblem(w, http.StatusPreconditionFailed, "the template was updated since you loaded it; reload it and try again")
	case errors.Is(err, changes.ErrNotApproved):
		writeProblem(w, http.StatusConflict, "the template isn't approved")
	case errors.Is(err, changes.ErrInUse):
		writeProblem(w, http.StatusConflict, "the template is used by a schedule; delete or move the schedule first")
	default:
		h.writeError(w, err, op)
	}
}

// template answers with the template and its ETag.
func (h *changesHandlers) template(w http.ResponseWriter, status int, t changes.Template, err error, op string) {
	if err != nil {
		h.writeTemplateError(w, err, op)
		return
	}
	w.Header().Set("ETag", versionETag(t.Version))
	writeJSON(w, status, toChangeTemplateJSON(t))
}

// GET /api/v1/departments/{dept}/change-templates
func (h *changesHandlers) templates(w http.ResponseWriter, r *http.Request) {
	list, err := h.svc.Templates(r.Context(), changeCaller(r))
	if err != nil {
		h.writeTemplateError(w, err, "list change templates")
		return
	}
	out := make([]changeTemplateSummaryJSON, len(list))
	for i, t := range list {
		out[i] = changeTemplateSummaryJSON{
			ID: t.ID.String(), Name: t.Name, Title: t.Title, Risk: string(t.Risk),
			DurationMinutes: int64(t.Duration / time.Minute), Status: string(t.Status),
			CanRaise: t.CanRaise, CanDecide: t.CanDecide, UpdatedAt: t.UpdatedAt.UTC(),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type createChangeTemplateRequest struct {
	Name             string `json:"name"`
	Title            string `json:"title"`
	Risk             string `json:"risk" enum:"low,medium,high"`
	ImplementationMD string `json:"implementation_md,omitempty" doc:"Markdown"`
	RollbackMD       string `json:"rollback_md,omitempty" doc:"Markdown"`
	DurationMinutes  int64  `json:"duration_minutes" doc:"how long the work takes, up to 30 days"`
}

// minutes turns a number from a request into a duration. Numbers out of
// range become zero, so a huge one can't wrap round to a valid length.
func minutes(n int64) time.Duration {
	if n < 0 || n > int64(changes.MaxDuration/time.Minute) {
		return 0
	}
	return time.Duration(n) * time.Minute
}

// POST /api/v1/departments/{dept}/change-templates
func (h *changesHandlers) createTemplate(w http.ResponseWriter, r *http.Request) {
	var in createChangeTemplateRequest
	if decodeJSONUpTo(w, r, &in, maxChangeBody) != nil {
		return
	}
	t, err := h.svc.CreateTemplate(r.Context(), changeCaller(r), actorFrom(r), changes.TemplateContent{
		Name: in.Name, Title: in.Title, Risk: changes.Risk(in.Risk),
		Implementation: in.ImplementationMD, Rollback: in.RollbackMD, Duration: minutes(in.DurationMinutes),
	})
	h.template(w, http.StatusCreated, t, err, "create change template")
}

// GET /api/v1/departments/{dept}/change-templates/{id}
func (h *changesHandlers) getTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	t, err := h.svc.GetTemplate(r.Context(), changeCaller(r), id)
	h.template(w, http.StatusOK, t, err, "get change template")
}

type updateChangeTemplateRequest struct {
	Name             *string `json:"name,omitempty"`
	Title            *string `json:"title,omitempty"`
	Risk             *string `json:"risk,omitempty" enum:"low,medium,high"`
	ImplementationMD *string `json:"implementation_md,omitempty"`
	RollbackMD       *string `json:"rollback_md,omitempty"`
	DurationMinutes  *int64  `json:"duration_minutes,omitempty"`
}

func (in updateChangeTemplateRequest) apply(d *changes.TemplateContent) error {
	set := func(to *string, v *string) {
		if v != nil {
			*to = *v
		}
	}
	set(&d.Name, in.Name)
	set(&d.Title, in.Title)
	set(&d.Implementation, in.ImplementationMD)
	set(&d.Rollback, in.RollbackMD)
	if in.Risk != nil {
		d.Risk = changes.Risk(*in.Risk)
	}
	if in.DurationMinutes != nil {
		d.Duration = minutes(*in.DurationMinutes)
	}
	return nil
}

// PATCH /api/v1/departments/{dept}/change-templates/{id}
func (h *changesHandlers) updateTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in updateChangeTemplateRequest
	if decodeJSONUpTo(w, r, &in, maxChangeBody) != nil {
		return
	}
	t, err := h.svc.UpdateTemplate(r.Context(), changeCaller(r), actorFrom(r), id, in.apply, changes.IfMatch(ifMatch(r)))
	h.template(w, http.StatusOK, t, err, "update change template")
}

// DELETE /api/v1/departments/{dept}/change-templates/{id}
func (h *changesHandlers) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteTemplate(r.Context(), changeCaller(r), actorFrom(r), id); err != nil {
		h.writeTemplateError(w, err, "delete change template")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/departments/{dept}/change-templates/{id}/submit
func (h *changesHandlers) submitTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in changeApproversRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	t, err := h.svc.SubmitTemplate(r.Context(), changeCaller(r), actorFrom(r), id, in.Approvers, changes.IfMatch(ifMatch(r)))
	h.template(w, http.StatusOK, t, err, "submit change template")
}

// PUT /api/v1/departments/{dept}/change-templates/{id}/approvers
func (h *changesHandlers) setTemplateApprovers(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in changeApproversRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	t, err := h.svc.SetTemplateApprovers(r.Context(), changeCaller(r), id, in.Approvers, changes.IfMatch(ifMatch(r)))
	h.template(w, http.StatusOK, t, err, "set template approvers")
}

// GET /api/v1/departments/{dept}/change-templates/{id}/approvers
func (h *changesHandlers) templateCandidates(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	people, err := h.svc.TemplateCandidates(r.Context(), changeCaller(r), id)
	if err != nil {
		h.writeTemplateError(w, err, "template approver candidates")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": toApproversJSON(people)})
}

// POST /api/v1/departments/{dept}/change-templates/{id}/decision
//
// Needs change.approve, which no token scope grants: a person decides.
func (h *changesHandlers) decideTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	d, ok := decodeDecision(w, r)
	if !ok {
		return
	}
	t, err := h.svc.DecideTemplate(r.Context(), changeCaller(r), actorFrom(r), id, d)
	h.template(w, http.StatusOK, t, err, "decide change template")
}

// POST /api/v1/departments/{dept}/change-templates/{id}/withdraw
func (h *changesHandlers) withdrawTemplate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	t, err := h.svc.WithdrawTemplate(r.Context(), changeCaller(r), actorFrom(r), id, changes.IfMatch(ifMatch(r)))
	h.template(w, http.StatusOK, t, err, "withdraw change template")
}

// GET /api/v1/departments/{dept}/change-templates/{id}/events
func (h *changesHandlers) templateEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	events, next, err := h.svc.TemplateEvents(r.Context(), changeCaller(r), id, p)
	if err != nil {
		if !badCursor(w, err) {
			h.writeTemplateError(w, err, "template events")
		}
		return
	}
	writePage(w, toChangeEventsJSON(events), next)
}

type raiseStandardRequest struct {
	PlannedStart time.Time `json:"planned_start" doc:"the end follows from the template's duration"`
}

// POST /api/v1/departments/{dept}/change-templates/{id}/raise
func (h *changesHandlers) raise(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in raiseStandardRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.Raise(r.Context(), changeCaller(r), id, in.PlannedStart)
	if err != nil {
		h.writeTemplateError(w, err, "raise standard change")
		return
	}
	h.change(w, http.StatusCreated, x, nil, "raise standard change")
}
