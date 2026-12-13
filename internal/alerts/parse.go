// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package alerts turns monitoring tools' webhooks into tickets, one ticket
// per alert key (ADR 26).
package alerts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Formats a source can send.
const (
	FormatGeneric    = "generic"
	FormatGrafana    = "grafana"
	FormatUptimeKuma = "uptime_kuma"
	FormatBeszel     = "beszel"
)

// Formats lists them, for validation and the UI.
var Formats = []string{FormatGeneric, FormatGrafana, FormatUptimeKuma, FormatBeszel}

// Limits on one request.
const (
	MaxBody      = 1 << 20
	maxPerBody   = 50 // Grafana groups alerts; more are refused
	maxKeyLen    = 200
	maxTitleLen  = 300
	maxMessage   = 20_000
	maxLabelsLen = 2_000
)

// Notification is one alert's news: it fired (again) or recovered.
type Notification struct {
	Key       string
	Title     string
	Message   string
	Recovered bool
	// Test marks a tool's "send a test" request: accepted, nothing done.
	Test bool
}

// ErrPayload is a body Linnet can't read in the source's format.
type ErrPayload struct{ Msg string }

func (e *ErrPayload) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &ErrPayload{fmt.Sprintf(format, a...)} }

// Parse reads a request body in a source's format.
func Parse(format string, body []byte) ([]Notification, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' {
		return nil, bad("the body must be a JSON object (Uptime Kuma: set the request body to \"Preset - application/json\")")
	}
	var ns []Notification
	var err error
	switch format {
	case FormatGeneric:
		ns, err = parseGeneric(body)
	case FormatGrafana:
		ns, err = parseGrafana(body)
	case FormatUptimeKuma:
		ns, err = parseUptimeKuma(body)
	case FormatBeszel:
		ns, err = parseBeszel(body)
	default:
		return nil, fmt.Errorf("unknown format %q", format)
	}
	if err != nil {
		return nil, err
	}
	if len(ns) > maxPerBody {
		return nil, bad("at most %d alerts per request", maxPerBody)
	}
	for i := range ns {
		n := &ns[i]
		n.Key = clean(n.Key, maxKeyLen)
		n.Title = clean(n.Title, maxTitleLen)
		n.Message = strings.TrimSpace(clip(strings.ToValidUTF8(n.Message, "�"), maxMessage))
		if !n.Test && (n.Key == "" || n.Title == "") {
			return nil, bad("every alert needs a key and a title")
		}
	}
	return ns, nil
}

// decode reads JSON strictly enough to give a useful error.
func decode(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		var se *json.SyntaxError
		var te *json.UnmarshalTypeError
		switch {
		case errors.As(err, &se):
			return bad("the body isn't valid JSON")
		case errors.As(err, &te):
			return bad("%s should be a %s", te.Field, te.Type)
		}
		return bad("the body couldn't be read: %v", err)
	}
	return nil
}

// Generic: {"key", "status", "title", "message"}. Status is firing (the
// default) or resolved, with common synonyms; key defaults to the title.
type genericBody struct {
	Key     string `json:"key"`
	Status  string `json:"status"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

func parseGeneric(body []byte) ([]Notification, error) {
	var g genericBody
	if err := decode(body, &g); err != nil {
		return nil, err
	}
	rec, ok := statusWord(g.Status)
	if !ok {
		return nil, bad("status must be firing or resolved")
	}
	if strings.TrimSpace(g.Title) == "" {
		return nil, bad("title is required")
	}
	key := g.Key
	if strings.TrimSpace(key) == "" {
		key = g.Title
	}
	return []Notification{{Key: key, Title: g.Title, Message: g.Message, Recovered: rec}}, nil
}

func statusWord(s string) (recovered, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "firing", "fire", "problem", "alert", "alerting", "down", "critical", "warning", "error", "open", "triggered":
		return false, true
	case "resolved", "resolve", "ok", "up", "recovered", "recovery", "closed", "normal":
		return true, true
	}
	return false, false
}

// Grafana Alerting's webhook contact point: one request per group, each
// alert with its own status and a stable fingerprint.
type grafanaBody struct {
	Alerts []struct {
		Status       string             `json:"status"`
		Labels       map[string]string  `json:"labels"`
		Annotations  map[string]string  `json:"annotations"`
		Fingerprint  string             `json:"fingerprint"`
		GeneratorURL string             `json:"generatorURL"`
		Values       map[string]float64 `json:"values"`
	} `json:"alerts"`
	Receiver string `json:"receiver"`
}

func parseGrafana(body []byte) ([]Notification, error) {
	var g grafanaBody
	if err := decode(body, &g); err != nil {
		return nil, err
	}
	if g.Alerts == nil {
		return nil, bad("no alerts: is this a Grafana Alerting webhook?")
	}
	out := make([]Notification, 0, len(g.Alerts))
	for _, a := range g.Alerts {
		var n Notification
		switch a.Status {
		case "firing":
		case "resolved":
			n.Recovered = true
		default:
			return nil, bad("alert status must be firing or resolved")
		}
		n.Key = a.Fingerprint
		if n.Key == "" {
			n.Key = "labels:" + labelsHash(a.Labels)
		}
		name := a.Labels["alertname"]
		if name == "" {
			name = "Grafana alert"
		}
		n.Title = name
		if s := a.Annotations["summary"]; s != "" {
			n.Title = name + ": " + s
		} else if inst := a.Labels["instance"]; inst != "" {
			n.Title = name + " on " + inst
		}
		var b strings.Builder
		if d := a.Annotations["description"]; d != "" {
			b.WriteString(d + "\n\n")
		} else if s := a.Annotations["summary"]; s != "" {
			b.WriteString(s + "\n\n")
		}
		if len(a.Values) > 0 {
			keys := sortedKeys(a.Values)
			b.WriteString("Values: ")
			for i, k := range keys {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(k + " = " + strconv.FormatFloat(a.Values[k], 'g', 6, 64))
			}
			b.WriteString("\n\n")
		}
		if len(a.Labels) > 0 {
			var l strings.Builder
			for _, k := range sortedKeys(a.Labels) {
				fmt.Fprintf(&l, "%s=%s ", k, a.Labels[k])
			}
			b.WriteString("Labels: " + clip(strings.TrimSpace(l.String()), maxLabelsLen) + "\n\n")
		}
		if u := a.GeneratorURL; strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
			b.WriteString("Rule: <" + u + ">\n")
		}
		n.Message = b.String()
		out = append(out, n)
	}
	if len(out) == 0 {
		return []Notification{{Test: true}}, nil
	}
	return out, nil
}

func labelsHash(l map[string]string) string {
	h := sha256.New()
	for _, k := range sortedKeys(l) {
		fmt.Fprintf(h, "%s\x00%s\x00", k, l[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Uptime Kuma's webhook notification (the default JSON body):
// {heartbeat, monitor, msg}. A test notification has no heartbeat.
type kumaBody struct {
	Heartbeat *struct {
		Status int    `json:"status"` // 0 down, 1 up, 2 pending, 3 maintenance
		Msg    string `json:"msg"`
	} `json:"heartbeat"`
	Monitor *struct {
		ID       json.Number `json:"id"`
		Name     string      `json:"name"`
		URL      string      `json:"url"`
		Hostname string      `json:"hostname"`
	} `json:"monitor"`
	Msg string `json:"msg"`
}

func parseUptimeKuma(body []byte) ([]Notification, error) {
	var k kumaBody
	if err := decode(body, &k); err != nil {
		return nil, err
	}
	if k.Heartbeat == nil || k.Monitor == nil {
		return []Notification{{Test: true}}, nil // "Test" in Uptime Kuma
	}
	if k.Monitor.ID == "" {
		return nil, bad("monitor.id is missing")
	}
	n := Notification{Key: "monitor:" + k.Monitor.ID.String(), Title: k.Monitor.Name + " is down"}
	switch k.Heartbeat.Status {
	case 0:
	case 1:
		n.Recovered = true
		n.Title = k.Monitor.Name + " is up"
	default:
		return nil, nil // pending or maintenance: nothing to do
	}
	var b strings.Builder
	if m := strings.TrimSpace(k.Heartbeat.Msg); m != "" {
		b.WriteString(m + "\n\n")
	} else if k.Msg != "" {
		b.WriteString(k.Msg + "\n\n")
	}
	switch {
	case strings.HasPrefix(k.Monitor.URL, "https://") || strings.HasPrefix(k.Monitor.URL, "http://"):
		b.WriteString("Monitor: <" + k.Monitor.URL + ">\n")
	case k.Monitor.Hostname != "":
		b.WriteString("Host: " + k.Monitor.Hostname + "\n")
	}
	n.Message = b.String()
	return []Notification{n}, nil
}

// Beszel sends Shoutrrr's generic JSON template, {title, message}, with
// no status or key: both come from the title's known shapes. Anything
// else is a firing alert keyed by its title.
type beszelBody struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

var (
	beszelThreshold = regexp.MustCompile(`^(.+?) (above|below) threshold$`)
	beszelStatus    = regexp.MustCompile(`^Connection to (.+?) is (down|up)$`)
)

func parseBeszel(body []byte) ([]Notification, error) {
	var b beszelBody
	if err := decode(body, &b); err != nil {
		return nil, err
	}
	// Titles may end in an emoji: drop trailing symbols and spaces.
	title := strings.TrimRightFunc(strings.TrimSpace(b.Title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if title == "" {
		return nil, bad("title is required (Beszel: use generic://…?template=json)")
	}
	n := Notification{Key: title, Title: title, Message: b.Message}
	if m := beszelThreshold.FindStringSubmatch(title); m != nil {
		n.Key = m[1] + " threshold"
		n.Recovered = m[2] == "below"
		n.Title = m[1] + " above threshold"
	} else if m := beszelStatus.FindStringSubmatch(title); m != nil {
		n.Key = "connection:" + m[1]
		n.Recovered = m[2] == "up"
		n.Title = "Connection to " + m[1] + " is down"
	}
	return []Notification{n}, nil
}

// clean makes a one-line, trimmed, bounded string.
func clean(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	return clip(s, n)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8ValidEnd(s) {
		s = s[:len(s)-1]
	}
	return s
}

func utf8ValidEnd(s string) bool { return strings.ToValidUTF8(s, "") == s }
