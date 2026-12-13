// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/kate-0713/linnet/internal/openapi"
	"github.com/kate-0713/linnet/internal/rbac"
)

// Every API route is registered through a router, with what the OpenAPI
// document says about it (ADR 23). Access is part of registration, so the
// document's security section comes from the same call that wraps the
// handler: it can't say one thing while the code does another.

type accessKind int

const (
	public   accessKind = iota // no sign-in
	signedIn                   // any session, or any API token where tokens work
	session                    // a signed-in session only (no API tokens)
	global                     // a global permission (system.admin)
	deptPerm                   // a permission in the {dept} department
	deptAny                    // any access to the {dept} department
	deptRead                   // any member; an API token also needs perm
)

type access struct {
	kind accessKind
	perm rbac.Permission
}

// op documents one route. Body and Resp are zero values of the Go types
// the handler reads and writes, or a schemaFn for lists and pages.
type op struct {
	Summary     string
	Description string
	Body        any
	Multipart   bool // also takes multipart/form-data (uploads)
	Upload      bool // takes one file as multipart/form-data, and nothing else
	Resp        any  // nil: 204 No Content
	Status      int  // success status; default 200, or 204 with no Resp
	ContentType string
	Query       []queryParam
	Paged       bool  // takes ?limit= and ?cursor=
	ETag        bool  // answers with an ETag; honours If-Match
	Errors      []int // more error statuses than the usual ones
}

type queryParam struct {
	name, desc string
	schema     openapi.Schema
}

func q(name, desc string) queryParam {
	return queryParam{name, desc, openapi.Schema{"type": "string"}}
}

// schemaFn builds a schema needing the reflector (pages, lists).
type schemaFn func(r *openapi.Reflector) openapi.Schema

func pageOf(v any) schemaFn { return func(r *openapi.Reflector) openapi.Schema { return r.Page(v) } }
func listOf(v any) schemaFn {
	return func(r *openapi.Reflector) openapi.Schema { return r.List(v, nil) }
}

type route struct {
	method, path string
	access       access
	op           op
}

type router struct {
	mux    *http.ServeMux
	authz  *Authz
	routes []route
}

func (rt *router) add(pattern string, h http.Handler, a access, o op) {
	method, path, _ := strings.Cut(pattern, " ")
	if o.Summary == "" {
		panic("api: route " + pattern + " has no summary")
	}
	rt.routes = append(rt.routes, route{method: method, path: path, access: a, op: o})
	rt.mux.Handle(pattern, h)
}

func (rt *router) public(pattern string, h http.HandlerFunc, o op) {
	rt.add(pattern, h, access{kind: public}, o)
}

// signedIn routes check the caller themselves (requirePrincipal or
// requireSession); tokens work where tokenAllowed says so.
func (rt *router) signedIn(pattern string, h http.HandlerFunc, o op) {
	kind := signedIn
	if _, path, _ := strings.Cut(pattern, " "); !tokenAllowed(path) {
		kind = session
	}
	rt.add(pattern, h, access{kind: kind}, o)
}

func (rt *router) admin(pattern string, h http.HandlerFunc, o op) {
	rt.add(pattern, rt.authz.Global(rbac.SystemAdmin, h), access{kind: global, perm: rbac.SystemAdmin}, o)
}

func (rt *router) dept(perm rbac.Permission, pattern string, h http.HandlerFunc, o op) {
	rt.add(pattern, rt.authz.Department(perm, h), access{kind: deptPerm, perm: perm}, o)
}

func (rt *router) deptAny(pattern string, h http.HandlerFunc, o op) {
	rt.add(pattern, rt.authz.DepartmentAny(h), access{kind: deptAny}, o)
}

// deptRead routes are for any signed-in member, but an API token needs
// perm: a token scoped for something else mustn't read this.
func (rt *router) deptRead(perm rbac.Permission, pattern string, h http.HandlerFunc, o op) {
	guarded := func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFrom(r.Context())
		if sc, _ := ScopeFrom(r.Context()); p.Token != nil && !sc.Perms.Has(perm) {
			writeProblem(w, http.StatusForbidden, "the API token's scopes don't allow this")
			return
		}
		h(w, r)
	}
	rt.add(pattern, rt.authz.DepartmentAny(http.HandlerFunc(guarded)), access{kind: deptRead, perm: perm}, o)
}

// --- the document ---

var paramRE = regexp.MustCompile(`\{(\w+)\}`)

var pathParams = map[string]openapi.Param{
	"revision": {Description: "Revision number", Schema: openapi.Schema{"type": "integer", "minimum": 1}},
	"file":     {Description: "File ID", Schema: openapi.Schema{"type": "string", "format": "uuid"}},
	"dept":     {Description: "Department ID", Schema: openapi.Schema{"type": "string", "format": "uuid"}},
	"number":   {Description: "Ticket number in the department (IT-1042 is 1042)", Schema: openapi.Schema{"type": "integer", "minimum": 1}},
	"id":       {Schema: openapi.Schema{"type": "string", "format": "uuid"}},
	"change":   {Description: "Change number in the department (IT-C12 is 12)", Schema: openapi.Schema{"type": "integer", "minimum": 1}},
	"ticket":   {Description: "Ticket number in the department (IT-1042 is 1042)", Schema: openapi.Schema{"type": "integer", "minimum": 1}},
	"user":     {Description: "User ID", Schema: openapi.Schema{"type": "string", "format": "uuid"}},
	"token":    {Description: "API token ID", Schema: openapi.Schema{"type": "string", "format": "uuid"}},
	"role":     {Description: "Role ID", Schema: openapi.Schema{"type": "string", "format": "uuid"}},
}

// scopesFor lists the token scopes that allow perm.
func scopesFor(perm rbac.Permission) []string {
	var out []string
	for _, s := range rbac.TokenScopes() {
		if rbac.AllowedBy([]rbac.TokenScope{s}).Has(perm) {
			out = append(out, string(s))
		}
	}
	return out
}

// anyDeptScopes: scopes that allow some department permission.
func anyDeptScopes() []string {
	var out []string
	for _, s := range rbac.TokenScopes() {
		for _, p := range rbac.DepartmentPermissions() {
			if rbac.AllowedBy([]rbac.TokenScope{s}).Has(p) {
				out = append(out, string(s))
				break
			}
		}
	}
	return out
}

func tagFor(path string) string {
	segs := strings.Split(strings.TrimPrefix(path, "/api/v1/"), "/")
	if segs[0] == "departments" && len(segs) > 2 {
		switch segs[2] {
		case "tickets", "views":
			return "Tickets"
		case "templates", "schedules":
			return "Recurring tickets"
		case "kb":
			return "Knowledge base"
		case "changes", "change-templates", "change-schedules":
			return "Changes"
		case "sla-policies":
			return "SLAs"
		case "webhooks":
			return "Webhooks and Matrix"
		case "email":
			return "Email"
		}
		return "Departments"
	}
	switch segs[0] {
	case "auth", "setup":
		return "Sign-in and account"
	case "tokens":
		return "API tokens"
	case "users":
		if len(segs) > 2 && segs[2] == "tokens" {
			return "API tokens"
		}
		return "Users"
	case "roles", "permissions":
		return "Roles"
	case "settings":
		if len(segs) > 1 && segs[1] == "email" {
			return "Email"
		}
		return "Settings"
	case "calendars":
		return "SLAs"
	case "auth-providers":
		return "Sign-in providers"
	case "departments":
		return "Departments"
	}
	return "Other"
}

// operationID: GET /api/v1/departments/{dept}/tickets/{number} →
// getDepartmentsTicketsByNumber. Stable, unique, and readable enough.
func operationID(method, path string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	segs := strings.Split(strings.TrimPrefix(path, "/api/v1/"), "/")
	for i, s := range segs {
		if s == "{dept}" && i == 1 && len(segs) > 2 {
			continue // departments/{dept}/tickets → DepartmentsTickets
		}
		if m := paramRE.FindStringSubmatch(s); m != nil {
			b.WriteString("By" + title(m[1]))
			continue
		}
		for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' }) {
			b.WriteString(title(w))
		}
	}
	return b.String()
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func problemResp(code int, why string) openapi.Response {
	return openapi.Response{
		Description: why, ContentType: "application/problem+json",
		Schema: openapi.Schema{"$ref": "#/components/schemas/Problem"},
	}
}

// Document builds the OpenAPI document for the registered routes.
func (rt *router) Document(version string) (*openapi.Document, error) {
	r := openapi.NewReflector()
	r.Of(Problem{}, openapi.Out)
	d := openapi.NewDocument(r)
	d.Info = map[string]any{
		"title":   "Linnet API",
		"version": version,
		"summary": "Helpdesk and ITSM: tickets, departments, SLAs, notifications.",
		"description": "The API the Linnet web UI uses, for scripts too. Authenticate with an API token " +
			"(`Authorization: Bearer lnt_…`, ADR 20) or a session cookie plus `X-CSRF-Token` on unsafe requests. " +
			"Errors are RFC 9457 problem details. Lists answer `{items, next_cursor}` (ADR 21). " +
			"POST takes `Idempotency-Key`; tickets have ETags and honour `If-Match` (ADR 22).",
		"license": map[string]any{"name": "AGPL-3.0-or-later", "identifier": "AGPL-3.0-or-later"},
	}
	d.Servers = []map[string]any{{"url": "/", "description": "This Linnet instance"}}
	d.SecuritySchemes = map[string]any{
		"bearer": map[string]any{
			"type": "http", "scheme": "bearer", "bearerFormat": "lnt_…",
			"description": "A personal API token. The roles listed on an operation are the token scopes that allow it; " +
				"the token's owner must also have the permission, on every request.",
		},
		"session": map[string]any{
			"type": "apiKey", "in": "cookie", "name": "__Host-linnet_session",
			"description": "The web UI's session cookie (linnet_session over plain http). " +
				"Unsafe methods also need the session's X-CSRF-Token header.",
		},
	}
	tagSet := map[string]bool{}
	for _, rr := range rt.routes {
		if !strings.HasPrefix(rr.path, "/api/v1/") {
			continue
		}
		o, err := rr.operation(r)
		if err != nil {
			return nil, err
		}
		tagSet[o.Tags[0]] = true
		if err := d.Add(o); err != nil {
			return nil, err
		}
	}
	tags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		tags = append(tags, t)
	}
	slices.Sort(tags)
	for _, t := range tags {
		d.Tags = append(d.Tags, map[string]any{"name": t})
	}
	return d, nil
}

func (rr route) operation(r *openapi.Reflector) (openapi.Operation, error) {
	o := openapi.Operation{
		Method: rr.method, Path: rr.path, ID: operationID(rr.method, rr.path),
		Summary: rr.op.Summary, Description: rr.op.Description, Tags: []string{tagFor(rr.path)},
		Responses: map[int]openapi.Response{},
	}
	var notes []string
	switch rr.access.kind {
	case public:
		notes = append(notes, "No sign-in needed.")
	case signedIn:
		o.Security = []map[string][]string{{"session": nil}, {"bearer": nil}}
	case session:
		o.Security = []map[string][]string{{"session": nil}}
		notes = append(notes, "Signed-in session only: API tokens can't use this.")
	case global:
		o.Security = []map[string][]string{{"session": nil}, {"bearer": scopesFor(rr.access.perm)}}
		notes = append(notes, "Needs `"+string(rr.access.perm)+"`.")
	case deptPerm:
		o.Security = []map[string][]string{{"session": nil}, {"bearer": scopesFor(rr.access.perm)}}
		notes = append(notes, "Needs `"+string(rr.access.perm)+"` in the department.")
	case deptAny:
		o.Security = []map[string][]string{{"session": nil}, {"bearer": anyDeptScopes()}}
		notes = append(notes, "Any member of the department.")
	case deptRead:
		o.Security = []map[string][]string{{"session": nil}, {"bearer": scopesFor(rr.access.perm)}}
		notes = append(notes, "Any member of the department; an API token also needs `"+string(rr.access.perm)+"`.")
	}
	if o.Description != "" {
		o.Description += "\n\n"
	}
	o.Description += strings.Join(notes, " ")

	for _, m := range paramRE.FindAllStringSubmatch(rr.path, -1) {
		p, ok := pathParams[m[1]]
		if !ok {
			p = openapi.Param{Schema: openapi.Schema{"type": "string"}}
		}
		p.Name, p.In, p.Required = m[1], "path", true
		o.Params = append(o.Params, p)
	}
	for _, qp := range rr.op.Query {
		o.Params = append(o.Params, openapi.Param{Name: qp.name, In: "query", Description: qp.desc, Schema: qp.schema})
	}
	if rr.op.Paged {
		o.Params = append(o.Params,
			openapi.Param{Name: "limit", In: "query", Description: "Items per page, 1 to 200 (default 50).", Schema: openapi.Schema{"type": "integer", "minimum": 1, "maximum": 200}},
			openapi.Param{Name: "cursor", In: "query", Description: "next_cursor from the previous page.", Schema: openapi.Schema{"type": "string"}},
		)
	}
	// As the Idempotency middleware: signed-in POSTs, but not sign-in or setup.
	if rr.method == http.MethodPost && rr.access.kind != public &&
		!strings.HasPrefix(rr.path, "/api/v1/auth/") && !strings.HasPrefix(rr.path, "/api/v1/setup") {
		o.Params = append(o.Params, openapi.Param{
			Name: IdempotencyHeader, In: "header",
			Description: "Makes a retry safe: the same key and request within 24 hours replays the first response (ADR 22).",
			Schema:      openapi.Schema{"type": "string", "minLength": 1, "maxLength": 255},
		})
	}
	if rr.op.ETag && rr.method != http.MethodGet {
		o.Params = append(o.Params, openapi.Param{
			Name: "If-Match", In: "header",
			Description: `Only if the record is still at this version, e.g. "v12" from its ETag; otherwise 412.`,
			Schema:      openapi.Schema{"type": "string"},
		})
	}

	if rr.op.Body != nil {
		o.Body, o.BodyRequired = schemaOf(r, rr.op.Body, openapi.In), true
		if rr.op.Multipart {
			o.Bodies = map[string]openapi.Schema{"multipart/form-data": {
				"type": "object",
				"properties": openapi.Schema{
					"message": openapi.Schema{"type": "string", "contentMediaType": "application/json", "description": "The JSON body, as a text part, first."},
					"files":   openapi.Schema{"type": "array", "items": openapi.Schema{"type": "string", "contentMediaType": "application/octet-stream"}},
				},
				"required": []string{"message"},
			}}
		}
	}

	if rr.op.Upload {
		o.BodyRequired = true
		o.Bodies = map[string]openapi.Schema{"multipart/form-data": {
			"type":       "object",
			"properties": openapi.Schema{"file": openapi.Schema{"type": "string", "contentMediaType": "application/octet-stream"}},
			"required":   []string{"file"},
		}}
	}

	status := rr.op.Status
	switch {
	case status == 0 && rr.op.Resp == nil:
		status = http.StatusNoContent
	case status == 0:
		status = http.StatusOK
	}
	ok := openapi.Response{Description: http.StatusText(status), ContentType: rr.op.ContentType}
	if rr.op.Resp != nil {
		ok.Schema = schemaOf(r, rr.op.Resp, openapi.Out)
	}
	if rr.op.ETag {
		ok.Headers = map[string]openapi.Header{"ETag": {Description: `The ticket's version, e.g. "v12".`, Schema: openapi.Schema{"type": "string"}}}
	}
	o.Responses[status] = ok

	errs := map[int]string{}
	if rr.access.kind != public {
		errs[http.StatusUnauthorized] = "Not signed in, or the API token is invalid or expired"
		errs[http.StatusForbidden] = "Not allowed (permissions, token scopes or a missing CSRF token)"
	}
	if len(o.Params) > 0 && strings.Contains(rr.path, "{") {
		errs[http.StatusNotFound] = "No such resource, or no access to it"
	}
	if rr.op.Body != nil {
		errs[http.StatusUnprocessableEntity] = "Invalid input: errors maps fields to messages"
	}
	if rr.op.Paged || len(rr.op.Query) > 0 {
		errs[http.StatusBadRequest] = "Invalid query parameters (limit, cursor, filter)"
	}
	if rr.op.ETag && rr.method != http.MethodGet {
		errs[http.StatusPreconditionFailed] = "If-Match didn't match: the ticket changed"
	}
	for _, c := range rr.op.Errors {
		if _, set := errs[c]; !set {
			errs[c] = http.StatusText(c)
		}
	}
	for c, why := range errs {
		o.Responses[c] = problemResp(c, why)
	}
	return o, nil
}

func schemaOf(r *openapi.Reflector, v any, mode openapi.Mode) openapi.Schema {
	if f, ok := v.(schemaFn); ok {
		return f(r)
	}
	if s, ok := v.(openapi.Schema); ok {
		return s
	}
	return r.Of(v, mode)
}
