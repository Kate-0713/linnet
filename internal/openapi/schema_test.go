// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package openapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

type maybe[T any] struct{}

func (maybe[T]) OpenAPIOptional() any {
	var z T
	return z
}

type base struct {
	ID uuid.UUID `json:"id"`
}

type thingJSON struct {
	base
	Name     string            `json:"name" doc:"what it's called"`
	Kind     string            `json:"kind" enum:"a,b"`
	Note     *string           `json:"note"`
	Tags     []string          `json:"tags,omitempty"`
	When     time.Time         `json:"when"`
	Due      maybe[time.Time]  `json:"due"`
	Extra    map[string]int    `json:"extra"`
	Raw      json.RawMessage   `json:"raw"`
	Child    *thingJSON        `json:"child"`
	Hidden   string            `json:"-"`
	internal string            //nolint:unused // unexported: skipped
	Labels   map[string]string `json:"labels,omitzero"`
}

func js(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReflect(t *testing.T) {
	t.Parallel()
	r := NewReflector()
	if got := js(t, r.Of(thingJSON{}, Out)); got != `{"$ref":"#/components/schemas/Thing"}` {
		t.Fatalf("ref %s", got)
	}
	s := r.Components()["Thing"]
	props := s["properties"].(Schema)
	for name, want := range map[string]string{
		"id":    `{"format":"uuid","type":"string"}`,
		"name":  `{"description":"what it's called","type":"string"}`,
		"kind":  `{"enum":["a","b"],"type":"string"}`,
		"note":  `{"type":["string","null"]}`,
		"tags":  `{"items":{"type":"string"},"type":"array"}`,
		"when":  `{"format":"date-time","type":"string"}`,
		"due":   `{"format":"date-time","type":["string","null"]}`,
		"extra": `{"additionalProperties":{"type":"integer"},"type":"object"}`,
		"raw":   `{}`,
		"child": `{"anyOf":[{"$ref":"#/components/schemas/Thing"},{"type":"null"}]}`,
	} {
		if got := js(t, props[name]); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	for _, gone := range []string{"Hidden", "internal", "-"} {
		if _, ok := props[gone]; ok {
			t.Errorf("%s described", gone)
		}
	}
	// Responses: pointers are present (and null), omitempty and optional
	// fields aren't required.
	if got := js(t, s["required"]); got != `["id","name","kind","note","when","extra","raw","child"]` {
		t.Errorf("required %s", got)
	}

	// Requests: a pointer is optional, not nullable.
	type thingRequest struct {
		Name  string           `json:"name"`
		Note  *string          `json:"note"`
		Due   maybe[time.Time] `json:"due"`
		Items []string         `json:"items"`
	}
	r.Of(thingRequest{}, In)
	in := r.Components()["ThingRequest"]
	if got := js(t, in["properties"].(Schema)["note"]); got != `{"type":"string"}` {
		t.Errorf("request pointer %s", got)
	}
	if got := js(t, in["required"]); got != `["name"]` {
		t.Errorf("request required %s", got)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"ticketJSON": "Ticket", "createTicketRequest": "CreateTicketRequest", "JSON": "Object"} {
		if got := componentName(in); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}

func TestDocumentRejectsDuplicates(t *testing.T) {
	t.Parallel()
	d := NewDocument(NewReflector())
	op := Operation{Method: "GET", Path: "/x", ID: "x", Summary: "x"}
	if err := d.Add(op); err != nil {
		t.Fatal(err)
	}
	if err := d.Add(op); err == nil {
		t.Error("duplicate accepted")
	}
}
