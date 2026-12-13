// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"encoding/json"
	"strings"
	"testing"
)

func envelope(t *testing.T, typ string, data map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": typ, "data": data})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRender(t *testing.T) {
	t.Parallel()
	ticket := map[string]any{
		"key": "IT-7", "title": "Printer <b>jammed</b> @room", "status": "open", "priority": "high",
		"requester": map[string]any{"display_name": "Rory"},
		"assignee":  map[string]any{"display_name": "Tess"},
		"category":  map[string]any{"name": "Hardware"},
	}
	tess := map[string]any{"display_name": "Tess"}
	link := "https://help.example.org/it/tickets/IT-7"
	for _, tc := range []struct {
		name  string
		typ   string
		data  map[string]any
		plain string
	}{
		{"created", "ticket.created", map[string]any{"ticket": ticket},
			"New ticket IT-7 Printer <b>jammed</b> @room from Rory, High priority " + link},
		{"assigned", "ticket.assigned", map[string]any{"ticket": ticket, "actor": tess},
			"Assigned IT-7 Printer <b>jammed</b> @room to Tess by Tess " + link},
		{"reply", "ticket.message_added", map[string]any{"ticket": ticket, "actor": map[string]any{"display_name": "Rory"}, "message": map[string]any{"visibility": "public", "body_md": "my password is hunter2"}},
			"New reply on IT-7 Printer <b>jammed</b> @room from Rory " + link},
		{"note", "ticket.message_added", map[string]any{"ticket": ticket, "actor": tess, "message": map[string]any{"visibility": "internal", "body_md": "supplier price £12"}},
			"Internal note on IT-7 Printer <b>jammed</b> @room by Tess " + link},
		{"updated", "ticket.updated", map[string]any{"ticket": ticket, "changes": []any{
			map[string]any{"type": "status_changed", "before": map[string]any{"status": "new"}, "after": map[string]any{"status": "open"}},
			map[string]any{"type": "category_changed"},
		}}, "Updated IT-7 Printer <b>jammed</b> @room: status New → Open, category Hardware by Linnet " + link},
		{"breached", "sla.breached", map[string]any{"ticket": ticket, "timer": map[string]any{"kind": "response"}, "policy": map[string]any{"name": "Critical"}},
			"Missed its first response target: IT-7 Printer <b>jammed</b> @room (Critical) " + link},
		{"warning", "sla.warning", map[string]any{"ticket": ticket, "timer": map[string]any{"kind": "resolution"}},
			"Close to its resolution target: IT-7 Printer <b>jammed</b> @room " + link},
		{"approval", "change.awaiting_approval", map[string]any{"change": map[string]any{"key": "IT-7", "title": "Printer <b>jammed</b> @room", "status": "awaiting_approval"}, "actor": tess},
			"Approval needed: IT-7 Printer <b>jammed</b> @room from Tess " + link},
		{"emergency", "change.awaiting_approval", map[string]any{"change": map[string]any{"key": "IT-7", "title": "Printer <b>jammed</b> @room", "status": "in_progress"}, "actor": tess},
			"Emergency change started: IT-7 Printer <b>jammed</b> @room by Tess " + link},
		{"approved", "change.approved", map[string]any{"change": map[string]any{"key": "IT-7", "title": "Printer <b>jammed</b> @room"}, "actor": tess},
			"Change approved: IT-7 Printer <b>jammed</b> @room by Tess " + link},
		{"rejected", "change.rejected", map[string]any{"change": map[string]any{"key": "IT-7", "title": "Printer <b>jammed</b> @room"}, "actor": tess},
			"Change rejected: IT-7 Printer <b>jammed</b> @room by Tess " + link},
	} {
		m, err := render(envelope(t, tc.typ, tc.data), link)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if m.Plain != tc.plain {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, m.Plain, tc.plain)
		}
		if strings.Contains(m.HTML, "<b>jammed</b>") || !strings.Contains(m.HTML, "&lt;b&gt;jammed") {
			t.Errorf("%s: title not escaped: %s", tc.name, m.HTML)
		}
		if !strings.Contains(m.HTML, `<a href="`+link+`">IT-7</a>`) {
			t.Errorf("%s: no link: %s", tc.name, m.HTML)
		}
		for _, leak := range []string{"hunter2", "£12"} {
			if strings.Contains(m.Plain+m.HTML, leak) {
				t.Errorf("%s: message body leaked into the room", tc.name)
			}
		}
	}
	if _, err := render([]byte(`{"type":"ticket.created","data":{}}`), ""); err == nil {
		t.Error("no ticket: want an error")
	}
	m, _ := render(envelope(t, "ticket.created", map[string]any{"ticket": map[string]any{"key": "IT-1", "title": strings.Repeat("é", 300)}}), "")
	if strings.Contains(m.HTML, "href") || !strings.HasSuffix(m.Plain, strings.Repeat("é", 200)+"…") {
		t.Errorf("long title / no link: %q", m.Plain)
	}
}

func TestValidRoomAndToken(t *testing.T) {
	t.Parallel()
	for r, want := range map[string]bool{
		"!abc:example.org": true, "!hydra42": true, "#alias:example.org": false, "!": false,
		"!a b:x": false, "!a/b:x": false, "": false, "!a?x": false,
	} {
		if validRoom(r) != want {
			t.Errorf("validRoom(%q) = %v", r, !want)
		}
	}
	for tok, want := range map[string]bool{
		"syt_abc_123": true, "mct_x": true, "": false, "a b": false, "a\nb": false, strings.Repeat("a", 1025): false,
	} {
		if validToken(tok) != want {
			t.Errorf("validToken(%q) = %v", tok, !want)
		}
	}
}

func TestRenderArticle(t *testing.T) {
	t.Parallel()
	data := map[string]any{"article": map[string]any{"title": "Using <b>VPN</b>"}, "actor": map[string]any{"display_name": "Tess"}}
	for typ, want := range map[string]string{
		"kb.published": "Article published: Using <b>VPN</b> by Tess",
		"kb.updated":   "Article updated: Using <b>VPN</b> by Tess",
	} {
		m, err := render(envelope(t, typ, data), "")
		if err != nil || m.Plain != want {
			t.Errorf("%s: %q, %v", typ, m.Plain, err)
		}
		if strings.Contains(m.HTML, "<b>VPN</b>") {
			t.Errorf("%s: title not escaped: %s", typ, m.HTML)
		}
	}
	link := "https://help.example.org/it/kb/0190"
	m, err := render(envelope(t, "kb.published", data), link)
	if err != nil || !strings.HasSuffix(m.Plain, " "+link) || !strings.Contains(m.HTML, `<a href="`+link+`">`) {
		t.Errorf("link: %q %q, %v", m.Plain, m.HTML, err)
	}
	if _, err := render(envelope(t, "kb.published", map[string]any{}), ""); err == nil {
		t.Error("no article: want an error")
	}
}

func TestRenderTemplate(t *testing.T) {
	t.Parallel()
	data := map[string]any{
		"template": map[string]any{"id": "0198c000-0000-7000-8000-000000000001", "name": "Patch <b>DCs</b>"},
		"actor":    map[string]any{"display_name": "Tess"},
	}
	link := "https://help.example.org/it/changes/templates/1"
	for typ, want := range map[string]string{
		"change_template.awaiting_approval": "Approval needed for standard change template Patch <b>DCs</b> from Tess " + link,
		"change_template.approved":          "Standard change template approved: Patch <b>DCs</b> by Tess " + link,
		"change_template.rejected":          "Standard change template rejected: Patch <b>DCs</b> by Tess " + link,
	} {
		m, err := render(envelope(t, typ, data), link)
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if m.Plain != want {
			t.Errorf("%s:\n got %q\nwant %q", typ, m.Plain, want)
		}
		if strings.Contains(m.HTML, "<b>DCs") || !strings.Contains(m.HTML, "&lt;b&gt;DCs") {
			t.Errorf("%s: name not escaped: %s", typ, m.HTML)
		}
	}
}
