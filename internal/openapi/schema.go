// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package openapi builds Linnet's OpenAPI 3.1 document from the Go types
// the handlers read and write (ADR 23). It reflects JSON tags into JSON
// Schema; it knows nothing about Linnet's routes, which the api package
// describes.
package openapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// Schema is a JSON Schema object (OpenAPI 3.1 uses JSON Schema 2020-12).
type Schema = map[string]any

// Optional is implemented by a field type that may be absent, null or a
// value (a PATCH field): it's described as its inner type, nullable, and
// never required.
type Optional interface {
	OpenAPIOptional() any
}

// Described lets a type supply its own schema.
type Described interface {
	OpenAPISchema() Schema
}

var (
	timeType     = reflect.TypeFor[time.Time]()
	uuidType     = reflect.TypeFor[uuid.UUID]()
	rawType      = reflect.TypeFor[json.RawMessage]()
	optionalType = reflect.TypeFor[Optional]()
	describedTyp = reflect.TypeFor[Described]()
)

// Reflector turns Go types into schemas, collecting named structs as
// reusable components.
type Reflector struct {
	components map[string]Schema
	names      map[reflect.Type]string
	used       map[string]reflect.Type
}

// NewReflector returns an empty Reflector.
func NewReflector() *Reflector {
	return &Reflector{components: map[string]Schema{}, names: map[reflect.Type]string{}, used: map[string]reflect.Type{}}
}

// Components returns the named schemas collected so far.
func (r *Reflector) Components() map[string]Schema { return r.components }

// Mode says whether a type is read from a request or written in a
// response: in a request, pointer fields are optional; in a response
// they're always present, and null when empty.
type Mode int

const (
	// Out describes what Linnet writes.
	Out Mode = iota
	// In describes what Linnet reads.
	In
)

// Of returns the schema for v's type.
func (r *Reflector) Of(v any, mode Mode) Schema {
	return r.schema(reflect.TypeOf(v), mode)
}

func nullable(s Schema) Schema {
	if t, ok := s["type"].(string); ok {
		out := Schema{}
		for k, v := range s {
			out[k] = v
		}
		out["type"] = []string{t, "null"}
		return out
	}
	return Schema{"anyOf": []any{s, Schema{"type": "null"}}}
}

func (r *Reflector) schema(t reflect.Type, mode Mode) Schema {
	if t == nil {
		return Schema{}
	}
	if t.Implements(describedTyp) {
		return reflect.Zero(t).Interface().(Described).OpenAPISchema()
	}
	if t.Implements(optionalType) {
		inner := reflect.Zero(t).Interface().(Optional).OpenAPIOptional()
		return nullable(r.schema(reflect.TypeOf(inner), mode))
	}
	switch t {
	case timeType:
		return Schema{"type": "string", "format": "date-time"}
	case uuidType:
		return Schema{"type": "string", "format": "uuid"}
	case rawType:
		return Schema{}
	}
	switch t.Kind() {
	case reflect.Pointer:
		if mode == In {
			// In a request a pointer means "may be left out", not null:
			// optional fields (Optional) are the ones that take null.
			return r.schema(t.Elem(), mode)
		}
		return nullable(r.schema(t.Elem(), mode))
	case reflect.String:
		return Schema{"type": "string"}
	case reflect.Bool:
		return Schema{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return Schema{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return Schema{"type": "number"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return Schema{"type": "string", "contentEncoding": "base64"}
		}
		return Schema{"type": "array", "items": r.schema(t.Elem(), mode)}
	case reflect.Map:
		return Schema{"type": "object", "additionalProperties": r.schema(t.Elem(), mode)}
	case reflect.Interface:
		return Schema{}
	case reflect.Struct:
		if t.Name() == "" || strings.Contains(t.Name(), "[") {
			return r.object(t, mode)
		}
		return r.ref(t, mode)
	}
	return Schema{}
}

// ref collects a named struct as a component and refers to it.
func (r *Reflector) ref(t reflect.Type, mode Mode) Schema {
	name, ok := r.names[t]
	if !ok {
		name = componentName(t.Name())
		for i := 2; r.used[name] != nil; i++ {
			name = componentName(t.Name()) + string(rune('0'+i))
		}
		r.names[t], r.used[name] = name, t
		r.components[name] = Schema{} // placeholder: recursion
		r.components[name] = r.object(t, mode)
	}
	return Schema{"$ref": "#/components/schemas/" + name}
}

// componentName: ticketJSON → Ticket, createTicketRequest → CreateTicketRequest.
func componentName(n string) string {
	n = strings.TrimSuffix(n, "JSON")
	if n == "" {
		return "Object"
	}
	r := []rune(n)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func (r *Reflector) object(t reflect.Type, mode Mode) Schema {
	props := Schema{}
	var required []string
	r.fields(t, mode, props, &required)
	s := Schema{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (r *Reflector) fields(t reflect.Type, mode Mode, props Schema, required *[]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() && !f.Anonymous {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				r.fields(ft, mode, props, required)
				continue
			}
		}
		if name == "" {
			name = f.Name
		}
		s := r.schema(f.Type, mode)
		if d := f.Tag.Get("doc"); d != "" {
			s = withDescription(s, d)
		}
		if e := f.Tag.Get("enum"); e != "" {
			s = withEnum(s, strings.Split(e, ","))
		}
		props[name] = s
		omit := strings.Contains(opts, "omitempty") || strings.Contains(opts, "omitzero")
		optional := f.Type.Implements(optionalType)
		if mode == In {
			optional = optional || f.Type.Kind() == reflect.Pointer || f.Type.Kind() == reflect.Slice || f.Type.Kind() == reflect.Map
		}
		if !omit && !optional {
			*required = append(*required, name)
		}
	}
}

func withDescription(s Schema, d string) Schema {
	if _, isRef := s["$ref"]; isRef {
		// A $ref with siblings is allowed in 3.1; keep the ref intact.
		return Schema{"$ref": s["$ref"], "description": d}
	}
	out := Schema{"description": d}
	for k, v := range s {
		out[k] = v
	}
	return out
}

func withEnum(s Schema, values []string) Schema {
	out := Schema{}
	for k, v := range s {
		out[k] = v
	}
	enum := make([]any, len(values))
	for i, v := range values {
		enum[i] = v
	}
	if items, ok := out["items"].(Schema); ok && out["type"] == "array" {
		in := Schema{}
		for k, v := range items {
			in[k] = v
		}
		in["enum"] = enum
		out["items"] = in
		return out
	}
	out["enum"] = enum
	return out
}

// Page is the schema of a paged list (ADR 21) of items of v's type.
func (r *Reflector) Page(v any) Schema {
	return Schema{
		"type": "object",
		"properties": Schema{
			"items":       Schema{"type": "array", "items": r.Of(v, Out)},
			"next_cursor": Schema{"type": "string", "description": "Pass back as ?cursor= for the next page; absent on the last page."},
		},
		"required": []string{"items"},
	}
}

// List is the schema of an unpaged list: {"items": [...]}, plus any extra
// properties.
func (r *Reflector) List(v any, extra Schema) Schema {
	props := Schema{"items": Schema{"type": "array", "items": r.Of(v, Out)}}
	for k, s := range extra {
		props[k] = s
	}
	return Schema{"type": "object", "properties": props, "required": []string{"items"}}
}
