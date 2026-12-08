// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package markdown

import (
	"strings"
	"testing"
)

func TestToHTMLFeatures(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"emphasis", "**bold** _it_", []string{"<strong>bold</strong>", "<em>it</em>"}},
		{"code block", "```\nrm -rf /\n```", []string{"<pre><code>rm -rf /\n</code></pre>"}},
		{"table", "| a | b |\n|---|---|\n| 1 | 2 |", []string{"<table>", "<td>1</td>"}},
		{"strikethrough", "~~gone~~", []string{"<del>gone</del>"}},
		{"autolink gets safe attributes", "see https://example.org", []string{`href="https://example.org"`, `rel="nofollow noreferrer noopener"`, `target="_blank"`}},
		{"task list", "- [x] done", []string{`<input checked="" disabled="" type="checkbox"`}},
		{"hard wraps keep line breaks", "line one\nline two", []string{"line one<br>"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ToHTML(tt.in)
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("ToHTML(%q) = %q, missing %q", tt.in, got, w)
				}
			}
		})
	}
}

// Nothing a user types may produce script execution in the browser.
func TestToHTMLBlocksXSS(t *testing.T) {
	attacks := []string{
		`<script>alert(1)</script>`,
		`<img src=x onerror=alert(1)>`,
		`[click](javascript:alert(1))`,
		`[click](JaVaScRiPt:alert(1))`,
		`[click](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)`,
		`![x](javascript:alert(1))`,
		`<a href="javascript:alert(1)">x</a>`,
		`<iframe src="https://evil.example"></iframe>`,
		`<svg onload=alert(1)>`,
		`<details open ontoggle=alert(1)>`,
		`<style>body{display:none}</style>`,
		"```\n</code></pre><script>alert(1)</script>\n```",
		`<form action="https://evil.example"><input name=password></form>`,
		`[x](https://example.org "\" onmouseover=\"alert(1)")`,
	}
	forbidden := []string{"<script", "onerror", "onload", "ontoggle", "onmouseover=", "javascript:", "<iframe", "<svg", "<style", "<form", "data:text/html"}
	for _, a := range attacks {
		got := strings.ToLower(ToHTML(a))
		for _, f := range forbidden {
			if strings.Contains(got, f) {
				t.Errorf("ToHTML(%q) = %q contains %q", a, got, f)
			}
		}
	}
}
