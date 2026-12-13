// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// htmlToText keeps the words of an HTML body and its line breaks. The
// result is stored as Markdown and rendered through bluemonday like any
// reply, so nothing here needs to be safe HTML.
func htmlToText(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return ""
	}
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "head", "title":
				return
			case "br":
				b.WriteString("\n")
			case "p", "div", "tr", "li", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "table":
				b.WriteString("\n")
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(strings.Join(strings.Fields(n.Data), " "))
			if strings.HasSuffix(n.Data, " ") || strings.HasSuffix(n.Data, "\n") {
				b.WriteString(" ")
			}
		}
		if n.Type == html.ElementNode && n.Data == "blockquote" {
			// Quoted replies: everything inside is the earlier mail.
			var q strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				q.WriteString(textOf(c))
			}
			for _, l := range strings.Split(strings.TrimSpace(q.String()), "\n") {
				b.WriteString("> " + l + "\n")
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "p", "div", "tr", "li", "table":
				b.WriteString("\n")
			}
		}
	}
	walk(doc)
	return tidy(b.String())
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		if n.Type == html.ElementNode && (n.Data == "br" || n.Data == "p" || n.Data == "div") {
			b.WriteString("\n")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

var blankRuns = regexp.MustCompile(`\n{3,}`)

func tidy(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(strings.ReplaceAll(l, " ", " "), " \t")
	}
	return strings.TrimSpace(blankRuns.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// Where a reply's quoted history starts, in common mail clients.
var replyMarkers = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^On .{1,200}\bwrote:\s*$`),                   // Gmail, Apple Mail, Thunderbird
	regexp.MustCompile(`(?m)^On .{1,200}\n.{1,200}\bwrote:\s*$`),         // ...wrapped over two lines
	regexp.MustCompile(`(?mi)^-{2,}\s*Original Message\s*-{2,}\s*$`),     // Outlook (older)
	regexp.MustCompile(`(?m)^_{10,}\s*$`),                                // Outlook (newer): a rule, then From:
	regexp.MustCompile(`(?m)^From: .+\n(Sent|Date): .+\n(To|Subject): `), // Outlook headers
}

// sigDelim is the standard signature separator, "-- ".
var sigDelim = regexp.MustCompile(`(?m)^-- ?$`)

// StripReply drops the quoted earlier mail and the signature, keeping
// what the person wrote. If that would leave nothing, the whole text is
// kept: losing a message is worse than a long one.
func StripReply(s string) string {
	s = tidy(s)
	cut := len(s)
	for _, re := range replyMarkers {
		if loc := re.FindStringIndex(s); loc != nil && loc[0] < cut {
			cut = loc[0]
		}
	}
	if loc := sigDelim.FindStringIndex(s); loc != nil && loc[0] < cut {
		cut = loc[0]
	}
	out := s[:cut]
	// Trailing "> " lines (bottom of a top-posted reply).
	lines := strings.Split(strings.TrimRight(out, "\n "), "\n")
	for len(lines) > 0 {
		l := strings.TrimSpace(lines[len(lines)-1])
		if strings.HasPrefix(l, ">") || l == "" {
			lines = lines[:len(lines)-1]
			continue
		}
		break
	}
	out = strings.TrimSpace(strings.Join(lines, "\n"))
	if out == "" {
		return s
	}
	return out
}
