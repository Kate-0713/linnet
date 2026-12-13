// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/notify/notifydb"
	"github.com/kate-0713/linnet/internal/outbox"
)

// A Matrix message: plain text and the same in HTML.
type message struct {
	Plain, HTML string
}

// sendMatrix posts a notice to the room through the client-server API.
// txn makes retries idempotent: the homeserver drops a repeated
// transaction ID from the same access token.
func (s *Service) sendMatrix(ctx context.Context, w notifydb.Webhook, txn string, m message) (int, error) {
	if w.MatrixRoom == nil {
		return 0, outbox.Permanent(errors.New("no room set"))
	}
	token, err := s.box.Open(w.Secret, boxContext(w.ID))
	if err != nil {
		return 0, outbox.Permanent(fmt.Errorf("can't read the access token: %w", err))
	}
	allow, err := s.allow(ctx)
	if err != nil {
		return 0, err
	}
	body, _ := json.Marshal(map[string]any{
		"msgtype":        "m.notice", // bots send notices, which other bots ignore
		"body":           m.Plain,
		"format":         "org.matrix.custom.html",
		"formatted_body": m.HTML,
		// Mentions only by this list (empty): a ticket titled "@room" or
		// containing someone's name pings nobody.
		"m.mentions": map[string]any{},
	})
	u := w.Url + "/_matrix/client/v3/rooms/" + url.PathEscape(*w.MatrixRoom) +
		"/send/m.room.message/" + url.PathEscape(txn)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return 0, outbox.Permanent(err)
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Linnet-Matrix/1")
	resp, err := newClient(allow).Do(req)
	if err != nil {
		if errors.Is(err, ErrBlocked) {
			return 0, outbox.Permanent(err)
		}
		return 0, scrub(err, w.Url)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseRead))
	var merr struct {
		Code string `json:"errcode"`
		Msg  string `json:"error"`
	}
	detail := short(raw)
	if json.Unmarshal(raw, &merr) == nil && merr.Code != "" {
		detail = short([]byte(merr.Code + ": " + merr.Msg))
		switch merr.Code {
		case "M_UNKNOWN_TOKEN", "M_MISSING_TOKEN":
			detail += " (the access token was revoked or is wrong)"
		case "M_FORBIDDEN":
			detail += " (is the bot a member of the room?)"
		}
	}
	return resp.StatusCode, classify(resp.StatusCode, detail)
}

// scrub drops the request URL from an error: url.Error repeats it, and it
// holds the room ID and transaction (not secret, but noisy).
func scrub(err error, base string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", base, ue.Err)
	}
	return err
}

func testMessage(name string) message {
	t := fmt.Sprintf("Linnet test message for %q. If you can read this, notifications to this room work.", name)
	return message{Plain: t, HTML: html.EscapeString(t)}
}

// Labels for event payload values.
var (
	statusLabels = map[string]string{
		"new": "New", "open": "Open", "waiting_requester": "Waiting on requester",
		"waiting_third_party": "Waiting on third party", "resolved": "Resolved", "closed": "Closed",
	}
	priorityLabels = map[string]string{
		"critical": "Critical", "high": "High", "medium": "Medium", "low": "Low", "planning": "Planning",
	}
	timerLabels = map[string]string{"response": "first response", "resolution": "resolution"}
)

func label(m map[string]string, v string) string {
	if l, ok := m[v]; ok {
		return l
	}
	return v
}

// payload is the part of an outbox envelope a Matrix message uses.
type payload struct {
	Type string `json:"type"`
	Data struct {
		Ticket struct {
			Key       string `json:"key"`
			Title     string `json:"title"`
			Status    string `json:"status"`
			Priority  string `json:"priority"`
			Requester *struct {
				DisplayName string `json:"display_name"`
			} `json:"requester"`
			Assignee *struct {
				DisplayName string `json:"display_name"`
			} `json:"assignee"`
			Category *struct {
				Name string `json:"name"`
			} `json:"category"`
		} `json:"ticket"`
		Article *struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"article"`
		Actor *struct {
			DisplayName string `json:"display_name"`
		} `json:"actor"`
		Changes []struct {
			Type   string         `json:"type"`
			Before map[string]any `json:"before"`
			After  map[string]any `json:"after"`
		} `json:"changes"`
		Message *struct {
			Visibility string `json:"visibility"`
		} `json:"message"`
		Timer *struct {
			Kind string `json:"kind"`
		} `json:"timer"`
		Policy *struct {
			Name string `json:"name"`
		} `json:"policy"`
	} `json:"data"`
}

// render writes a one-line notice for an event. Message bodies are never
// included: a room's members aren't the ticket's audience (ADR 18).
func render(raw []byte, link string) (message, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return message{}, outbox.Permanent(fmt.Errorf("payload: %w", err))
	}
	if strings.HasPrefix(p.Type, "kb.") {
		return renderArticle(p, link)
	}
	if strings.HasPrefix(p.Type, "change_template.") {
		return renderTemplate(raw, link)
	}
	if strings.HasPrefix(p.Type, "change.") {
		return renderChange(raw, link)
	}
	t := p.Data.Ticket
	if t.Key == "" {
		return message{}, outbox.Permanent(fmt.Errorf("payload: no ticket in %s", p.Type))
	}
	actor := "Linnet"
	if p.Data.Actor != nil {
		actor = p.Data.Actor.DisplayName
	}
	var lead, tail string
	switch p.Type {
	case "ticket.created":
		lead = "New ticket"
		if t.Requester != nil {
			tail = " from " + t.Requester.DisplayName
		}
		if t.Priority != "" {
			tail += fmt.Sprintf(", %s priority", label(priorityLabels, t.Priority))
		}
	case "ticket.assigned":
		lead = "Assigned"
		if t.Assignee != nil {
			tail = fmt.Sprintf(" to %s by %s", t.Assignee.DisplayName, actor)
		} else {
			lead, tail = "Unassigned", " by "+actor
		}
	case "ticket.message_added":
		lead, tail = "New reply on", " from "+actor
		if p.Data.Message != nil && p.Data.Message.Visibility == "internal" {
			lead, tail = "Internal note on", " by "+actor
		}
	case "ticket.updated":
		lead, tail = "Updated", ": "+changes(p)+" by "+actor
	case "sla.warning", "sla.breached":
		kind := "SLA"
		if p.Data.Timer != nil {
			kind = label(timerLabels, p.Data.Timer.Kind) + " target"
		}
		lead = "Close to its " + kind + ":"
		if p.Type == "sla.breached" {
			lead = "Missed its " + kind + ":"
		}
		if p.Data.Policy != nil {
			tail = " (" + p.Data.Policy.Name + ")"
		}
	default:
		lead = p.Type
	}
	title := clip(t.Title, 200)
	plain := fmt.Sprintf("%s %s %s%s", lead, t.Key, title, tail)
	key := html.EscapeString(t.Key)
	if link != "" {
		plain += " " + link
		key = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(link), key)
	}
	h := fmt.Sprintf("%s <b>%s</b> %s%s", html.EscapeString(lead), key, html.EscapeString(title), html.EscapeString(tail))
	return message{Plain: plain, HTML: h}, nil
}

// renderArticle is the notice for a knowledge base event.
func renderArticle(p payload, link string) (message, error) {
	a := p.Data.Article
	if a == nil || a.Title == "" {
		return message{}, outbox.Permanent(fmt.Errorf("payload: no article in %s", p.Type))
	}
	lead := "Article published:"
	if p.Type == "kb.updated" {
		lead = "Article updated:"
	}
	tail := ""
	if p.Data.Actor != nil {
		tail = " by " + p.Data.Actor.DisplayName
	}
	title := clip(a.Title, 200)
	plain := lead + " " + title + tail
	name := "<b>" + html.EscapeString(title) + "</b>"
	if link != "" {
		plain += " " + link
		name = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(link), name)
	}
	return message{Plain: plain, HTML: html.EscapeString(lead) + " " + name + html.EscapeString(tail)}, nil
}

// renderChange is the notice for a change approval event.
func renderChange(raw []byte, link string) (message, error) {
	p, err := parseChangePayload(raw)
	if err != nil {
		return message{}, err
	}
	c := p.Data.Change
	if c.Key == "" {
		return message{}, outbox.Permanent(fmt.Errorf("payload: no change in %s", p.Type))
	}
	lead, tail := p.Type, " by "+p.Data.Actor.DisplayName
	switch p.Type {
	case awaitingApproval:
		lead, tail = "Approval needed:", " from "+p.Data.Actor.DisplayName
		if p.emergencyStarted() {
			lead, tail = "Emergency change started:", " by "+p.Data.Actor.DisplayName
		}
	case "change.approved":
		lead = "Change approved:"
	case "change.rejected":
		lead = "Change rejected:"
	}
	title := clip(c.Title, 200)
	plain := fmt.Sprintf("%s %s %s%s", lead, c.Key, title, tail)
	key := html.EscapeString(c.Key)
	if link != "" {
		plain += " " + link
		key = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(link), key)
	}
	h := fmt.Sprintf("%s <b>%s</b> %s%s", html.EscapeString(lead), key, html.EscapeString(title), html.EscapeString(tail))
	return message{Plain: plain, HTML: h}, nil
}

// renderTemplate is the notice for a template approval event.
func renderTemplate(raw []byte, link string) (message, error) {
	p, err := parseChangePayload(raw)
	if err != nil {
		return message{}, err
	}
	t := p.Data.Template
	if t.Name == "" {
		return message{}, outbox.Permanent(fmt.Errorf("payload: no template in %s", p.Type))
	}
	lead, tail := p.Type, " by "+p.Data.Actor.DisplayName
	switch p.Type {
	case templateAwaitingApproval:
		lead, tail = "Approval needed for standard change template", " from "+p.Data.Actor.DisplayName
	case "change_template.approved":
		lead = "Standard change template approved:"
	case "change_template.rejected":
		lead = "Standard change template rejected:"
	}
	title := clip(t.Name, 200)
	plain := lead + " " + title + tail
	name := "<b>" + html.EscapeString(title) + "</b>"
	if link != "" {
		plain += " " + link
		name = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(link), name)
	}
	return message{Plain: plain, HTML: html.EscapeString(lead) + " " + name + html.EscapeString(tail)}, nil
}

// changes summarises a ticket.updated event's changes.
func changes(p payload) string {
	t := p.Data.Ticket
	var out []string
	for _, c := range p.Data.Changes {
		switch c.Type {
		case "status_changed":
			before, _ := c.Before["status"].(string)
			after, _ := c.After["status"].(string)
			out = append(out, fmt.Sprintf("status %s → %s", label(statusLabels, before), label(statusLabels, after)))
		case "priority_changed":
			out = append(out, "priority "+label(priorityLabels, t.Priority))
		case "due_changed":
			out = append(out, "due date")
		case "fields_changed":
			out = append(out, "title or description")
		case "category_changed":
			if t.Category != nil {
				out = append(out, "category "+t.Category.Name)
			} else {
				out = append(out, "category removed")
			}
		case "tags_changed":
			out = append(out, "tags")
		case "sla_policy_changed":
			out = append(out, "SLA policy")
		default:
			out = append(out, strings.ReplaceAll(c.Type, "_", " "))
		}
	}
	if len(out) == 0 {
		return "changed"
	}
	return strings.Join(out, ", ")
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// ticketLink is the ticket's page, or "" without a base URL.
func (s *Service) ticketLink(ctx context.Context, dept uuid.UUID, key string) (string, error) {
	if s.base == nil || key == "" {
		return "", nil
	}
	slug, err := s.q.DepartmentSlug(ctx, dept)
	if err != nil {
		return "", err
	}
	return s.base.JoinPath(slug, "tickets", key).String(), nil
}

// articleLink is by ID: unlike the slug, it can't collide with another page.
func (s *Service) articleLink(ctx context.Context, dept uuid.UUID, id string) (string, error) {
	if s.base == nil || uuid.Validate(id) != nil {
		return "", nil
	}
	slug, err := s.q.DepartmentSlug(ctx, dept)
	if err != nil {
		return "", err
	}
	return s.base.JoinPath(slug, "kb", id).String(), nil
}

func (s *Service) changeLink(ctx context.Context, dept uuid.UUID, key string) (string, error) {
	if s.base == nil || key == "" {
		return "", nil
	}
	slug, err := s.q.DepartmentSlug(ctx, dept)
	if err != nil {
		return "", err
	}
	return s.base.JoinPath(slug, "changes", key).String(), nil
}

// deliverMatrix renders an event and sends it.
func (s *Service) deliverMatrix(ctx context.Context, w notifydb.Webhook, e outbox.Event) error {
	var probe struct {
		Data struct {
			Ticket struct {
				Key string `json:"key"`
			} `json:"ticket"`
			Article struct {
				ID string `json:"id"`
			} `json:"article"`
			Change struct {
				Key string `json:"key"`
			} `json:"change"`
			Template struct {
				ID string `json:"id"`
			} `json:"template"`
		} `json:"data"`
	}
	_ = json.Unmarshal(e.Payload, &probe)
	link, err := s.ticketLink(ctx, e.DepartmentID, probe.Data.Ticket.Key)
	if err != nil {
		return err
	}
	if id := probe.Data.Article.ID; id != "" {
		if link, err = s.articleLink(ctx, e.DepartmentID, id); err != nil {
			return err
		}
	}
	if key := probe.Data.Change.Key; key != "" {
		if link, err = s.changeLink(ctx, e.DepartmentID, key); err != nil {
			return err
		}
	}
	if id := probe.Data.Template.ID; id != "" {
		if link, err = s.changeLink(ctx, e.DepartmentID, "templates/"+id); err != nil {
			return err
		}
	}
	m, err := render(e.Payload, link)
	if err != nil {
		return err
	}
	_, err = s.sendMatrix(ctx, w, "linnet-"+e.ID.String(), m)
	return err
}
