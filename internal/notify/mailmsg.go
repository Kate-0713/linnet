// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"bytes"
	"fmt"
	"html/template"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
)

// outgoing is one email.
type outgoing struct {
	From, To  mail.Address
	ReplyTo   string // the department's mailbox, if email-to-ticket is on
	Subject   string
	MessageID string // without brackets
	Thread    string // the ticket's thread ID, without brackets; "" for none
	Date      time.Time
	Text      string
	HTML      string
}

// bytes renders the message: multipart/alternative, quoted-printable,
// with every header value cleaned and encoded.
func (m outgoing) bytes() ([]byte, error) {
	var b bytes.Buffer
	h := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	from := mail.Address{Name: cleanHeader(m.From.Name), Address: m.From.Address}
	to := mail.Address{Name: cleanHeader(m.To.Name), Address: m.To.Address}
	h("From", from.String())
	h("To", to.String())
	if m.ReplyTo != "" {
		h("Reply-To", (&mail.Address{Address: m.ReplyTo}).String())
	}
	h("Subject", mime.QEncoding.Encode("utf-8", cleanHeader(m.Subject)))
	h("Date", m.Date.Format(time.RFC1123Z))
	h("Message-ID", "<"+cleanHeader(m.MessageID)+">")
	if m.Thread != "" {
		t := "<" + cleanHeader(m.Thread) + ">"
		h("In-Reply-To", t)
		h("References", t)
	}
	// Automatic mail (RFC 3834): auto-responders and Exchange shouldn't
	// answer it, which also stops loops with email-to-ticket later.
	h("Auto-Submitted", "auto-generated")
	h("X-Auto-Response-Suppress", "All")
	h("MIME-Version", "1.0")
	mw := multipart.NewWriter(&b)
	h("Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": mw.Boundary()}))
	b.WriteString("\r\n")
	for _, part := range []struct{ typ, body string }{
		{"text/plain; charset=utf-8", m.Text},
		{"text/html; charset=utf-8", m.HTML},
	} {
		pw, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.typ},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		qp := quotedprintable.NewWriter(pw)
		if _, err := qp.Write([]byte(strings.ReplaceAll(part.body, "\r\n", "\n"))); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// domainOf is the part after @, for message IDs.
func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[i+1:]
	}
	return "linnet.invalid"
}

// emailView is what the templates show.
type emailView struct {
	Kind       string // reply, resolved, closed, approval, emergency, template, test
	Dept       string
	Key, Title string
	Actor      string
	Body       template.HTML // a sanitised reply, for HTML
	BodyText   string
	Files      int
	Link       string
	CloseDays  int64
	Replyable  bool // the department reads replies (email-to-ticket)
	ChangeType string
	Risk       string
}

var htmlMail = template.Must(template.New("mail").Parse(`<!DOCTYPE html>
<html><body style="font-family: system-ui, sans-serif; font-size: 15px; line-height: 1.5; color: #222; max-width: 640px">
{{- if eq .Kind "reply"}}
<p><strong>{{.Actor}}</strong> replied to your ticket <strong>{{.Key}}</strong>: {{.Title}}</p>
<div style="border-left: 3px solid #ccc; padding-left: 12px; margin: 16px 0">{{.Body}}</div>
{{- if .Files}}<p>{{.Files}} attachment{{if ne .Files 1}}s{{end}}: open the ticket to see {{if eq .Files 1}}it{{else}}them{{end}}.</p>{{end}}
{{- else if eq .Kind "resolved"}}
<p>Your ticket <strong>{{.Key}}</strong>: {{.Title}} has been resolved{{if .Actor}} by {{.Actor}}{{end}}.</p>
<p>If it isn't fixed, reply on the ticket to reopen it. Otherwise it closes by itself after {{.CloseDays}} day{{if ne .CloseDays 1}}s{{end}}.</p>
{{- else if eq .Kind "closed"}}
<p>Your ticket <strong>{{.Key}}</strong>: {{.Title}} is now closed.</p>
{{- else if eq .Kind "approval"}}
<p><strong>{{.Key}}</strong>: {{.Title}} needs your approval ({{.ChangeType}} change, {{.Risk}} risk; from {{.Actor}}).</p>
<p>Open it in Linnet to read the plan, then approve or reject it.</p>
{{- else if eq .Kind "template"}}
<p>The standard change template <strong>{{.Title}}</strong> needs your approval ({{.Risk}} risk; from {{.Actor}}).</p>
<p>Changes raised from it won't be approved one by one. Open it in Linnet to read the plan, then approve or reject it.</p>
{{- else if eq .Kind "emergency"}}
<p><strong>{{.Actor}}</strong> started an emergency change, <strong>{{.Key}}</strong>: {{.Title}} ({{.Risk}} risk).</p>
<p>You're listed to approve it afterwards. You'll be asked once the work is finished.</p>
{{- else}}
<p>This is a test email from Linnet. If you can read it, email to requesters works.</p>
{{- end}}
{{- if .Link}}<p><a href="{{.Link}}">Open {{if .Key}}{{.Key}}{{else}}the template{{end}} in Linnet</a></p>{{end}}
<p style="color: #777; font-size: 13px">{{.Dept}}. {{if or (eq .Kind "approval") (eq .Kind "emergency") (eq .Kind "template")}}This message was sent automatically.{{else if .Replyable}}Reply to this email to add to the ticket, or use the link above.{{else}}This message was sent automatically; to reply, use the link above.{{end}}</p>
</body></html>
`))

func textMail(v emailView) string {
	var b strings.Builder
	switch v.Kind {
	case "reply":
		fmt.Fprintf(&b, "%s replied to your ticket %s: %s\n\n%s\n", v.Actor, v.Key, v.Title, v.BodyText)
		if v.Files == 1 {
			b.WriteString("\n1 attachment: open the ticket to see it.\n")
		} else if v.Files > 1 {
			fmt.Fprintf(&b, "\n%d attachments: open the ticket to see them.\n", v.Files)
		}
	case "resolved":
		fmt.Fprintf(&b, "Your ticket %s: %s has been resolved", v.Key, v.Title)
		if v.Actor != "" {
			fmt.Fprintf(&b, " by %s", v.Actor)
		}
		days := "days"
		if v.CloseDays == 1 {
			days = "day"
		}
		fmt.Fprintf(&b, ".\n\nIf it isn't fixed, reply on the ticket to reopen it. Otherwise it closes by itself after %d %s.\n", v.CloseDays, days)
	case "closed":
		fmt.Fprintf(&b, "Your ticket %s: %s is now closed.\n", v.Key, v.Title)
	case "approval":
		fmt.Fprintf(&b, "%s: %s needs your approval (%s change, %s risk; from %s).\n\nOpen it in Linnet to read the plan, then approve or reject it.\n", v.Key, v.Title, v.ChangeType, v.Risk, v.Actor)
	case "template":
		fmt.Fprintf(&b, "The standard change template \"%s\" needs your approval (%s risk; from %s).\n\nChanges raised from it won't be approved one by one. Open it in Linnet to read the plan, then approve or reject it.\n", v.Title, v.Risk, v.Actor)
	case "emergency":
		fmt.Fprintf(&b, "%s started an emergency change, %s: %s (%s risk).\n\nYou're listed to approve it afterwards. You'll be asked once the work is finished.\n", v.Actor, v.Key, v.Title, v.Risk)
	default:
		b.WriteString("This is a test email from Linnet. If you can read it, email to requesters works.\n")
	}
	if v.Link != "" {
		what := v.Key
		if what == "" {
			what = "the template"
		}
		fmt.Fprintf(&b, "\nOpen %s in Linnet: %s\n", what, v.Link)
	}
	if v.Kind == "approval" || v.Kind == "emergency" || v.Kind == "template" {
		fmt.Fprintf(&b, "\n-- \n%s. This message was sent automatically.\n", v.Dept)
	} else if v.Replyable {
		fmt.Fprintf(&b, "\n-- \n%s. Reply to this email to add to the ticket, or use the link above.\n", v.Dept)
	} else {
		fmt.Fprintf(&b, "\n-- \n%s. This message was sent automatically; to reply, use the link above.\n", v.Dept)
	}
	return b.String()
}

func subjectFor(v emailView) string {
	switch v.Kind {
	case "resolved":
		return fmt.Sprintf("[%s] Resolved: %s", v.Key, v.Title)
	case "closed":
		return fmt.Sprintf("[%s] Closed: %s", v.Key, v.Title)
	case "reply":
		return fmt.Sprintf("[%s] %s", v.Key, v.Title)
	case "approval":
		return fmt.Sprintf("[%s] Approval needed: %s", v.Key, v.Title)
	case "template":
		return fmt.Sprintf("Approval needed: standard change template %s", v.Title)
	case "emergency":
		return fmt.Sprintf("[%s] Emergency change started: %s", v.Key, v.Title)
	default:
		return "Linnet test email"
	}
}
