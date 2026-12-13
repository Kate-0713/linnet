// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/validate"
)

type departmentsHandlers struct {
	svc  *departments.Service
	rbac *rbac.Store
	sla  *sla.Service
	log  *slog.Logger
}

type departmentJSON struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	TicketPrefix  string    `json:"ticket_prefix"`
	AutoCloseDays int       `json:"auto_close_days"`
	Archived      bool      `json:"archived"`
	CreatedAt     time.Time `json:"created_at"`
	// The business calendar its SLA clocks count; null: round the clock.
	BusinessCalendarID *uuid.UUID `json:"business_calendar_id"`
	// MyPermissions, on single-department responses, tells the UI what the
	// caller may do there.
	MyPermissions []string `json:"my_permissions,omitempty"`
}

func toDepartmentJSON(d departments.Department) departmentJSON {
	return departmentJSON{
		ID: d.ID.String(), Name: d.Name, Slug: d.Slug, TicketPrefix: d.TicketPrefix,
		AutoCloseDays: d.AutoCloseDays, Archived: d.Archived, CreatedAt: d.CreatedAt.UTC(),
		BusinessCalendarID: d.BusinessCalendarID,
	}
}

func (h *departmentsHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, departments.ErrNotFound), errors.Is(err, departments.ErrNotMember):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, departments.ErrForbidden):
		writeProblem(w, http.StatusForbidden, "only a system admin can change the name, slug or ticket prefix")
	case errors.Is(err, departments.ErrPrefixLocked), errors.Is(err, departments.ErrSelf), errors.Is(err, departments.ErrAlreadyMember):
		writeProblem(w, http.StatusConflict, trimPrefix(err.Error(), "departments: "))
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

func trimPrefix(s, p string) string {
	if len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}

func pathUUID(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "")
		return uuid.Nil, false
	}
	return id, true
}

type departmentBriefJSON struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	TicketPrefix string `json:"ticket_prefix"`
}

// GET /api/v1/departments[?archived=true]
//
// The departments the caller can open. ?archived=true (system admins only)
// lists every department, archived ones included.
func (h *departmentsHandlers) list(w http.ResponseWriter, r *http.Request) {
	sess, ok := requirePrincipal(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("archived") == "true" {
		perms, err := globalPerms(r, h.rbac)
		if err != nil || !perms.Has(rbac.SystemAdmin) {
			writeProblem(w, http.StatusForbidden, "only system admins can list archived departments")
			return
		}
		ds, err := h.svc.ListAll(r.Context(), true)
		if err != nil {
			h.writeError(w, err, "list departments")
			return
		}
		out := make([]departmentJSON, len(ds))
		for i, d := range ds {
			out[i] = toDepartmentJSON(d)
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
		return
	}
	ds, err := h.rbac.DepartmentsFor(r.Context(), sess.UserID)
	if err != nil {
		h.log.Error("list departments", "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
		return
	}
	out := make([]departmentBriefJSON, len(ds))
	for i, d := range ds {
		out[i] = departmentBriefJSON{ID: d.ID.String(), Name: d.Name, Slug: d.Slug, TicketPrefix: d.TicketPrefix}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type createDepartmentRequest struct {
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	TicketPrefix string `json:"ticket_prefix"`
}

// POST /api/v1/departments  {name, slug, ticket_prefix}   (system admins)
func (h *departmentsHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in createDepartmentRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	d, err := h.svc.Create(r.Context(), actorFrom(r), departments.Input{Name: in.Name, Slug: in.Slug, TicketPrefix: in.TicketPrefix})
	if err != nil {
		h.writeError(w, err, "create department")
		return
	}
	w.Header().Set("Location", "/api/v1/departments/"+d.ID.String())
	writeJSON(w, http.StatusCreated, toDepartmentJSON(d))
}

func (h *departmentsHandlers) respondDepartment(w http.ResponseWriter, r *http.Request, d departments.Department) {
	out := toDepartmentJSON(d)
	if sc, ok := ScopeFrom(r.Context()); ok {
		for _, p := range sc.Perms.List() {
			out.MyPermissions = append(out.MyPermissions, string(p))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/departments/{dept}   (any member)
func (h *departmentsHandlers) get(w http.ResponseWriter, r *http.Request) {
	d, err := h.svc.Get(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "get department")
		return
	}
	h.respondDepartment(w, r, d)
}

type updateDepartmentRequest struct {
	Name          *string `json:"name"`
	Slug          *string `json:"slug"`
	TicketPrefix  *string `json:"ticket_prefix"`
	AutoCloseDays *int    `json:"auto_close_days"`
	// null: round the clock
	BusinessCalendarID optional[uuid.UUID] `json:"business_calendar_id"`
}

// PATCH /api/v1/departments/{dept}  {name?, slug?, ticket_prefix?, auto_close_days?}
//
// Department admins may change auto_close_days; the rest needs a system admin.
func (h *departmentsHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in updateDepartmentRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	c := caller(r)
	p := departments.Patch{Name: in.Name, Slug: in.Slug, TicketPrefix: in.TicketPrefix, AutoCloseDays: in.AutoCloseDays}
	if in.BusinessCalendarID.Set {
		v := uuid.NullUUID{}
		if id := in.BusinessCalendarID.ptr(); id != nil {
			v = uuid.NullUUID{UUID: *id, Valid: true}
		}
		p.BusinessCalendar = &v
	}
	d, err := h.svc.Update(r.Context(), actorFrom(r), c.Perms.Has(rbac.SystemAdmin), c.DepartmentID, p)
	if err != nil {
		h.writeError(w, err, "update department")
		return
	}
	if p.BusinessCalendar != nil && h.sla != nil {
		// Running SLA clocks get deadlines on the new hours now.
		if _, err := h.sla.Recompute(r.Context()); err != nil {
			h.log.Warn("recompute SLA deadlines", "err", err)
		}
	}
	h.respondDepartment(w, r, d)
}

// POST /api/v1/departments/{dept}/archive and /restore   (system admins)
func (h *departmentsHandlers) setArchived(archived bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathUUID(w, r, DeptPathValue)
		if !ok {
			return
		}
		if err := h.svc.SetArchived(r.Context(), actorFrom(r), id, archived); err != nil {
			h.writeError(w, err, "archive department")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

type memberJSON struct {
	UserID      string    `json:"user_id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Active      bool      `json:"active"`
	RoleID      string    `json:"role_id"`
	RoleName    string    `json:"role_name"`
	Source      string    `json:"source"`
	AddedAt     time.Time `json:"added_at"`
}

func toMemberJSON(m departments.Member) memberJSON {
	return memberJSON{
		UserID: m.UserID.String(), Username: m.Username, DisplayName: m.DisplayName, Active: m.Active,
		RoleID: m.RoleID.String(), RoleName: m.RoleName, Source: m.Source, AddedAt: m.AddedAt.UTC(),
	}
}

// GET /api/v1/departments/{dept}/members
func (h *departmentsHandlers) members(w http.ResponseWriter, r *http.Request) {
	p, ok := parsePage(w, r)
	if !ok {
		return
	}
	ms, next, err := h.svc.MembersPage(r.Context(), caller(r).DepartmentID, p)
	if badCursor(w, err) {
		return
	}
	if err != nil {
		h.writeError(w, err, "list members")
		return
	}
	out := make([]memberJSON, len(ms))
	for i, m := range ms {
		out[i] = toMemberJSON(m)
	}
	writePage(w, out, next)
}

type addMemberRequest struct {
	Username string    `json:"username"`
	RoleID   uuid.UUID `json:"role_id"`
}

// POST /api/v1/departments/{dept}/members  {username, role_id}
func (h *departmentsHandlers) addMember(w http.ResponseWriter, r *http.Request) {
	var in addMemberRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	m, err := h.svc.AddMember(r.Context(), actorFrom(r), caller(r).DepartmentID, in.Username, in.RoleID)
	if err != nil {
		h.writeError(w, err, "add member")
		return
	}
	writeJSON(w, http.StatusCreated, toMemberJSON(m))
}

type memberRoleRequest struct {
	RoleID uuid.UUID `json:"role_id"`
}

// PUT /api/v1/departments/{dept}/members/{user}  {role_id}
func (h *departmentsHandlers) setMemberRole(w http.ResponseWriter, r *http.Request) {
	user, ok := pathUUID(w, r, "user")
	if !ok {
		return
	}
	var in memberRoleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	m, err := h.svc.SetMemberRole(r.Context(), actorFrom(r), caller(r).DepartmentID, user, in.RoleID)
	if err != nil {
		h.writeError(w, err, "change member role")
		return
	}
	writeJSON(w, http.StatusOK, toMemberJSON(m))
}

// DELETE /api/v1/departments/{dept}/members/{user}
func (h *departmentsHandlers) removeMember(w http.ResponseWriter, r *http.Request) {
	user, ok := pathUUID(w, r, "user")
	if !ok {
		return
	}
	if err := h.svc.RemoveMember(r.Context(), actorFrom(r), caller(r).DepartmentID, user); err != nil {
		h.writeError(w, err, "remove member")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type categoryJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
}

// GET /api/v1/departments/{dept}/categories[?archived=true]   (any member;
// archived ones for department admins)
func (h *departmentsHandlers) categories(w http.ResponseWriter, r *http.Request) {
	c := caller(r)
	withArchived := r.URL.Query().Get("archived") == "true" && c.Perms.Has(rbac.DeptAdmin)
	cs, err := h.svc.Categories(r.Context(), c.DepartmentID, withArchived)
	if err != nil {
		h.writeError(w, err, "list categories")
		return
	}
	out := make([]categoryJSON, len(cs))
	for i, x := range cs {
		out[i] = categoryJSON{ID: x.ID.String(), Name: x.Name, Archived: x.Archived}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type createCategoryRequest struct {
	Name string `json:"name"`
}

// POST /api/v1/departments/{dept}/categories  {name}
func (h *departmentsHandlers) createCategory(w http.ResponseWriter, r *http.Request) {
	var in createCategoryRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.CreateCategory(r.Context(), actorFrom(r), caller(r).DepartmentID, in.Name)
	if err != nil {
		h.writeError(w, err, "create category")
		return
	}
	writeJSON(w, http.StatusCreated, categoryJSON{ID: x.ID.String(), Name: x.Name, Archived: x.Archived})
}

type updateCategoryRequest struct {
	Name     *string `json:"name"`
	Archived *bool   `json:"archived"`
}

// PATCH /api/v1/departments/{dept}/categories/{id}  {name?, archived?}
func (h *departmentsHandlers) updateCategory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in updateCategoryRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.UpdateCategory(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.Name, in.Archived)
	if err != nil {
		h.writeError(w, err, "update category")
		return
	}
	writeJSON(w, http.StatusOK, categoryJSON{ID: x.ID.String(), Name: x.Name, Archived: x.Archived})
}

type tagJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Colour   string `json:"colour"`
	Archived bool   `json:"archived"`
}

func toTagJSON(x departments.Tag) tagJSON {
	return tagJSON{ID: x.ID.String(), Name: x.Name, Colour: x.Colour, Archived: x.Archived}
}

// GET /api/v1/departments/{dept}/tags[?archived=true]   (staff only: tags
// are internal, like notes; archived ones too, for showing old tickets)
func (h *departmentsHandlers) tags(w http.ResponseWriter, r *http.Request) {
	c := caller(r)
	ts, err := h.svc.Tags(r.Context(), c.DepartmentID, r.URL.Query().Get("archived") == "true")
	if err != nil {
		h.writeError(w, err, "list tags")
		return
	}
	out := make([]tagJSON, len(ts))
	for i, x := range ts {
		out[i] = toTagJSON(x)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type createTagRequest struct {
	Name   string `json:"name"`
	Colour string `json:"colour"`
}

// POST /api/v1/departments/{dept}/tags  {name, colour?}
func (h *departmentsHandlers) createTag(w http.ResponseWriter, r *http.Request) {
	var in createTagRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.CreateTag(r.Context(), actorFrom(r), caller(r).DepartmentID, in.Name, in.Colour)
	if err != nil {
		h.writeError(w, err, "create tag")
		return
	}
	writeJSON(w, http.StatusCreated, toTagJSON(x))
}

type updateTagRequest struct {
	Name     *string `json:"name"`
	Colour   *string `json:"colour"`
	Archived *bool   `json:"archived"`
}

// PATCH /api/v1/departments/{dept}/tags/{id}  {name?, colour?, archived?}
func (h *departmentsHandlers) updateTag(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in updateTagRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	x, err := h.svc.UpdateTag(r.Context(), actorFrom(r), caller(r).DepartmentID, id, departments.TagPatch{Name: in.Name, Colour: in.Colour, Archived: in.Archived})
	if err != nil {
		h.writeError(w, err, "update tag")
		return
	}
	writeJSON(w, http.StatusOK, toTagJSON(x))
}

type mappingJSON struct {
	ID           string `json:"id"`
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	GroupName    string `json:"group_name"`
	RoleID       string `json:"role_id"`
	RoleName     string `json:"role_name"`
	Precedence   int    `json:"precedence"`
}

func toMappingJSON(m departments.GroupMapping) mappingJSON {
	return mappingJSON{
		ID: m.ID.String(), ProviderID: m.ProviderID.String(), ProviderName: m.ProviderName, GroupName: m.GroupName,
		RoleID: m.RoleID.String(), RoleName: m.RoleName, Precedence: m.Precedence,
	}
}

// GET /api/v1/departments/{dept}/group-mappings
func (h *departmentsHandlers) mappings(w http.ResponseWriter, r *http.Request) {
	ms, err := h.svc.GroupMappings(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "list group mappings")
		return
	}
	out := make([]mappingJSON, len(ms))
	for i, m := range ms {
		out[i] = toMappingJSON(m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type groupMappingRequest struct {
	ProviderID uuid.UUID `json:"provider_id"`
	GroupName  string    `json:"group_name"`
	RoleID     uuid.UUID `json:"role_id"`
	Precedence int       `json:"precedence"`
}

// POST /api/v1/departments/{dept}/group-mappings  {provider_id, group_name, role_id, precedence}
func (h *departmentsHandlers) createMapping(w http.ResponseWriter, r *http.Request) {
	var in groupMappingRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	m, err := h.svc.CreateGroupMapping(r.Context(), actorFrom(r), caller(r).DepartmentID, departments.MappingInput{
		ProviderID: in.ProviderID, GroupName: in.GroupName, RoleID: in.RoleID, Precedence: in.Precedence,
	})
	if err != nil {
		h.writeError(w, err, "create group mapping")
		return
	}
	writeJSON(w, http.StatusCreated, toMappingJSON(m))
}

type updateGroupMappingRequest struct {
	GroupName  string    `json:"group_name"`
	RoleID     uuid.UUID `json:"role_id"`
	Precedence int       `json:"precedence"`
}

// PUT /api/v1/departments/{dept}/group-mappings/{id}  {group_name, role_id, precedence}
func (h *departmentsHandlers) updateMapping(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in updateGroupMappingRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	m, err := h.svc.UpdateGroupMapping(r.Context(), actorFrom(r), caller(r).DepartmentID, id, in.GroupName, in.RoleID, in.Precedence)
	if err != nil {
		h.writeError(w, err, "update group mapping")
		return
	}
	writeJSON(w, http.StatusOK, toMappingJSON(m))
}

type mappingProviderJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Enabled bool   `json:"enabled"`
}

// GET /api/v1/departments/{dept}/group-mappings/providers
//
// The providers a department admin can map groups from. Names only: their
// settings are for system admins.
func (h *departmentsHandlers) mappingProviders(w http.ResponseWriter, r *http.Request) {
	ps, err := h.svc.MappingProviders(r.Context())
	if err != nil {
		h.writeError(w, err, "list providers")
		return
	}
	out := make([]mappingProviderJSON, len(ps))
	for i, p := range ps {
		out[i] = mappingProviderJSON{ID: p.ID.String(), Name: p.Name, Kind: p.Kind, Enabled: p.Enabled}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type reorderRequest struct {
	ProviderID uuid.UUID   `json:"provider_id"`
	IDs        []uuid.UUID `json:"ids"`
}

// PUT /api/v1/departments/{dept}/group-mappings/order  {provider_id, ids}
//
// Sets the order of one provider's mappings, highest precedence first.
func (h *departmentsHandlers) reorderMappings(w http.ResponseWriter, r *http.Request) {
	var in reorderRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.svc.ReorderGroupMappings(r.Context(), actorFrom(r), caller(r).DepartmentID, in.ProviderID, in.IDs); err != nil {
		h.writeError(w, err, "reorder mappings")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/v1/departments/{dept}/group-mappings/{id}
func (h *departmentsHandlers) deleteMapping(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteGroupMapping(r.Context(), actorFrom(r), caller(r).DepartmentID, id); err != nil {
		h.writeError(w, err, "delete group mapping")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type personOptionJSON struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Technician  bool   `json:"technician"`
}

// GET /api/v1/departments/{dept}/people → {items: [{id, username, display_name, technician}]}
//
// Active members, for choosing an assignee or a requester. Needs
// ticket.assign or ticket.update; the full member list (roles, sources)
// stays with dept.admin. technician: the member's role can read every
// ticket, so they can be assigned.
func (h *departmentsHandlers) people(w http.ResponseWriter, r *http.Request) {
	sc, _ := ScopeFrom(r.Context())
	// Pickers for assignees and requesters: on tickets, and on the
	// templates recurring tickets are raised from.
	if !sc.Perms.Has(rbac.TicketAssign) && !sc.Perms.Has(rbac.TicketUpdate) && !sc.Perms.Has(rbac.RecurringManage) {
		writeProblem(w, http.StatusForbidden, "")
		return
	}
	members, err := h.svc.Members(r.Context(), sc.DepartmentID)
	if err != nil {
		h.writeError(w, err, "list people")
		return
	}
	roles, err := h.rbac.ListRoles(r.Context())
	if err != nil {
		h.writeError(w, err, "list roles")
		return
	}
	tech := map[uuid.UUID]bool{}
	for _, role := range roles {
		tech[role.ID] = rbac.NewSet(role.Permissions...).Has(rbac.TicketRead)
	}
	out := []personOptionJSON{}
	for _, m := range members {
		if m.Active {
			out = append(out, personOptionJSON{ID: m.UserID.String(), Username: m.Username, DisplayName: m.DisplayName, Technician: tech[m.RoleID]})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
