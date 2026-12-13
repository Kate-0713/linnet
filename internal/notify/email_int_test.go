// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify_test

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets"
)

// smtpServer is a fake SMTP server: enough of RFC 5321 for net/smtp.
type smtpServer struct {
	ln       net.Listener
	tls      *tls.Config // offers STARTTLS when set
	authMech string      // "PLAIN LOGIN", "LOGIN"; "" offers no AUTH
	rcptCode int         // reply to RCPT TO
	mu       sync.Mutex
	mails    []received
	creds    []string
}

type received struct {
	from, to string
	tls      bool
	msg      *mail.Message
	text     string // the text/plain part
	html     string
}

func newSMTP(t *testing.T) *smtpServer {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &smtpServer{ln: ln, authMech: "PLAIN LOGIN", rcptCode: 250}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *smtpServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *smtpServer) sent() []received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]received(nil), s.mails...)
}

func (s *smtpServer) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	say := func(l string) { _, _ = io.WriteString(c, l+"\r\n") }
	read := func() string { l, _ := r.ReadString('\n'); return strings.TrimRight(l, "\r\n") }
	say("220 fake ESMTP")
	var from, to string
	secure := false
	s.mu.Lock()
	mech, rcpt, tlsCfg := s.authMech, s.rcptCode, s.tls
	s.mu.Unlock()
	for {
		line := read()
		cmd := strings.ToUpper(line)
		switch {
		case line == "":
			return
		case strings.HasPrefix(cmd, "EHLO"):
			say("250-fake")
			if tlsCfg != nil && !secure {
				say("250-STARTTLS")
			}
			if mech != "" {
				say("250-AUTH " + mech)
			}
			say("250 8BITMIME")
		case cmd == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, tlsCfg)
			if tc.HandshakeContext(ctx) != nil {
				return
			}
			c, r, secure = tc, bufio.NewReader(tc), true
			say = func(l string) { _, _ = io.WriteString(c, l+"\r\n") }
		case strings.HasPrefix(cmd, "AUTH PLAIN "):
			b, _ := base64.StdEncoding.DecodeString(line[len("AUTH PLAIN "):])
			s.mu.Lock()
			s.creds = append(s.creds, "PLAIN "+strings.ReplaceAll(string(b), "\x00", "|"))
			s.mu.Unlock()
			say("235 ok")
		case cmd == "AUTH LOGIN":
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			u, _ := base64.StdEncoding.DecodeString(read())
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			p, _ := base64.StdEncoding.DecodeString(read())
			s.mu.Lock()
			s.creds = append(s.creds, "LOGIN "+string(u)+"|"+string(p))
			s.mu.Unlock()
			say("235 ok")
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			from, _, _ = strings.Cut(strings.Trim(line[len("MAIL FROM:"):], "< "), ">")
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			to, _, _ = strings.Cut(strings.Trim(line[len("RCPT TO:"):], "< "), ">")
			say(strconv.Itoa(rcpt) + " rcpt")
		case cmd == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			s.record(from, to, secure, b.String())
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (s *smtpServer) record(from, to string, secure bool, raw string) {
	got := received{from: from, to: to, tls: secure}
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err == nil {
		got.msg = msg
		_, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
		mr := multipart.NewReader(msg.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			if strings.HasPrefix(p.Header.Get("Content-Type"), "text/plain") {
				got.text = string(b)
			} else {
				got.html = string(b)
			}
		}
	}
	s.mu.Lock()
	s.mails = append(s.mails, got)
	s.mu.Unlock()
}

// mailWorld: a department with a requester and a technician, tickets,
// and the email sink wired to a fake SMTP server.
type mailWorld struct {
	*world
	smtp      *smtpServer
	rbac      *rbac.Store
	tickets   *tickets.Service
	tech, req uuid.UUID
}

func newMailWorld(t *testing.T) *mailWorld {
	t.Helper()
	w := &mailWorld{world: newWorld(t), smtp: newSMTP(t)}
	w.disp.Register(w.svc.EmailSink())
	w.svc.SetBaseURL(&url.URL{Scheme: "https", Host: "help.example.org"})
	w.rbac = rbac.NewStore(w.db)
	if err := w.rbac.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	w.tickets = tickets.NewService(w.db, w.rbac, func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now })
	w.tech = w.user("tess", "Tess Tech", "tess@example.org", rbac.RoleTechnician)
	w.req = w.user("rory", "Rory Requester", "rory@example.org", rbac.RoleRequester)
	w.configure(notify.SecurityNone, "", "")
	if _, err := w.svc.SetDepartmentEmail(ctx, w.actor, w.it, notify.DepartmentEmailInput{Enabled: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *mailWorld) configure(security, user, pass string) {
	w.t.Helper()
	in := notify.EmailSettingsInput{
		Host: ptr("127.0.0.1"), Port: ptr(w.smtp.port()), Security: &security, Username: &user,
		FromName: ptr("Kate's helpdesk"), FromAddress: ptr("help@example.org"),
	}
	if pass != "" {
		in.Password = &pass
	}
	if _, err := w.svc.SetEmailSettings(ctx, w.actor, in); err != nil {
		w.t.Fatal(err)
	}
}

func (w *mailWorld) user(name, display, email, role string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	if _, err := w.db.ExecContext(ctx, `INSERT INTO users (id, username, display_name, email) VALUES (?, ?, ?, ?)`, id, name, display, email); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.db.ExecContext(ctx, `INSERT INTO memberships (user_id, department_id, role_id) SELECT ?, ?, id FROM roles WHERE key = ?`, id, w.it, role); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *mailWorld) as(user uuid.UUID) tickets.Caller {
	p, err := w.rbac.PermissionsFor(ctx, user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return tickets.Caller{UserID: user, DepartmentID: w.it, Perms: p}
}

func (w *mailWorld) ticket() tickets.Ticket {
	w.t.Helper()
	tk, err := w.tickets.Create(ctx, w.as(w.req), tickets.CreateInput{Title: "Printer jammed", Description: "Tray 2"})
	if err != nil {
		w.t.Fatal(err)
	}
	return tk
}

func (w *mailWorld) message(tk tickets.Ticket, by uuid.UUID, body string, vis tickets.Visibility) {
	w.t.Helper()
	if _, _, err := w.tickets.AddMessage(ctx, w.as(by), tk.Number, tickets.MessageInput{Body: body, Visibility: vis}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *mailWorld) setStatus(tk tickets.Ticket, by uuid.UUID, st tickets.Status) {
	w.t.Helper()
	if _, err := w.tickets.Update(ctx, w.as(by), tk.Number, tickets.Patch{Status: &st}); err != nil {
		w.t.Fatal(err)
	}
}

func TestRequesterEmails(t *testing.T) {
	t.Parallel()
	w := newMailWorld(t)
	tk := w.ticket()
	w.message(tk, w.tech, "Try **turning it off** and on again", tickets.Public)
	w.message(tk, w.tech, "Supplier price is £12, don't tell them", tickets.Internal)
	w.message(tk, w.req, "Still jammed", tickets.Public)
	w.setStatus(tk, w.tech, tickets.StatusResolved)
	w.run()

	got := w.smtp.sent()
	if len(got) != 2 {
		t.Fatalf("%d emails, want a reply and a resolution: %+v", len(got), got)
	}
	// Deliveries run in parallel: order by subject.
	reply, resolved := got[0], got[1]
	if strings.Contains(reply.msg.Header.Get("Subject"), "Resolved") {
		reply, resolved = resolved, reply
	}
	if reply.to != "rory@example.org" || reply.from != "help@example.org" {
		t.Errorf("envelope %s → %s", reply.from, reply.to)
	}
	h := reply.msg.Header
	dec := new(mime.WordDecoder)
	subj, _ := dec.DecodeHeader(h.Get("Subject"))
	from, _ := h.AddressList("From")
	if subj != "[IT-1] Printer jammed" || from[0].Name != "IT" || h.Get("Auto-Submitted") != "auto-generated" {
		t.Errorf("headers %v / %q", h, subj)
	}
	if !strings.Contains(reply.text, "Tess Tech replied") || !strings.Contains(reply.html, "<strong>turning it off</strong>") ||
		!strings.Contains(reply.text, "https://help.example.org/it/tickets/IT-1") {
		t.Errorf("reply:\n%s\n%s", reply.text, reply.html)
	}
	for _, m := range got {
		if strings.Contains(m.text+m.html, "Supplier price") || strings.Contains(m.text+m.html, "Still jammed") {
			t.Errorf("note or own reply emailed:\n%s", m.text)
		}
	}
	if !strings.Contains(resolved.text, "has been resolved by Tess Tech") || !strings.Contains(resolved.text, "after 7 days") {
		t.Errorf("resolved:\n%s", resolved.text)
	}
	// Both thread on the ticket.
	if reply.msg.Header.Get("References") == "" || reply.msg.Header.Get("References") != resolved.msg.Header.Get("References") {
		t.Error("emails don't share a thread")
	}
}

// With email-to-ticket on, replies go to the department's mailbox and the
// footer says so; an inactive mailbox doesn't count.
func TestRequesterEmailsReplyTo(t *testing.T) {
	t.Parallel()
	for _, active := range []bool{true, false} {
		w := newMailWorld(t)
		if _, err := w.db.ExecContext(ctx, `INSERT INTO mailboxes (id, department_id, address, host, port, security, username, password, active)
			VALUES (?, ?, 'it-desk@example.org', 'imap.example.org', 993, 'tls', 'u', x'00', ?)`, uuid.Must(uuid.NewV7()), w.it, active); err != nil {
			t.Fatal(err)
		}
		tk := w.ticket()
		w.message(tk, w.tech, "On it", tickets.Public)
		w.run()
		got := w.smtp.sent()
		if len(got) != 1 {
			t.Fatalf("%d emails", len(got))
		}
		rt := got[0].msg.Header.Get("Reply-To")
		replyable := strings.Contains(got[0].text, "Reply to this email") && strings.Contains(got[0].html, "Reply to this email")
		if active && (rt != "<it-desk@example.org>" || !replyable) {
			t.Errorf("active: Reply-To %q, footer:\n%s", rt, got[0].text)
		}
		if !active && (rt != "" || replyable) {
			t.Errorf("inactive: Reply-To %q, footer:\n%s", rt, got[0].text)
		}
	}
}

func TestEmailOffAndGone(t *testing.T) {
	t.Parallel()
	w := newMailWorld(t)
	tk := w.ticket()

	// Department switched off: nothing routed.
	if _, err := w.svc.SetDepartmentEmail(ctx, w.actor, w.it, notify.DepartmentEmailInput{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	w.message(tk, w.tech, "one", tickets.Public)
	w.run()
	if n := len(w.smtp.sent()); n != 0 {
		t.Fatalf("%d emails while off", n)
	}

	// Back on, but the requester leaves the department before delivery.
	if _, err := w.svc.SetDepartmentEmail(ctx, w.actor, w.it, notify.DepartmentEmailInput{Enabled: ptr(true), FromName: ptr("Acme IT"), FromAddress: ptr("it@acme.example")}); err != nil {
		t.Fatal(err)
	}
	w.message(tk, w.tech, "two", tickets.Public)
	if _, err := w.disp.FanOut(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ExecContext(ctx, `DELETE FROM memberships WHERE user_id = ?`, w.req); err != nil {
		t.Fatal(err)
	}
	w.run()
	if n := len(w.smtp.sent()); n != 0 {
		t.Fatalf("%d emails to someone who left", n)
	}
	if _, err := w.db.ExecContext(ctx, `INSERT INTO memberships (user_id, department_id, role_id) SELECT ?, ?, id FROM roles WHERE key = 'requester'`, w.req, w.it); err != nil {
		t.Fatal(err)
	}
	w.message(tk, w.tech, "three", tickets.Public)
	w.run()
	got := w.smtp.sent()
	if len(got) != 1 || got[0].from != "it@acme.example" {
		t.Fatalf("emails %+v", got)
	}
	from, _ := got[0].msg.Header.AddressList("From")
	if from[0].Name != "Acme IT" {
		t.Errorf("from %v", from)
	}
}

func TestSMTPSecurityAndAuth(t *testing.T) {
	t.Parallel()
	w := newMailWorld(t)
	srv := httptest.NewTLSServer(nil) // borrow its certificate
	t.Cleanup(srv.Close)
	newHomeserver(t, 200) // trusts the httptest certificate for senders
	w.smtp.mu.Lock()
	w.smtp.tls = srv.TLS.Clone()
	w.smtp.authMech = "LOGIN" // as Microsoft 365
	w.smtp.mu.Unlock()
	w.configure(notify.SecuritySTARTTLS, "bot@example.org", "s3cret")

	if err := w.svc.TestEmail(ctx, uuid.Nil, "kate@example.org"); err != nil {
		t.Fatal(err)
	}
	got := w.smtp.sent()
	if len(got) != 1 || !got[0].tls || got[0].to != "kate@example.org" || !strings.Contains(got[0].text, "test email") {
		t.Fatalf("test email %+v", got)
	}
	w.smtp.mu.Lock()
	creds := w.smtp.creds
	w.smtp.mu.Unlock()
	if len(creds) != 1 || creds[0] != "LOGIN bot@example.org|s3cret" {
		t.Errorf("creds %v", creds)
	}
	// The password is never returned.
	e, _ := w.svc.EmailSettings(ctx)
	if !e.HasPassword {
		t.Error("HasPassword false")
	}

	// A rejected recipient fails permanently; a 4xx retries.
	for code, permanent := range map[int]bool{550: true, 451: false} {
		w.smtp.mu.Lock()
		w.smtp.rcptCode = code
		w.smtp.mu.Unlock()
		err := w.svc.TestEmail(ctx, uuid.Nil, "kate@example.org")
		if err == nil || isPermanent(err) != permanent {
			t.Errorf("RCPT %d: %v (permanent %v)", code, err, isPermanent(err))
		}
	}

	// No STARTTLS offered: refuse rather than send the password in clear.
	w.smtp.mu.Lock()
	w.smtp.tls, w.smtp.rcptCode = nil, 250
	w.smtp.mu.Unlock()
	if err := w.svc.TestEmail(ctx, uuid.Nil, "kate@example.org"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("no STARTTLS: %v", err)
	}
}

func TestEmailSettingsValidation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, tc := range []struct {
		name  string
		in    notify.EmailSettingsInput
		field string
	}{
		{"host with port", notify.EmailSettingsInput{Host: ptr("smtp.example.org:587"), FromAddress: ptr("a@example.org")}, "host"},
		{"bad port", notify.EmailSettingsInput{Port: ptr(0)}, "port"},
		{"bad security", notify.EmailSettingsInput{Security: ptr("ssl")}, "security"},
		{"bad from", notify.EmailSettingsInput{FromAddress: ptr("Kate <kate@example.org>")}, "from_address"},
		{"host without from", notify.EmailSettingsInput{Host: ptr("smtp.example.org")}, "from_address"},
		{"blank name", notify.EmailSettingsInput{FromName: ptr("\r\n ")}, "from_name"},
	} {
		if _, err := w.svc.SetEmailSettings(ctx, w.actor, tc.in); !fieldErr(err, tc.field) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if _, err := w.svc.SetDepartmentEmail(ctx, w.actor, w.it, notify.DepartmentEmailInput{FromAddress: ptr("nope")}); !fieldErr(err, "from_address") {
		t.Errorf("dept from: %v", err)
	}
	if err := w.svc.TestEmail(ctx, uuid.Nil, "kate@example.org"); !fieldErr(err, "to") {
		t.Errorf("test before setup: %v", err)
	}
	if _, err := w.svc.TestEmailToSelf(ctx, w.it, uuid.Must(uuid.NewV7())); !fieldErr(err, "to") {
		t.Errorf("test to self without address: %v", err)
	}
}
