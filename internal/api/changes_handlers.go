// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/markdown"
	"github.com/kate-0713/linnet/internal/validate"
)

// maxChangeBody fits both plans at their longest however the JSON is
// escaped.
const maxChangeBody = 2 << 20

type changesHandlers struct {
	svc *changes.Service
	log *slog.Logger
}

type changeFileJSON struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

type changeSummaryJSON struct {
	Number       int64      `json:"number"`
	Key          string     `json:"key" doc:"e.g. IT-C12"`
	Title        string     `json:"title"`
	Type         string     `json:"type" enum:"standard,normal,emergency"`
	Risk         string     `json:"risk" enum:"low,medium,high"`
	Status       string     `json:"status" enum:"draft,awaiting_approval,scheduled,in_progress,completed,failed,rolled_back,reviewed"`
	PlannedStart *time.Time `json:"planned_start"`
	PlannedEnd   *time.Time `json:"planned_end"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type changeJSON struct {
	Number             int64            `json:"number"`
	Key                string           `json:"key" doc:"e.g. IT-C12"`
	Title              string           `json:"title"`
	Type               string           `json:"type" enum:"standard,normal,emergency"`
	Risk               string           `json:"risk" enum:"low,medium,high"`
	Status             string           `json:"status" enum:"draft,awaiting_approval,scheduled,in_progress,completed,failed,rolled_back,reviewed"`
	ImplementationMD   string           `json:"implementation_md"`
	ImplementationHTML string           `json:"implementation_html"`
	RollbackMD         string           `json:"rollback_md"`
	RollbackHTML       string           `json:"rollback_html"`
	PlannedStart       *time.Time       `json:"planned_start"`
	PlannedEnd         *time.Time       `json:"planned_end"`
	RaisedBy           authorJSON       `json:"raised_by"`
	StartedBy          *authorJSON      `json:"started_by"`
	StartedAt          *time.Time       `json:"started_at"`
	FinishedAt         *time.Time       `json:"finished_at"`
	ReviewedAt         *time.Time       `json:"reviewed_at"`
	Version            int64            `json:"version"`
	PlanVersion        int64            `json:"plan_version" doc:"goes up when what an approver approves changes"`
	CreatedAt          time.Time        `json:"created_at"`
	UpdatedAt          time.Time        `json:"updated_at"`
	Editable           bool             `json:"editable" doc:"whether you can edit it now"`
	NextStatuses       []string         `json:"next_statuses" doc:"where you can move it now"`
	Files              []changeFileJSON `json:"files"`
	FilesRemovable     bool             `json:"files_removable" doc:"false once work has started"`
	Approvals          []approvalJSON   `json:"approvals" doc:"the listed approvers"`
	Approved           bool             `json:"approved" doc:"every listed approver has approved"`
	NeedsApprover      bool             `json:"needs_approver" doc:"nobody is listed, or someone waiting can no longer approve"`
	CanDecide          bool             `json:"can_decide" doc:"whether you can approve or reject it now"`
	CanSetApprovers    bool             `json:"can_set_approvers" doc:"whether you can change who approves it now"`
	TemplateID         *string          `json:"template_id" doc:"the template a standard change was raised from, while it exists"`
}

type approvalJSON struct {
	Approver  authorJSON `json:"approver"`
	Decision  string     `json:"decision" enum:"pending,approved,rejected"`
	Comment   string     `json:"comment"`
	DecidedAt *time.Time `json:"decided_at"`
	Eligible  bool       `json:"eligible" doc:"false for a waiting approver who can no longer approve"`
	Self      bool       `json:"self" doc:"the approver raised the change, or submitted the template"`
}

type approverJSON struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Required    bool   `json:"required" doc:"has rejected this change, so stays listed"`
}

type changeEventJSON struct {
	ID        string          `json:"id"`
	Type      string          `json:"type" enum:"created,updated,status,file_added,file_removed,approvers,approved,rejected,submitted,withdrawn"`
	Actor     authorJSON      `json:"actor"`
	Before    json.RawMessage `json:"before"`
	After     json.RawMessage `json:"after"`
	CreatedAt time.Time       `json:"created_at"`
}

type changeTicketJSON struct {
	Number int64  `json:"number"`
	Key    string `json:"key"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

func toChangeFileJSON(f changes.File) changeFileJSON {
	return changeFileJSON{ID: f.ID.String(), Filename: f.Filename, ContentType: f.ContentType, Size: f.Size}
}

func plannedBounds(w *changes.Window) (start, end *time.Time) {
	if w == nil {
		return nil, nil
	}
	return utc(&w.Start), utc(&w.End)
}

func toChangeJSON(x changes.Change) changeJSON {
	out := changeJSON{
		Number: x.Number, Key: x.Key, Title: x.Title, Type: string(x.Type), Risk: string(x.Risk), Status: string(x.Status),
		ImplementationMD: x.Implementation, ImplementationHTML: markdown.ToHTML(x.Implementation),
		RollbackMD: x.Rollback, RollbackHTML: markdown.ToHTML(x.Rollback),
		RaisedBy:  authorJSON{ID: x.RaisedBy.String(), DisplayName: x.RaisedByName},
		StartedAt: utc(x.StartedAt), FinishedAt: utc(x.FinishedAt), ReviewedAt: utc(x.ReviewedAt),
		Version: x.Version, PlanVersion: x.PlanVersion, CreatedAt: x.CreatedAt.UTC(), UpdatedAt: x.UpdatedAt.UTC(),
		Editable: x.Editable, FilesRemovable: x.FilesRemovable, NextStatuses: []string{}, Files: []changeFileJSON{},
		Approvals: toApprovalsJSON(x.Approvals), Approved: x.Approved, NeedsApprover: x.NeedsApprover, CanDecide: x.CanDecide,
		CanSetApprovers: x.CanSetApprovers,
	}
	out.PlannedStart, out.PlannedEnd = plannedBounds(x.Planned)
	if x.TemplateID.Valid {
		id := x.TemplateID.UUID.String()
		out.TemplateID = &id
	}
	if x.StartedBy.Valid {
		out.StartedBy = &authorJSON{ID: x.StartedBy.UUID.String(), DisplayName: x.StartedByName}
	}
	for _, s := range x.Next {
		out.NextStatuses = append(out.NextStatuses, string(s))
	}
	for _, f := range x.Files {
		out.Files = append(out.Files, toChangeFileJSON(f))
	}
	return out
}

func changeCaller(r *http.Request) changes.Caller {
	sc, _ := ScopeFrom(r.Context())
	return changes.Caller{UserID: sc.UserID, DepartmentID: sc.DepartmentID, Perms: sc.Perms}
}

func (h *changesHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, changes.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, changes.ErrForbidden):
		writeProblem(w, http.StatusForbidden, "")
	case errors.Is(err, changes.ErrStale):
		writeProblem(w, http.StatusPreconditionFailed, "the change was updated since you loaded it; reload it and try again")
	case errors.Is(err, changes.ErrDecided):
		writeProblem(w, http.StatusConflict, "you have already decided on this plan")
	case errors.Is(err, changes.ErrLocked):
		writeProblem(w, http.StatusConflict, "the change can no longer be edited")
	case errors.Is(err, changes.ErrTransition):
		writeProblem(w, http.StatusConflict, "the status can't change like that")
	case errors.Is(err, changes.ErrNeedsApproval):
		writeProblem(w, http.StatusConflict, "the change needs approval first")
	case errors.Is(err, changes.ErrNoStore):
		writeProblem(w, http.StatusServiceUnavailable, "attachments are not available")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// pathChange reads a positive number from the path; a bad one is just not
// found.
func pathChange(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || n < 1 {
		writeProblem(w, http.StatusNotFound, "")
		return 0, false
	}
	return n, true
}

// change answers with the change and its ETag.
func (h *changesHandlers) change(w http.ResponseWriter, status int, x changes.Change, err error, op string) {
	if err != nil {
		h.writeError(w, err, op)
		return
	}
	w.Header().Set("ETag", versionETag(x.Version))
	writeJSON(w, status, toChangeJSON(x))
}

// GET /api/v1/departments/{dept}/changes
func (h *changesHandlers) list(w http.ResponseWriter, r *http.Request) {
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	f := changes.Filter{Text: query.Get("q"), Type: changes.Type(query.Get("type")), Risk: changes.Risk(query.Get("risk")), Page: p}
	f.Approval = changes.ApprovalFilter(query.Get("approval"))
	if len(f.Text) > maxSearchLen {
		writeProblem(w, http.StatusBadRequest, "q is too long")
		return
	}
	if v := query.Get("status"); v != "" {
		if len(v) > maxSearchLen {
			writeProblem(w, http.StatusBadRequest, "status is too long")
			return
		}
		for _, s := range strings.Split(v, ",") {
			f.Statuses = append(f.Statuses, changes.Status(s))
		}
	}
	items, next, err := h.svc.List(r.Context(), changeCaller(r), f)
	if err != nil {
		if !badCursor(w, err) {
			h.writeError(w, err, "list changes")
		}
		return
	}
	out := make([]changeSummaryJSON, len(items))
	for i, x := range items {
		out[i] = changeSummaryJSON{
			Number: x.Number, Key: x.Key, Title: x.Title, Type: string(x.Type), Risk: string(x.Risk),
			Status: string(x.Status), UpdatedAt: x.UpdatedAt.UTC(),
		}
		out[i].PlannedStart, out[i].PlannedEnd = plannedBounds(x.Planned)
	}
	writePage(w, out, next)
}

type createChangeRequest struct {
	Title            string     `json:"title"`
	Type             string     `json:"type" enum:"normal,emergency"`
	Risk             string     `json:"risk" enum:"low,medium,high"`
	ImplementationMD string     `json:"implementation_md,omitempty" doc:"Markdown"`
	RollbackMD       string     `json:"rollback_md,omitempty" doc:"Markdown"`
	PlannedStart     *time.Time `json:"planned_start" doc:"give both ends or neither"`
	PlannedEnd       *time.Time `json:"planned_end"`
}

// planned builds the window from its two ends.
func planned(start, end *time.Time) (*changes.Window, error) {
	switch {
	case start == nil && end == nil:
		return nil, nil
	case start == nil:
		return nil, validate.FieldErrors{"planned_start": "give both a start and an end, or neither"}
	case end == nil:
		return nil, validate.FieldErrors{"planned_end": "give both a start and an end, or neither"}
	}
	return &changes.Window{Start: *start, End: *end}, nil
}

// POST /api/v1/departments/{dept}/changes
func (h *changesHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in createChangeRequest
	if decodeJSONUpTo(w, r, &in, maxChangeBody) != nil {
		return
	}
	window, err := planned(in.PlannedStart, in.PlannedEnd)
	if err != nil {
		h.writeError(w, err, "create change")
		return
	}
	x, err := h.svc.Create(r.Context(), changeCaller(r), changes.Content{
		Title: in.Title, Type: changes.Type(in.Type), Risk: changes.Risk(in.Risk),
		Implementation: in.ImplementationMD, Rollback: in.RollbackMD, Planned: window,
	})
	h.change(w, http.StatusCreated, x, err, "create change")
}

// GET /api/v1/departments/{dept}/changes/{change}
func (h *changesHandlers) get(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	x, err := h.svc.Get(r.Context(), changeCaller(r), n)
	h.change(w, http.StatusOK, x, err, "get change")
}

type updateChangeRequest struct {
	Title            *string             `json:"title,omitempty"`
	Type             *string             `json:"type,omitempty" enum:"normal,emergency" doc:"drafts only"`
	Risk             *string             `json:"risk,omitempty" enum:"low,medium,high"`
	ImplementationMD *string             `json:"implementation_md,omitempty"`
	RollbackMD       *string             `json:"rollback_md,omitempty"`
	PlannedStart     optional[time.Time] `json:"planned_start" doc:"null to clear, with planned_end"`
	PlannedEnd       optional[time.Time] `json:"planned_end"`
}

func (in updateChangeRequest) apply(c *changes.Content) error {
	set := func(to *string, v *string) {
		if v != nil {
			*to = *v
		}
	}
	set(&c.Title, in.Title)
	set(&c.Implementation, in.ImplementationMD)
	set(&c.Rollback, in.RollbackMD)
	if in.Type != nil {
		c.Type = changes.Type(*in.Type)
	}
	if in.Risk != nil {
		c.Risk = changes.Risk(*in.Risk)
	}
	if !in.PlannedStart.Set && !in.PlannedEnd.Set {
		return nil
	}
	var start, end *time.Time
	if c.Planned != nil {
		start, end = &c.Planned.Start, &c.Planned.End
	}
	if in.PlannedStart.Set {
		start = in.PlannedStart.ptr()
	}
	if in.PlannedEnd.Set {
		end = in.PlannedEnd.ptr()
	}
	window, err := planned(start, end)
	c.Planned = window
	return err
}

// PATCH /api/v1/departments/{dept}/changes/{change}
func (h *changesHandlers) update(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	var in updateChangeRequest
	if decodeJSONUpTo(w, r, &in, maxChangeBody) != nil {
		return
	}
	x, err := h.svc.Update(r.Context(), changeCaller(r), n, in.apply, changes.IfMatch(ifMatch(r)))
	h.change(w, http.StatusOK, x, err, "update change")
}

type changeStatusRequest struct {
	Status string `json:"status" enum:"draft,awaiting_approval,in_progress,completed,failed,rolled_back,reviewed"`
	Note   string `json:"note,omitempty" doc:"kept in the change's trail"`
	// Named when submitting a normal change or starting an emergency one.
	Approvers []uuid.UUID `json:"approvers,omitempty" doc:"user IDs; needed to submit a normal change or start an emergency one"`
}

// POST /api/v1/departments/{dept}/changes/{change}/status
func (h *changesHandlers) status(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	var in changeStatusRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.Transition(r.Context(), changeCaller(r), actorFrom(r), n,
		changes.Move{To: changes.Status(in.Status), Note: in.Note, Approvers: in.Approvers}, changes.IfMatch(ifMatch(r)))
	h.change(w, http.StatusOK, x, err, "move change")
}

type changeDecisionRequest struct {
	Decision    string `json:"decision" enum:"approve,reject"`
	Comment     string `json:"comment,omitempty" doc:"required to reject"`
	PlanVersion int64  `json:"plan_version" doc:"the plan_version you read"`
}

// decodeDecision reads an approver's answer, about a change or a template.
func decodeDecision(w http.ResponseWriter, r *http.Request) (changes.Decision, bool) {
	var in changeDecisionRequest
	if decodeJSON(w, r, &in) != nil {
		return changes.Decision{}, false
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		writeValidation(w, validate.FieldErrors{"decision": "choose approve or reject"})
		return changes.Decision{}, false
	}
	return changes.Decision{Approve: in.Decision == "approve", Comment: in.Comment, PlanVersion: in.PlanVersion}, true
}

// POST /api/v1/departments/{dept}/changes/{change}/decision
//
// Needs change.approve, which no token scope grants: a person decides.
func (h *changesHandlers) decide(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	d, ok := decodeDecision(w, r)
	if !ok {
		return
	}
	x, err := h.svc.Decide(r.Context(), changeCaller(r), actorFrom(r), n, d)
	h.change(w, http.StatusOK, x, err, "decide change")
}

// GET /api/v1/departments/{dept}/changes/{change}/approvers
func (h *changesHandlers) candidates(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	people, err := h.svc.Candidates(r.Context(), changeCaller(r), n)
	if err != nil {
		h.writeError(w, err, "approver candidates")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": toApproversJSON(people)})
}

func toApproversJSON(people []changes.Person) []approverJSON {
	out := make([]approverJSON, len(people))
	for i, p := range people {
		out[i] = approverJSON{ID: p.ID.String(), DisplayName: p.Name, Required: p.Required}
	}
	return out
}

type changeApproversRequest struct {
	Approvers []uuid.UUID `json:"approvers" doc:"user IDs: the whole list"`
}

// PUT /api/v1/departments/{dept}/changes/{change}/approvers
func (h *changesHandlers) setApprovers(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	var in changeApproversRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.SetApprovers(r.Context(), changeCaller(r), n, in.Approvers, changes.IfMatch(ifMatch(r)))
	h.change(w, http.StatusOK, x, err, "set approvers")
}

// GET /api/v1/departments/{dept}/changes/{change}/events
func (h *changesHandlers) events(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	events, next, err := h.svc.Events(r.Context(), changeCaller(r), n, p)
	if err != nil {
		if !badCursor(w, err) {
			h.writeError(w, err, "change events")
		}
		return
	}
	writePage(w, toChangeEventsJSON(events), next)
}

func toChangeEventsJSON(events []changes.Event) []changeEventJSON {
	out := make([]changeEventJSON, len(events))
	for i, e := range events {
		out[i] = changeEventJSON{
			ID: e.ID.String(), Type: e.Type, Actor: authorJSON{ID: e.ActorID.String(), DisplayName: e.ActorName},
			Before: e.Before, After: e.After, CreatedAt: e.CreatedAt.UTC(),
		}
	}
	return out
}

// GET /api/v1/departments/{dept}/changes/{change}/tickets
func (h *changesHandlers) tickets(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	list, err := h.svc.Tickets(r.Context(), changeCaller(r), n)
	if err != nil {
		h.writeError(w, err, "change tickets")
		return
	}
	out := make([]changeTicketJSON, len(list))
	for i, t := range list {
		out[i] = changeTicketJSON{Number: t.Number, Key: t.Key, Title: t.Title, Status: t.Status}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type linkTicketRequest struct {
	Number int64 `json:"number" doc:"IT-1042 is 1042"`
}

// POST /api/v1/departments/{dept}/changes/{change}/tickets
func (h *changesHandlers) linkTicket(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	var in linkTicketRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.svc.LinkTicket(r.Context(), changeCaller(r), actorFrom(r), n, in.Number); err != nil {
		h.writeError(w, err, "link ticket")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/v1/departments/{dept}/changes/{change}/tickets/{ticket}
func (h *changesHandlers) unlinkTicket(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	ticket, ok := pathChange(w, r, "ticket")
	if !ok {
		return
	}
	if err := h.svc.UnlinkTicket(r.Context(), changeCaller(r), actorFrom(r), n, ticket); err != nil {
		h.writeError(w, err, "unlink ticket")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/departments/{dept}/changes/{change}/files
//
//	Content-Type: multipart/form-data, one part "file" with a filename
func (h *changesHandlers) addFile(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	// Authenticated and CSRF-checked by now, as for ticket uploads.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(transferDeadline))
	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxFileSize+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "send the file as multipart/form-data")
		return
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() == "" {
		writeProblem(w, http.StatusBadRequest, `send one part named "file", with a filename`)
		return
	}
	f, err := h.svc.AddFile(r.Context(), changeCaller(r), n, part.FileName(), part)
	var maxErr *http.MaxBytesError
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, toChangeFileJSON(f))
	case errors.As(err, &maxErr), errors.Is(err, attachments.ErrTooLarge),
		errors.Is(err, attachments.ErrTypeNotAllowed), errors.Is(err, attachments.ErrContentMismatch):
		writeRejectedFile(w, attachments.CleanFilename(part.FileName()), err)
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, multipart.ErrMessageTooLarge):
		writeProblem(w, http.StatusBadRequest, "the upload could not be read")
	default:
		h.writeError(w, err, "add file")
	}
}

// GET /api/v1/departments/{dept}/changes/{change}/files/{file}
//
// Always a download, as for ticket attachments.
func (h *changesHandlers) file(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	id, ok := pathID(w, r, "file")
	if !ok {
		return
	}
	f, content, err := h.svc.OpenFile(r.Context(), changeCaller(r), n, id)
	if err != nil {
		h.writeError(w, err, "open file")
		return
	}
	defer content.Close()
	serveDownload(w, r, f.Filename, f.ContentType, hex.EncodeToString(f.SHA256), f.CreatedAt, content)
}

// DELETE /api/v1/departments/{dept}/changes/{change}/files/{file}
func (h *changesHandlers) removeFile(w http.ResponseWriter, r *http.Request) {
	n, ok := pathChange(w, r, "change")
	if !ok {
		return
	}
	id, ok := pathID(w, r, "file")
	if !ok {
		return
	}
	if err := h.svc.RemoveFile(r.Context(), changeCaller(r), n, id); err != nil {
		h.writeError(w, err, "remove file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
