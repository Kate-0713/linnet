// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/markdown"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

type ticketsHandlers struct {
	svc  *tickets.Service
	rbac *rbac.Store
	log  *slog.Logger
}

type personJSON struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

func toPersonJSON(p tickets.Person) personJSON {
	return personJSON{ID: p.ID.String(), Username: p.Username, DisplayName: p.DisplayName}
}

type catRefJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ticketJSON struct {
	ID                 string      `json:"id"`
	Key                string      `json:"key"`
	Number             int64       `json:"number"`
	DepartmentID       string      `json:"department_id"`
	Title              string      `json:"title"`
	DescriptionMD      string      `json:"description_md"`
	DescriptionHTML    string      `json:"description_html"`
	Status             string      `json:"status" enum:"new,open,waiting_requester,waiting_third_party,resolved,closed"`
	Impact             string      `json:"impact" enum:"high,medium,low"`
	Urgency            string      `json:"urgency" enum:"high,medium,low"`
	Priority           string      `json:"priority" enum:"critical,high,medium,low,planning"`
	PriorityOverridden bool        `json:"priority_overridden"`
	DueAt              *time.Time  `json:"due_at"`
	Requester          personJSON  `json:"requester"`
	Assignee           *personJSON `json:"assignee"`
	Category           *catRefJSON `json:"category"`
	CreatedAt          time.Time   `json:"created_at"`
	UpdatedAt          time.Time   `json:"updated_at"`
	// Version is the ticket's ETag without quotes (ADR 22): send
	// If-Match: "v<version>" to update only if it hasn't changed.
	Version    int64      `json:"version"`
	ResolvedAt *time.Time `json:"resolved_at"`
	ClosedAt   *time.Time `json:"closed_at"`
	// Recurring tickets: the template and schedule that raised it (null
	// once deleted), and whether it stands in for missed runs.
	TemplateID *uuid.UUID `json:"template_id"`
	ScheduleID *uuid.UUID `json:"schedule_id"`
	CatchUp    bool       `json:"catch_up"`
	// Staff only: absent (not empty) for callers who may not see tags.
	Tags *[]tagRefJSON `json:"tags,omitempty"`
	// Staff only too: absent for others, and when no policy applies.
	SLAPolicy *policyRefJSON `json:"sla_policy,omitempty"`
	// SLA clocks; staff only, absent for others.
	SLA *slaJSON `json:"sla,omitempty"`
}

type slaJSON struct {
	Response   *slaTimerJSON `json:"response"`
	Resolution *slaTimerJSON `json:"resolution"`
}

type slaTimerJSON struct {
	State       string     `json:"state"` // running, paused or stopped
	TargetMins  *int       `json:"target_mins"`
	ElapsedMins int        `json:"elapsed_mins"`
	DueAt       *time.Time `json:"due_at"` // running timers with a target
	StoppedAt   *time.Time `json:"stopped_at"`
	WarnedAt    *time.Time `json:"warned_at"`
	BreachedAt  *time.Time `json:"breached_at"`
}

func toSLATimerJSON(t *tickets.SLATimer) *slaTimerJSON {
	if t == nil {
		return nil
	}
	return &slaTimerJSON{
		State: t.State, TargetMins: t.TargetMins, ElapsedMins: int(t.Elapsed / time.Minute),
		DueAt: utc(t.DueAt), StoppedAt: utc(t.StoppedAt), WarnedAt: utc(t.WarnedAt), BreachedAt: utc(t.BreachedAt),
	}
}

type policyRefJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type tagRefJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Colour   string `json:"colour"`
	Archived bool   `json:"archived"`
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func toTicketJSON(t tickets.Ticket) ticketJSON {
	out := ticketJSON{
		ID: t.ID.String(), Key: t.Key, Number: t.Number, DepartmentID: t.DepartmentID.String(),
		Title: t.Title, DescriptionMD: t.DescriptionMD, DescriptionHTML: markdown.ToHTML(t.DescriptionMD),
		Status: string(t.Status), Impact: string(t.Impact), Urgency: string(t.Urgency),
		Priority: string(t.Priority), PriorityOverridden: t.PriorityOverridden, DueAt: utc(t.DueAt),
		Requester: toPersonJSON(t.Requester), CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC(), Version: t.Version,
		ResolvedAt: utc(t.ResolvedAt), ClosedAt: utc(t.ClosedAt),
		TemplateID: t.TemplateID, ScheduleID: t.ScheduleID, CatchUp: t.CatchUp,
	}
	if t.Assignee != nil {
		p := toPersonJSON(*t.Assignee)
		out.Assignee = &p
	}
	if t.Category != nil {
		out.Category = &catRefJSON{ID: t.Category.ID.String(), Name: t.Category.Name}
	}
	if t.Tags != nil {
		tags := make([]tagRefJSON, len(t.Tags))
		for i, g := range t.Tags {
			tags[i] = tagRefJSON{ID: g.ID.String(), Name: g.Name, Colour: g.Colour, Archived: g.Archived}
		}
		out.Tags = &tags
	}
	if t.SLAPolicy != nil {
		out.SLAPolicy = &policyRefJSON{ID: t.SLAPolicy.ID.String(), Name: t.SLAPolicy.Name}
	}
	if t.SLA != nil {
		out.SLA = &slaJSON{Response: toSLATimerJSON(t.SLA.Response), Resolution: toSLATimerJSON(t.SLA.Resolution)}
	}
	return out
}

type messageJSON struct {
	ID          string           `json:"id"`
	Author      personJSON       `json:"author"`
	BodyMD      string           `json:"body_md"`
	BodyHTML    string           `json:"body_html"`
	Visibility  string           `json:"visibility" enum:"public,internal"`
	Attachments []attachmentJSON `json:"attachments"`
	CreatedAt   time.Time        `json:"created_at"`
}

func toMessageJSON(m tickets.Message) messageJSON {
	return messageJSON{
		ID: m.ID.String(), Author: toPersonJSON(m.Author), BodyMD: m.BodyMD, BodyHTML: markdown.ToHTML(m.BodyMD),
		Visibility: string(m.Visibility), Attachments: toAttachmentsJSON(m.Attachments), CreatedAt: m.CreatedAt.UTC(),
	}
}

// caller turns the request's resolved department scope into a tickets.Caller.
func caller(r *http.Request) tickets.Caller {
	sc, _ := ScopeFrom(r.Context())
	return tickets.Caller{UserID: sc.UserID, DepartmentID: sc.DepartmentID, Perms: sc.Perms}
}

func pathNumber(w http.ResponseWriter, r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil || n < 1 {
		writeProblem(w, http.StatusNotFound, "")
		return 0, false
	}
	return n, true
}

func (h *ticketsHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, tickets.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, tickets.ErrForbidden):
		writeProblem(w, http.StatusForbidden, "")
	case errors.Is(err, tickets.ErrClosed):
		writeProblem(w, http.StatusConflict, "the ticket is closed")
	case errors.Is(err, tickets.ErrStale):
		writeProblem(w, http.StatusPreconditionFailed, "the ticket changed since you loaded it (If-Match); reload it and try again")
	case errors.Is(err, tickets.ErrInvalidTransition):
		writeProblem(w, http.StatusConflict, "that status change isn't allowed")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

type createTicketRequest struct {
	Title       string      `json:"title"`
	Description string      `json:"description_md,omitempty" doc:"Markdown"`
	RequesterID *uuid.UUID  `json:"requester_id"`
	AssigneeID  *uuid.UUID  `json:"assignee_id"`
	Impact      string      `json:"impact,omitempty" enum:"high,medium,low" doc:"default medium"`
	Urgency     string      `json:"urgency,omitempty" enum:"high,medium,low" doc:"default medium"`
	Priority    *string     `json:"priority" enum:"critical,high,medium,low,planning" doc:"overrides the impact × urgency matrix; needs ticket.update"`
	DueAt       *time.Time  `json:"due_at"`
	CategoryID  *uuid.UUID  `json:"category_id"`
	TagIDs      []uuid.UUID `json:"tag_ids"` // staff only
}

// POST /api/v1/departments/{dept}/tickets
func (h *ticketsHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in createTicketRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	ci := tickets.CreateInput{
		Title: in.Title, Description: in.Description, Requester: in.RequesterID, Assignee: in.AssigneeID, Category: in.CategoryID,
		Impact: tickets.Level(in.Impact), Urgency: tickets.Level(in.Urgency), DueAt: in.DueAt, Tags: in.TagIDs,
	}
	if in.Priority != nil {
		p := tickets.Priority(*in.Priority)
		ci.Priority = &p
	}
	t, err := h.svc.Create(r.Context(), caller(r), ci)
	if err != nil {
		h.writeError(w, err, "create ticket")
		return
	}
	w.Header().Set("Location", r.URL.Path+"/"+strconv.FormatInt(t.Number, 10))
	setTicketETag(w, t)
	writeJSON(w, http.StatusCreated, toTicketJSON(t))
}

// GET /api/v1/departments/{dept}/tickets
//
//	?filter=<query>   the ticket query language, as in saved views (see
//	                  tickets.ParseQuery); ?q= is the same, for the UI
//	?view=<id>        start from a saved view's query (q adds to it)
//	?status=a,b  ?assignee=<id>|me|none  ?requester=<id>|me  ?category=<id>
//	                  individual filters, combined with q
//	?sort=newest|oldest|updated|priority|relevance  ?cursor=  ?limit=
func (h *ticketsHandlers) list(w http.ResponseWriter, r *http.Request) {
	c := caller(r)
	qs := r.URL.Query()
	bad := func(msg string) { writeProblem(w, http.StatusBadRequest, msg) }

	// ?filter= is the documented name (the saved-view syntax); ?q= is
	// what the UI's search box sends. Both may be given.
	query := strings.TrimSpace(qs.Get("filter") + " " + qs.Get("q"))
	if v := qs.Get("view"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			bad("invalid view")
			return
		}
		view, err := h.svc.View(r.Context(), c, id)
		if err != nil {
			h.writeError(w, err, "load view")
			return
		}
		query = strings.TrimSpace(view.Query + " " + query)
	}
	f, err := tickets.ParseQuery(query, c.UserID)
	if err != nil {
		h.writeError(w, err, "parse query")
		return
	}

	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	f.Limit = p.Limit
	if v := qs.Get("status"); v != "" {
		f.Statuses = nil
		for _, s := range strings.Split(v, ",") {
			f.Statuses = append(f.Statuses, tickets.Status(strings.TrimSpace(s)))
		}
	}
	parseID := func(key string) (*uuid.UUID, bool, bool) {
		v := qs.Get(key)
		switch v {
		case "":
			return nil, false, true
		case "me":
			return &c.UserID, true, true
		}
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, false, false
		}
		return &id, true, true
	}
	if v := qs.Get("assignee"); v == "none" {
		f.Assignee, f.AssigneeName, f.Unassigned = nil, "", true
	} else if id, set, ok := parseID("assignee"); !ok {
		bad("assignee must be a user ID, me or none")
		return
	} else if set {
		f.Assignee, f.AssigneeName, f.Unassigned = id, "", false
	}
	if id, set, ok := parseID("requester"); !ok {
		bad("requester must be a user ID or me")
		return
	} else if set {
		f.Requester, f.RequesterName = id, ""
	}
	if v := qs.Get("category"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			bad("invalid category")
			return
		}
		f.Category, f.CategoryName, f.NoCategory = &id, "", false
	}
	if v := qs.Get("sort"); v != "" {
		f.Sort = v
	}
	f.Cursor = p.Cursor

	ts, next, err := h.svc.List(r.Context(), c, f)
	if badCursor(w, err) {
		return
	}
	if err != nil {
		h.writeError(w, err, "list tickets")
		return
	}
	out := make([]ticketJSON, len(ts))
	for i, t := range ts {
		out[i] = toTicketJSON(t)
	}
	writePage(w, out, next)
}

type viewJSON struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Query     string    `json:"query"`
	Shared    bool      `json:"shared"`
	Editable  bool      `json:"editable"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

func toViewJSON(v tickets.View) viewJSON {
	return viewJSON{ID: v.ID.String(), Name: v.Name, Query: v.Query, Shared: v.Shared, Editable: v.Mine, UpdatedAt: v.UpdatedAt.UTC()}
}

// GET /api/v1/departments/{dept}/views
func (h *ticketsHandlers) views(w http.ResponseWriter, r *http.Request) {
	vs, err := h.svc.Views(r.Context(), caller(r))
	if err != nil {
		h.writeError(w, err, "list views")
		return
	}
	out := make([]viewJSON, len(vs))
	for i, v := range vs {
		out[i] = toViewJSON(v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type createViewRequest struct {
	Name   string `json:"name"`
	Query  string `json:"query"`
	Shared bool   `json:"shared"`
}

// POST /api/v1/departments/{dept}/views  {name, query, shared?}
func (h *ticketsHandlers) createView(w http.ResponseWriter, r *http.Request) {
	var in createViewRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	v, err := h.svc.CreateView(r.Context(), caller(r), in.Name, in.Query, in.Shared)
	if err != nil {
		h.writeError(w, err, "create view")
		return
	}
	writeJSON(w, http.StatusCreated, toViewJSON(v))
}

type updateViewRequest struct {
	Name  *string `json:"name"`
	Query *string `json:"query"`
}

// PATCH /api/v1/departments/{dept}/views/{id}  {name?, query?}
func (h *ticketsHandlers) updateView(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in updateViewRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	v, err := h.svc.UpdateView(r.Context(), caller(r), id, in.Name, in.Query)
	if err != nil {
		h.writeError(w, err, "update view")
		return
	}
	writeJSON(w, http.StatusOK, toViewJSON(v))
}

// DELETE /api/v1/departments/{dept}/views/{id}
func (h *ticketsHandlers) deleteView(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteView(r.Context(), caller(r), id); err != nil {
		h.writeError(w, err, "delete view")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/v1/departments/{dept}/tickets/{number}
func (h *ticketsHandlers) get(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	t, err := h.svc.Get(r.Context(), caller(r), n)
	if err == nil {
		setTicketETag(w, t)
	}
	if err != nil {
		h.writeError(w, err, "get ticket")
		return
	}
	writeJSON(w, http.StatusOK, toTicketJSON(t))
}

type updateTicketRequest struct {
	Title       *string             `json:"title"`
	Description *string             `json:"description_md"`
	Status      *string             `json:"status" enum:"new,open,waiting_requester,waiting_third_party,resolved,closed"`
	Impact      *string             `json:"impact" enum:"high,medium,low"`
	Urgency     *string             `json:"urgency" enum:"high,medium,low"`
	Priority    optional[string]    `json:"priority" enum:"critical,high,medium,low,planning" doc:"null returns to the impact × urgency matrix"`
	DueAt       optional[time.Time] `json:"due_at"`
	AssigneeID  optional[uuid.UUID] `json:"assignee_id"`
	CategoryID  optional[uuid.UUID] `json:"category_id"`
	TagIDs      *[]uuid.UUID        `json:"tag_ids"` // the full set
}

// PATCH /api/v1/departments/{dept}/tickets/{number}
//
// Send only the fields to change. due_at, assignee_id and category_id
// accept null to clear; priority accepts null to return to the impact × urgency matrix.
// tag_ids replaces the ticket's tags (staff only; [] clears them).
func (h *ticketsHandlers) update(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	var in updateTicketRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p := tickets.Patch{Title: in.Title, Description: in.Description, Tags: in.TagIDs}
	if in.Status != nil {
		s := tickets.Status(*in.Status)
		p.Status = &s
	}
	if in.Impact != nil {
		l := tickets.Level(*in.Impact)
		p.Impact = &l
	}
	if in.Urgency != nil {
		l := tickets.Level(*in.Urgency)
		p.Urgency = &l
	}
	if in.Priority.Set {
		if in.Priority.Null {
			p.ResetPriority = true
		} else {
			pr := tickets.Priority(in.Priority.Value)
			p.Priority = &pr
		}
	}
	if in.DueAt.Set {
		p.DueAt = tickets.Field[time.Time]{Set: true, Value: in.DueAt.ptr()}
	}
	if in.AssigneeID.Set {
		p.Assignee = tickets.Field[uuid.UUID]{Set: true, Value: in.AssigneeID.ptr()}
	}
	if in.CategoryID.Set {
		p.Category = tickets.Field[uuid.UUID]{Set: true, Value: in.CategoryID.ptr()}
	}
	p.IfMatch = ifMatch(r)
	t, err := h.svc.Update(r.Context(), caller(r), n, p)
	if err != nil {
		h.writeError(w, err, "update ticket")
		return
	}
	setTicketETag(w, t)
	writeJSON(w, http.StatusOK, toTicketJSON(t))
}

// GET /api/v1/departments/{dept}/tickets/{number}/messages
func (h *ticketsHandlers) messages(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	ms, next, err := h.svc.MessagesPage(r.Context(), caller(r), n, p)
	if badCursor(w, err) {
		return
	}
	if err != nil {
		h.writeError(w, err, "list messages")
		return
	}
	out := make([]messageJSON, len(ms))
	for i, m := range ms {
		out[i] = toMessageJSON(m)
	}
	writePage(w, out, next)
}

// POST /api/v1/departments/{dept}/tickets/{number}/messages
//
//	application/json:    {body_md, visibility?: public|internal, status?}
//	multipart/form-data: that JSON as part "message", then "files" parts
func (h *ticketsHandlers) addMessage(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	var mi tickets.MessageInput
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "multipart/form-data" {
		// Authenticated by now (and CSRF-checked: a cross-site form can
		// send multipart, but not the X-CSRF-Token header), so a longer
		// read deadline can't be used by anonymous slow clients.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(transferDeadline))
		r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBody)
		if mi, ok = h.readMultipartMessage(w, r, n); !ok {
			return
		}
	} else {
		var in messageRequest
		if decodeJSON(w, r, &in) != nil {
			return
		}
		mi = in.input()
	}
	mi.IfMatch = ifMatch(r)
	m, t, err := h.svc.AddMessage(r.Context(), caller(r), n, mi)
	if err != nil {
		h.writeError(w, err, "add message")
		return
	}
	setTicketETag(w, t)
	writeJSON(w, http.StatusCreated, messageCreatedJSON{toMessageJSON(m), toTicketJSON(t)})
}

type ticketEventJSON struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Actor      *personJSON    `json:"actor"`
	Visibility string         `json:"visibility" enum:"public,internal"`
	Before     map[string]any `json:"before"`
	After      map[string]any `json:"after"`
	CreatedAt  time.Time      `json:"created_at"`
}

// GET /api/v1/departments/{dept}/tickets/{number}/events
func (h *ticketsHandlers) events(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	evs, next, err := h.svc.EventsPage(r.Context(), caller(r), n, p)
	if badCursor(w, err) {
		return
	}
	if err != nil {
		h.writeError(w, err, "list events")
		return
	}
	out := make([]ticketEventJSON, len(evs))
	for i, e := range evs {
		out[i] = ticketEventJSON{ID: e.ID.String(), Type: e.Type, Visibility: string(e.Visibility), Before: e.Before, After: e.After, CreatedAt: e.CreatedAt.UTC()}
		if e.Actor != nil {
			p := toPersonJSON(*e.Actor)
			out[i].Actor = &p
		}
	}
	writePage(w, out, next)
}
