// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"slices"
	"strings"
	"testing"
)

func crlf(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }

func TestParse(t *testing.T) {
	raw := crlf(`From: "Ann Example" <Ann@Example.COM>
To: it@acme.example
Subject: =?utf-8?q?Printer_=E2=80=94_jammed?=
Message-ID: <m1@example.com>
In-Reply-To: <ticket-abc@acme.example>
References: <x@y> <ticket-abc@acme.example>
Authentication-Results: mx.acme.example; dmarc=pass header.from=example.com
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=b1

--b1
Content-Type: multipart/alternative; boundary=b2

--b2
Content-Type: text/plain; charset=iso-8859-1
Content-Transfer-Encoding: quoted-printable

Caf=E9 printer is jammed.
--b2
Content-Type: text/html

<p>ignored</p>
--b2--
--b1
Content-Type: application/pdf; name=report.pdf
Content-Disposition: attachment; filename=report.pdf
Content-Transfer-Encoding: base64

JVBERi0xLjQK
--b1--
`)
	e, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if e.MessageKey != "<m1@example.com>" || e.From.Address != "ann@example.com" || e.From.Name != "Ann Example" || e.FromCount != 1 {
		t.Errorf("headers: %+v", e)
	}
	if e.Subject != "Printer — jammed" {
		t.Errorf("subject %q", e.Subject)
	}
	if !slices.Equal(e.InReplyTo, []string{"ticket-abc@acme.example", "x@y", "ticket-abc@acme.example"}) {
		t.Errorf("in-reply-to %q", e.InReplyTo)
	}
	if strings.TrimSpace(e.Text) != "Café printer is jammed." {
		t.Errorf("text %q", e.Text)
	}
	if len(e.Attachments) != 1 || e.Attachments[0].Filename != "report.pdf" || string(e.Attachments[0].Content) != "%PDF-1.4\n" {
		t.Errorf("attachments %+v", e.Attachments)
	}
	if len(e.AuthResults) != 1 || e.Automatic {
		t.Errorf("auth %q automatic %v", e.AuthResults, e.Automatic)
	}
}

func TestParseHTMLOnlyAndNoMessageID(t *testing.T) {
	raw := crlf(`From: a@example.com
Subject: hi
Content-Type: text/html

<html><head><style>p{}</style></head><body><p>Hello&nbsp;there</p><p>Line <b>two</b><br>three</p><script>x()</script></body></html>
`)
	e, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if e.Text != "Hello there\n\nLine two\nthree" {
		t.Errorf("text %q", e.Text)
	}
	if !strings.HasPrefix(e.MessageKey, "sha256:") {
		t.Errorf("key %q", e.MessageKey)
	}
}

func TestAutomatic(t *testing.T) {
	for _, tc := range []struct {
		name, headers string
		want          bool
	}{
		{"person", "From: a@example.com", false},
		{"auto-submitted no", "From: a@example.com\nAuto-Submitted: no", false},
		{"outlook suppress header on ordinary mail", "From: a@example.com\nX-Auto-Response-Suppress: All", false},
		{"auto-reply", "From: a@example.com\nAuto-Submitted: auto-replied", true},
		{"linnet's own", "From: it@acme.example\nAuto-Submitted: auto-generated", true},
		{"bulk", "From: a@example.com\nPrecedence: bulk", true},
		{"list", "From: a@example.com\nList-Id: <l.example.com>", true},
		{"bounce", "From: a@example.com\nReturn-Path: <>", true},
		{"mailer-daemon", "From: MAILER-DAEMON@example.com", true},
		{"noreply", "From: no-reply@example.com", true},
		{"report", "From: a@example.com\nContent-Type: multipart/report; report-type=delivery-status; boundary=x", true},
	} {
		e, err := Parse(crlf(tc.headers + "\nSubject: s\n\nbody\n"))
		if err != nil {
			t.Fatal(err)
		}
		if e.Automatic != tc.want {
			t.Errorf("%s: automatic %v (%s), want %v", tc.name, e.Automatic, e.AutomaticWhy, tc.want)
		}
	}
}

func TestAuthenticated(t *testing.T) {
	for _, tc := range []struct {
		name     string
		headers  []string
		from, id string
		want     bool
	}{
		{"dmarc pass", []string{"mx.acme.example; dmarc=pass (p=none) header.from=example.com"}, "a@example.com", "", true},
		{"dmarc pass, other from", []string{"mx; dmarc=pass header.from=evil.example"}, "a@example.com", "", false},
		{"dkim aligned", []string{"mx; dkim=pass header.d=example.com header.s=s1; spf=fail"}, "a@example.com", "", true},
		{"dkim parent domain", []string{"mx; dkim=pass header.d=example.com"}, "a@mail.example.com", "", true},
		{"dkim other domain", []string{"mx; dkim=pass header.d=sendgrid.net"}, "a@example.com", "", false},
		{"dkim bare tld", []string{"mx; dkim=pass header.d=com"}, "a@example.com", "", false},
		{"spf aligned", []string{"mx; spf=pass smtp.mailfrom=bounce@example.com"}, "a@example.com", "", true},
		{"spf other", []string{"mx; spf=pass smtp.mailfrom=bounce@mailer.example"}, "a@example.com", "", false},
		{"all fail", []string{"mx; dmarc=fail header.from=example.com; dkim=fail; spf=softfail"}, "a@example.com", "", false},
		{"none", nil, "a@example.com", "", false},
		{"only topmost counts", []string{"mx; dmarc=fail", "forged; dmarc=pass"}, "a@example.com", "", false},
		{"named server", []string{"forged; dmarc=fail", "mx.acme.example; dmarc=pass"}, "a@example.com", "mx.acme.example", true},
		{"named server missing", []string{"forged; dmarc=pass"}, "a@example.com", "mx.acme.example", false},
		{"comment can't fake a result", []string{"mx; spf=fail (dkim=pass header.d=example.com)"}, "a@example.com", "", false},
	} {
		got, why := Authenticated(tc.headers, tc.from, tc.id)
		if got != tc.want {
			t.Errorf("%s: %v (%s), want %v", tc.name, got, why, tc.want)
		}
	}
}

func TestStripReply(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"gmail", "Thanks, fixed.\n\nOn Mon, 7 Dec 2026 at 10:00, IT <it@acme.example> wrote:\n> old\n> text", "Thanks, fixed."},
		{"wrapped", "Yes\n\nOn Mon, 7 Dec 2026 at 10:00, Linnet IT Department\n<it@acme.example> wrote:\n> old", "Yes"},
		{"outlook", "Still broken.\n\n________________________________\nFrom: IT\nSent: Monday\nTo: Ann", "Still broken."},
		{"outlook headers", "Ok\r\n\r\nFrom: IT <it@acme.example>\r\nSent: 07 December 2026 10:00\r\nTo: Ann\r\nSubject: x", "Ok"},
		{"original message", "See below\n-----Original Message-----\nFrom: x", "See below"},
		{"signature", "Hello\n-- \nAnn\nAcme", "Hello"},
		{"trailing quotes", "Done\n\n> earlier\n> more", "Done"},
		{"inline replies kept", "> question?\nanswer\n> next?\nanswer 2", "> question?\nanswer\n> next?\nanswer 2"},
		{"only quote kept whole", "On Mon, x wrote:\n> all of it", "On Mon, x wrote:\n> all of it"},
	} {
		if got := StripReply(tc.in); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCleanSubject(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Printer jammed", "Printer jammed"},
		{"RE: Fwd: printer", "printer"},
		{"Re: [IT-42] Resolved: Printer jammed", "Printer jammed"},
		{"Re: [HR-3] Leave", "[HR-3] Leave"},
		{"AW: Re[2]: VPN", "VPN"},
		{"   ", "(no subject)"},
		{"Re:", "(no subject)"},
	} {
		if got := cleanSubject(tc.in, "IT"); got != tc.want {
			t.Errorf("cleanSubject(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidHost(t *testing.T) {
	for h, want := range map[string]bool{
		"imap.example.com": true, "10.0.0.5": true, "::1": true, "localhost": true,
		"": false, "a..b": false, "evil.com/x": false, "a b": false, strings.Repeat("a", 64) + ".com": false,
	} {
		if validHost(h) != want {
			t.Errorf("validHost(%q) = %v", h, !want)
		}
	}
}
