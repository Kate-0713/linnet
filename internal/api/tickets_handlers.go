// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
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

type ticketJSON struct {
	ID                 string      `json:"id"`
	Key                string      `json:"key"`
	Number             int64       `json:"number"`
	DepartmentID       string      `json:"department_id"`
	Title              string      `json:"title"`
	DescriptionMD      string      `json:"description_md"`
	DescriptionHTML    string      `json:"description_html"`
	Status             string      `json:"status"`
	Impact             string      `json:"impact"`
	Urgency            string      `json:"urgency"`
	Priority           string      `json:"priority"`
	PriorityOverridden bool        `json:"priority_overridden"`
	DueAt              *time.Time  `json:"due_at"`
	Requester          personJSON  `json:"requester"`
	Assignee           *personJSON `json:"assignee"`
	CreatedAt          time.Time   `json:"created_at"`
	UpdatedAt          time.Time   `json:"updated_at"`
	ResolvedAt         *time.Time  `json:"resolved_at"`
	ClosedAt           *time.Time  `json:"closed_at"`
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
		Requester: toPersonJSON(t.Requester), CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC(),
		ResolvedAt: utc(t.ResolvedAt), ClosedAt: utc(t.ClosedAt),
	}
	if t.Assignee != nil {
		p := toPersonJSON(*t.Assignee)
		out.Assignee = &p
	}
	return out
}

type messageJSON struct {
	ID         string     `json:"id"`
	Author     personJSON `json:"author"`
	BodyMD     string     `json:"body_md"`
	BodyHTML   string     `json:"body_html"`
	Visibility string     `json:"visibility"`
	CreatedAt  time.Time  `json:"created_at"`
}

func toMessageJSON(m tickets.Message) messageJSON {
	return messageJSON{
		ID: m.ID.String(), Author: toPersonJSON(m.Author), BodyMD: m.BodyMD, BodyHTML: markdown.ToHTML(m.BodyMD),
		Visibility: string(m.Visibility), CreatedAt: m.CreatedAt.UTC(),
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
	case errors.Is(err, tickets.ErrInvalidTransition):
		writeProblem(w, http.StatusConflict, "that status change isn't allowed")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/departments
//
// The departments the caller can open, with names, so the UI and scripts
// can turn department IDs into something readable.
func (h *ticketsHandlers) departments(w http.ResponseWriter, r *http.Request) {
	sess, ok := requireSession(w, r)
	if !ok {
		return
	}
	ds, err := h.rbac.DepartmentsFor(r.Context(), sess.UserID)
	if err != nil {
		h.log.Error("list departments", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	type deptJSON struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Slug         string `json:"slug"`
		TicketPrefix string `json:"ticket_prefix"`
	}
	out := make([]deptJSON, len(ds))
	for i, d := range ds {
		out[i] = deptJSON{ID: d.ID.String(), Name: d.Name, Slug: d.Slug, TicketPrefix: d.TicketPrefix}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// POST /api/v1/departments/{dept}/tickets
func (h *ticketsHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       string     `json:"title"`
		Description string     `json:"description_md"`
		RequesterID *uuid.UUID `json:"requester_id"`
		AssigneeID  *uuid.UUID `json:"assignee_id"`
		Impact      string     `json:"impact"`
		Urgency     string     `json:"urgency"`
		Priority    *string    `json:"priority"`
		DueAt       *time.Time `json:"due_at"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	ci := tickets.CreateInput{
		Title: in.Title, Description: in.Description, Requester: in.RequesterID, Assignee: in.AssigneeID,
		Impact: tickets.Level(in.Impact), Urgency: tickets.Level(in.Urgency), DueAt: in.DueAt,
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
	writeJSON(w, http.StatusCreated, toTicketJSON(t))
}

// GET /api/v1/departments/{dept}/tickets
//
//	?status=open,waiting_requester  any of these statuses
//	?assignee=<id>|me|none
//	?requester=<id>|me
//	?cursor=<id>&limit=<n>
func (h *ticketsHandlers) list(w http.ResponseWriter, r *http.Request) {
	c := caller(r)
	qs := r.URL.Query()
	f := tickets.Filter{Limit: 50}
	bad := func(msg string) { writeProblem(w, http.StatusBadRequest, msg) }

	if v := qs.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > tickets.MaxPageSize {
			bad("limit must be 1 to " + strconv.Itoa(tickets.MaxPageSize))
			return
		}
		f.Limit = n
	}
	if v := qs.Get("status"); v != "" {
		for _, s := range strings.Split(v, ",") {
			f.Statuses = append(f.Statuses, tickets.Status(strings.TrimSpace(s)))
		}
	}
	parseWho := func(key string, allowNone bool) (*uuid.UUID, bool, bool) {
		v := qs.Get(key)
		switch {
		case v == "":
			return nil, false, true
		case v == "me":
			return &c.UserID, false, true
		case v == "none" && allowNone:
			return nil, true, true
		}
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, false, false
		}
		return &id, false, true
	}
	var ok bool
	if f.Assignee, f.Unassigned, ok = parseWho("assignee", true); !ok {
		bad("assignee must be a user ID, me or none")
		return
	}
	if f.Requester, _, ok = parseWho("requester", false); !ok {
		bad("requester must be a user ID or me")
		return
	}
	if v := qs.Get("cursor"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			bad("invalid cursor")
			return
		}
		f.Before = &id
	}

	ts, next, err := h.svc.List(r.Context(), c, f)
	if err != nil {
		h.writeError(w, err, "list tickets")
		return
	}
	out := struct {
		Items      []ticketJSON `json:"items"`
		NextCursor string       `json:"next_cursor,omitempty"`
	}{Items: make([]ticketJSON, len(ts))}
	for i, t := range ts {
		out.Items[i] = toTicketJSON(t)
	}
	if next != nil {
		out.NextCursor = next.String()
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/departments/{dept}/tickets/{number}
func (h *ticketsHandlers) get(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	t, err := h.svc.Get(r.Context(), caller(r), n)
	if err != nil {
		h.writeError(w, err, "get ticket")
		return
	}
	writeJSON(w, http.StatusOK, toTicketJSON(t))
}

// PATCH /api/v1/departments/{dept}/tickets/{number}
//
// Send only the fields to change. due_at and assignee_id accept null to
// clear; priority accepts null to return to the impact × urgency matrix.
func (h *ticketsHandlers) update(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	var in struct {
		Title       *string             `json:"title"`
		Description *string             `json:"description_md"`
		Status      *string             `json:"status"`
		Impact      *string             `json:"impact"`
		Urgency     *string             `json:"urgency"`
		Priority    optional[string]    `json:"priority"`
		DueAt       optional[time.Time] `json:"due_at"`
		AssigneeID  optional[uuid.UUID] `json:"assignee_id"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	p := tickets.Patch{Title: in.Title, Description: in.Description}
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
	t, err := h.svc.Update(r.Context(), caller(r), n, p)
	if err != nil {
		h.writeError(w, err, "update ticket")
		return
	}
	writeJSON(w, http.StatusOK, toTicketJSON(t))
}

// GET /api/v1/departments/{dept}/tickets/{number}/messages
func (h *ticketsHandlers) messages(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	ms, err := h.svc.Messages(r.Context(), caller(r), n)
	if err != nil {
		h.writeError(w, err, "list messages")
		return
	}
	out := make([]messageJSON, len(ms))
	for i, m := range ms {
		out[i] = toMessageJSON(m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// POST /api/v1/departments/{dept}/tickets/{number}/messages
//
//	{body_md, visibility?: public|internal, status?: <set status too>}
func (h *ticketsHandlers) addMessage(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	var in struct {
		Body       string  `json:"body_md"`
		Visibility string  `json:"visibility"`
		Status     *string `json:"status"`
	}
	if decodeJSON(w, r, &in) != nil {
		return
	}
	mi := tickets.MessageInput{Body: in.Body, Visibility: tickets.Visibility(in.Visibility)}
	if in.Status != nil {
		s := tickets.Status(*in.Status)
		mi.SetStatus = &s
	}
	m, t, err := h.svc.AddMessage(r.Context(), caller(r), n, mi)
	if err != nil {
		h.writeError(w, err, "add message")
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Message messageJSON `json:"message"`
		Ticket  ticketJSON  `json:"ticket"`
	}{toMessageJSON(m), toTicketJSON(t)})
}

// GET /api/v1/departments/{dept}/tickets/{number}/events
func (h *ticketsHandlers) events(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	evs, err := h.svc.Events(r.Context(), caller(r), n)
	if err != nil {
		h.writeError(w, err, "list events")
		return
	}
	type eventJSON struct {
		ID         string         `json:"id"`
		Type       string         `json:"type"`
		Actor      *personJSON    `json:"actor"`
		Visibility string         `json:"visibility"`
		Before     map[string]any `json:"before"`
		After      map[string]any `json:"after"`
		CreatedAt  time.Time      `json:"created_at"`
	}
	out := make([]eventJSON, len(evs))
	for i, e := range evs {
		out[i] = eventJSON{ID: e.ID.String(), Type: e.Type, Visibility: string(e.Visibility), Before: e.Before, After: e.After, CreatedAt: e.CreatedAt.UTC()}
		if e.Actor != nil {
			p := toPersonJSON(*e.Actor)
			out[i].Actor = &p
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
