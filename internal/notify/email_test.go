// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/outbox"
)

func TestEmailKind(t *testing.T) {
	t.Parallel()
	req, tech := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	mk := func(typ string, actor uuid.UUID, msgVis string, statuses ...string) emailPayload {
		var p emailPayload
		p.Type = typ
		p.Data.Ticket.Requester.ID = req
		if actor != uuid.Nil {
			p.Data.Actor = &struct {
				ID          uuid.UUID `json:"id"`
				DisplayName string    `json:"display_name"`
			}{ID: actor}
		}
		if msgVis != "" {
			p.Data.Message = &struct {
				Visibility  string `json:"visibility"`
				BodyMD      string `json:"body_md"`
				Attachments int    `json:"attachments"`
			}{Visibility: msgVis}
		}
		for _, s := range statuses {
			p.Data.Changes = append(p.Data.Changes, struct {
				Type  string         `json:"type"`
				After map[string]any `json:"after"`
			}{Type: "status_changed", After: map[string]any{"status": s}})
		}
		return p
	}
	pub := outbox.Event{Visibility: outbox.Public}
	internal := outbox.Event{Visibility: outbox.Internal}
	for _, tc := range []struct {
		name string
		e    outbox.Event
		p    emailPayload
		want string
	}{
		{"tech reply", pub, mk("ticket.message_added", tech, "public"), "reply"},
		{"own reply", pub, mk("ticket.message_added", req, "public"), ""},
		{"internal note", internal, mk("ticket.message_added", tech, "internal"), ""},
		{"internal-flagged event", internal, mk("ticket.message_added", tech, "public"), ""},
		{"resolved", pub, mk("ticket.updated", tech, "", "resolved"), "resolved"},
		{"auto-closed", pub, mk("ticket.updated", uuid.Nil, "", "closed"), "closed"},
		{"closed by requester", pub, mk("ticket.updated", req, "", "closed"), ""},
		{"reopened", pub, mk("ticket.updated", tech, "", "open"), ""},
		{"waiting", pub, mk("ticket.updated", tech, "", "waiting_requester"), ""},
		{"created", pub, mk("ticket.created", tech, ""), ""},
		{"assigned", pub, mk("ticket.assigned", tech, ""), ""},
	} {
		if got := emailKind(tc.e, tc.p); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestOutgoingBytes(t *testing.T) {
	t.Parallel()
	m := outgoing{
		From:      mail.Address{Name: "Acme \"IT\"\r\nBcc: evil@example.com", Address: "it@acme.example"},
		To:        mail.Address{Name: "Zoë", Address: "zoe@example.org"},
		Subject:   "[IT-7] Printer\r\nBcc: evil@example.com jammed ✓",
		MessageID: "abc@acme.example", Thread: "ticket-1@acme.example",
		Date: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC),
		Text: "Hello\nworld = ok " + strings.Repeat("x", 100), HTML: "<p>Hello</p>",
	}
	raw, err := m.bytes()
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" || bytes.Contains(raw, []byte("\nBcc:")) {
		t.Fatalf("header injection:\n%s", raw)
	}
	dec := new(mime.WordDecoder)
	subj, _ := dec.DecodeHeader(msg.Header.Get("Subject"))
	if subj != "[IT-7] PrinterBcc: evil@example.com jammed ✓" {
		t.Errorf("subject %q", subj)
	}
	from, err := msg.Header.AddressList("From")
	if err != nil || from[0].Address != "it@acme.example" {
		t.Errorf("from %v %v", from, err)
	}
	to, _ := msg.Header.AddressList("To")
	if to[0].Name != "Zoë" {
		t.Errorf("to %v", to)
	}
	for k, v := range map[string]string{
		"Message-ID": "<abc@acme.example>", "In-Reply-To": "<ticket-1@acme.example>",
		"References": "<ticket-1@acme.example>", "Auto-Submitted": "auto-generated",
	} {
		if msg.Header.Get(k) != v {
			t.Errorf("%s = %q", k, msg.Header.Get(k))
		}
	}
	_, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var parts []string
	for {
		p, err := mr.NextPart() // decodes quoted-printable
		if err != nil {
			break
		}
		b, _ := io.ReadAll(p)
		parts = append(parts, p.Header.Get("Content-Type")+"|"+string(b))
	}
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "text/plain") || !strings.Contains(parts[0], "world = ok xxx") ||
		!strings.HasSuffix(parts[1], "<p>Hello</p>") {
		t.Errorf("parts %q", parts)
	}
}

func TestEmailTemplates(t *testing.T) {
	t.Parallel()
	v := emailView{Kind: "reply", Dept: "Acme IT", Key: "IT-7", Title: "<script>x</script>", Actor: "Tess",
		Body: "<p>Try <b>this</b></p>", BodyText: "Try **this**", Files: 2, Link: "https://help.example.org/it/tickets/IT-7"}
	var h strings.Builder
	if err := htmlMail.Execute(&h, v); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.String(), "<script>") || !strings.Contains(h.String(), "<p>Try <b>this</b></p>") ||
		!strings.Contains(h.String(), "2 attachments") {
		t.Errorf("html:\n%s", h.String())
	}
	txt := textMail(v)
	if !strings.Contains(txt, "Tess replied to your ticket IT-7") || !strings.Contains(txt, "Try **this**") ||
		!strings.Contains(txt, v.Link) {
		t.Errorf("text:\n%s", txt)
	}
	v = emailView{Kind: "resolved", Key: "IT-7", Title: "T", CloseDays: 1}
	if !strings.Contains(textMail(v), "after 1 day.") || subjectFor(v) != "[IT-7] Resolved: T" {
		t.Errorf("resolved: %s / %s", textMail(v), subjectFor(v))
	}
}

func TestValidHost(t *testing.T) {
	t.Parallel()
	for h, want := range map[string]bool{
		"smtp.office365.com": true, "10.0.0.5": true, "": false, "smtp.example.com:587": false,
		"a b": false, "x/y": false, "user@host": false, "[::1]": false,
	} {
		if validHost(h) != want {
			t.Errorf("validHost(%q) = %v", h, !want)
		}
	}
}
