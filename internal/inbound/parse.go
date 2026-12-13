// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package inbound turns mail in a department's IMAP mailbox into tickets
// and replies (ADR 25).
package inbound

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode non-UTF-8 mail
	gomail "github.com/emersion/go-message/mail"
)

// Limits on one message.
const (
	MaxMessageSize = 40 << 20 // larger messages are skipped
	maxTextPart    = 1 << 20  // text read from one part
	maxParts       = 100
)

// Email is what Linnet uses from a message.
type Email struct {
	MessageKey string // Message-ID, or a hash of the message
	From       mail.Address
	FromCount  int // addresses in From: anything but 1 is refused
	Subject    string
	InReplyTo  []string // Message-IDs from In-Reply-To and References
	// Automatic marks auto-replies, bounces and bulk mail (RFC 3834 and
	// common practice): never a ticket, never answered.
	Automatic     bool
	AutomaticWhy  string
	AuthResults   []string // Authentication-Results headers, topmost first
	Text          string   // the plain text, or text from the HTML
	Attachments   []Part
	SkippedInline int // inline parts without a file name (signatures, logos)
}

// Part is an attachment.
type Part struct {
	Filename string
	Content  []byte
}

// Parse reads a raw message.
func Parse(raw []byte) (Email, error) {
	var e Email
	r, err := gomail.CreateReader(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		return e, fmt.Errorf("parse message: %w", err)
	}
	h := r.Header

	e.MessageKey = strings.TrimSpace(h.Get("Message-Id"))
	if e.MessageKey == "" || len(e.MessageKey) > 900 {
		e.MessageKey = hashKey(raw)
	}
	from, err := h.AddressList("From")
	if err == nil {
		e.FromCount = len(from)
		if len(from) == 1 {
			e.From = mail.Address{Name: from[0].Name, Address: strings.ToLower(from[0].Address)}
		}
	}
	if s, err := h.Subject(); err == nil {
		e.Subject = s
	} else {
		e.Subject = h.Get("Subject")
	}
	for _, k := range []string{"In-Reply-To", "References"} {
		e.InReplyTo = append(e.InReplyTo, msgIDs(h.Get(k))...)
	}
	e.Automatic, e.AutomaticWhy = automatic(h.Header)
	for f := h.Fields(); f.Next(); {
		if strings.EqualFold(f.Key(), "Authentication-Results") {
			e.AuthResults = append(e.AuthResults, f.Value())
		}
	}

	var plain, html string
	for n := 0; n < maxParts; n++ {
		p, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if message.IsUnknownCharset(err) || message.IsUnknownEncoding(err) {
				continue
			}
			break // a broken part ends the message; keep what we have
		}
		switch ph := p.Header.(type) {
		case *gomail.InlineHeader:
			ct, _, _ := mime.ParseMediaType(ph.Get("Content-Type"))
			name := filenameOf(ph.Header)
			switch {
			case name != "":
				e.addAttachment(name, p.Body)
			case ct == "text/plain" && plain == "":
				plain = readText(p.Body)
			case ct == "text/html" && html == "":
				html = readText(p.Body)
			case ct == "" && plain == "": // no Content-Type: text/plain
				plain = readText(p.Body)
			default:
				e.SkippedInline++
			}
		case *gomail.AttachmentHeader:
			name, _ := ph.Filename()
			if name == "" {
				name = "attachment"
			}
			e.addAttachment(name, p.Body)
		}
	}
	if strings.TrimSpace(plain) != "" {
		e.Text = plain
	} else {
		e.Text = htmlToText(html)
	}
	return e, nil
}

func filenameOf(h message.Header) string {
	if _, params, err := h.ContentDisposition(); err == nil && params["filename"] != "" {
		return params["filename"]
	}
	if _, params, err := h.ContentType(); err == nil {
		return params["name"]
	}
	return ""
}

func (e *Email) addAttachment(name string, r io.Reader) {
	b, err := io.ReadAll(io.LimitReader(r, MaxMessageSize))
	if err != nil || len(b) == 0 {
		return
	}
	e.Attachments = append(e.Attachments, Part{Filename: name, Content: b})
}

func readText(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, maxTextPart))
	return strings.ToValidUTF8(string(b), "�")
}

func hashKey(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// msgIDs pulls <id> tokens out of In-Reply-To or References.
func msgIDs(v string) []string {
	var out []string
	for {
		i := strings.IndexByte(v, '<')
		if i < 0 {
			return out
		}
		j := strings.IndexByte(v[i:], '>')
		if j < 0 {
			return out
		}
		out = append(out, v[i+1:i+j])
		v = v[i+j+1:]
	}
}

// automatic spots mail that must never become a ticket: auto-replies,
// bounces, mailing lists and other robots. Answering them loops.
func automatic(h message.Header) (bool, string) {
	if v := strings.ToLower(strings.TrimSpace(h.Get("Auto-Submitted"))); v != "" && v != "no" {
		return true, "Auto-Submitted: " + v
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Precedence"))) {
	case "bulk", "junk", "list", "auto_reply":
		return true, "Precedence: " + h.Get("Precedence")
	}
	// Not X-Auto-Response-Suppress: Outlook sets it on ordinary mail too.
	for _, k := range []string{"X-Autoreply", "X-Autorespond"} {
		if h.Get(k) != "" {
			return true, k
		}
	}
	if rp := strings.TrimSpace(h.Get("Return-Path")); rp == "<>" {
		return true, "a bounce (empty Return-Path)"
	}
	if strings.Contains(strings.ToLower(h.Get("Content-Type")), "multipart/report") {
		return true, "a delivery report"
	}
	if from, err := mail.ParseAddress(h.Get("From")); err == nil {
		local := strings.ToLower(strings.SplitN(from.Address, "@", 2)[0])
		switch local {
		case "mailer-daemon", "postmaster", "noreply", "no-reply", "donotreply", "do-not-reply":
			return true, "sent from " + from.Address
		}
	}
	if h.Get("List-Id") != "" || h.Get("List-Unsubscribe") != "" {
		return true, "mailing list"
	}
	return false, ""
}
