// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package openapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Param is a path, query or header parameter.
type Param struct {
	Name        string
	In          string // path, query, header
	Description string
	Required    bool
	Schema      Schema
}

// Header is a response header.
type Header struct {
	Description string
	Schema      Schema
}

// Response is one status's response.
type Response struct {
	Description string
	ContentType string // default application/json
	Schema      Schema // nil: no body
	Headers     map[string]Header
}

// Operation is one method on one path.
type Operation struct {
	Method, Path string // Path in OpenAPI form: /api/v1/departments/{dept}
	ID           string
	Summary      string
	Description  string
	Tags         []string
	Params       []Param
	// Body is the JSON request body; nil for none. Bodies maps other
	// content types (multipart) to their schemas.
	Body         Schema
	BodyRequired bool
	Bodies       map[string]Schema
	Responses    map[int]Response
	// Security lists alternatives: each is scheme name → roles/scopes.
	// Empty means public.
	Security []map[string][]string
}

// Document is an OpenAPI 3.1 document being built.
type Document struct {
	Info            map[string]any
	Servers         []map[string]any
	Tags            []map[string]any
	SecuritySchemes map[string]any
	ops             map[string]map[string]Operation
	r               *Reflector
}

// NewDocument returns an empty document using r for schemas.
func NewDocument(r *Reflector) *Document {
	return &Document{ops: map[string]map[string]Operation{}, r: r}
}

// Add adds an operation. Adding the same method and path twice is a bug.
func (d *Document) Add(op Operation) error {
	m := strings.ToLower(op.Method)
	if d.ops[op.Path] == nil {
		d.ops[op.Path] = map[string]Operation{}
	}
	if _, dup := d.ops[op.Path][m]; dup {
		return fmt.Errorf("openapi: %s %s added twice", op.Method, op.Path)
	}
	d.ops[op.Path][m] = op
	return nil
}

// Operations lists what was added, sorted by path then method.
func (d *Document) Operations() []Operation {
	var out []Operation
	for _, ms := range d.ops {
		for _, op := range ms {
			out = append(out, op)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Method < out[j].Method
	})
	return out
}

func content(ct string, s Schema) map[string]any {
	if ct == "" {
		ct = "application/json"
	}
	return map[string]any{ct: map[string]any{"schema": s}}
}

func (op Operation) render() map[string]any {
	o := map[string]any{"operationId": op.ID, "summary": op.Summary}
	if op.Description != "" {
		o["description"] = op.Description
	}
	if len(op.Tags) > 0 {
		o["tags"] = op.Tags
	}
	if len(op.Params) > 0 {
		ps := make([]any, len(op.Params))
		for i, p := range op.Params {
			pm := map[string]any{"name": p.Name, "in": p.In, "schema": p.Schema}
			if p.Description != "" {
				pm["description"] = p.Description
			}
			if p.Required || p.In == "path" {
				pm["required"] = true
			}
			ps[i] = pm
		}
		o["parameters"] = ps
	}
	if op.Body != nil || len(op.Bodies) > 0 {
		c := map[string]any{}
		if op.Body != nil {
			c["application/json"] = map[string]any{"schema": op.Body}
		}
		for ct, s := range op.Bodies {
			c[ct] = map[string]any{"schema": s}
		}
		o["requestBody"] = map[string]any{"required": op.BodyRequired, "content": c}
	}
	rs := map[string]any{}
	for code, r := range op.Responses {
		rm := map[string]any{"description": r.Description}
		if r.Schema != nil {
			rm["content"] = content(r.ContentType, r.Schema)
		}
		if len(r.Headers) > 0 {
			hs := map[string]any{}
			for n, h := range r.Headers {
				hs[n] = map[string]any{"description": h.Description, "schema": h.Schema}
			}
			rm["headers"] = hs
		}
		rs[strconv.Itoa(code)] = rm
	}
	o["responses"] = rs
	sec := make([]any, len(op.Security))
	for i, s := range op.Security {
		m := map[string]any{}
		for k, v := range s {
			if v == nil {
				v = []string{}
			}
			m[k] = v
		}
		sec[i] = m
	}
	o["security"] = sec
	return o
}

// MarshalJSON renders the document. Go sorts map keys, so the output is
// stable: the committed copy only changes when the API does.
func (d *Document) MarshalJSON() ([]byte, error) {
	paths := map[string]any{}
	for p, ms := range d.ops {
		pm := map[string]any{}
		for m, op := range ms {
			pm[m] = op.render()
		}
		paths[p] = pm
	}
	doc := map[string]any{
		"openapi": "3.1.0",
		"info":    d.Info,
		"paths":   paths,
		"components": map[string]any{
			"schemas":         d.r.Components(),
			"securitySchemes": d.SecuritySchemes,
		},
	}
	if len(d.Servers) > 0 {
		doc["servers"] = d.Servers
	}
	if len(d.Tags) > 0 {
		doc["tags"] = d.Tags
	}
	return json.Marshal(doc)
}

// StatusText is http.StatusText, for response descriptions.
func StatusText(code int) string { return http.StatusText(code) }
