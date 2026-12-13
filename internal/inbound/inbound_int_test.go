// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/inbound"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

var ctx = context.Background()

// imapServer is an in-memory IMAP server on 127.0.0.1 with implicit TLS
// (or STARTTLS) and one account, it@acme.example / secret.
type imapServer struct {
	port  int
	user  *imapmemserver.User
	roots *x509.CertPool
}

var trustOnce sync.Once

func newIMAP(t *testing.T, starttls bool) *imapServer {
	t.Helper()
	// httptest's certificate covers 127.0.0.1.
	hs := httptest.NewTLSServer(nil)
	cert := hs.TLS.Certificates[0]
	pool := x509.NewCertPool()
	pool.AddCert(hs.Certificate())
	hs.Close()
	trustOnce.Do(func() { inbound.TrustForTests(pool) })
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}

	mem := imapmemserver.New()
	u := imapmemserver.NewUser("it@acme.example", "secret")
	if err := u.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(u)
	opts := &imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:   imap.CapSet{imap.CapIMAP4rev1: {}},
		Logger: discard{},
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if starttls {
		opts.TLSConfig = tlsCfg
	} else {
		ln = tls.NewListener(ln, tlsCfg)
	}
	srv := imapserver.New(opts)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &imapServer{port: ln.Addr().(*net.TCPAddr).Port, user: u, roots: pool}
}

type discard struct{}

func (discard) Printf(string, ...any) {}

func (s *imapServer) deliver(t *testing.T, raw string) {
	t.Helper()
	if _, err := s.user.Append("INBOX", bytes.NewReader([]byte(strings.ReplaceAll(raw, "\n", "\r\n"))), &imap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
}

// seen reports which messages are flagged \Seen, oldest first.
func (s *imapServer) seen(t *testing.T) []bool {
	t.Helper()
	c, err := imapclient.DialTLS(fmt.Sprintf("127.0.0.1:%d", s.port), &imapclient.Options{TLSConfig: &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS12}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Login("it@acme.example", "secret").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	var all imap.SeqSet
	all.AddRange(1, 0)
	bufs, err := c.Fetch(all, &imap.FetchOptions{Flags: true}).Collect()
	if err != nil {
		t.Fatal(err)
	}
	var out []bool
	for _, b := range bufs {
		seen := false
		for _, f := range b.Flags {
			seen = seen || f == imap.FlagSeen
		}
		out = append(out, seen)
	}
	return out
}

func asFieldErrors(err error, fe *validate.FieldErrors) bool { return errors.As(err, fe) }

type world struct {
	t        *testing.T
	db       *store.DB
	svc      *inbound.Service
	tickets  *tickets.Service
	imap     *imapServer
	it       uuid.UUID
	ann      uuid.UUID // requester in IT
	tech     uuid.UUID
	admin    audit.Actor
	accounts *accounts.Service
	depts    *departments.Service
	roles    map[string]uuid.UUID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := storetest.New(t)
	rb := rbac.NewStore(db)
	if err := rb.EnsureBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: db, admin: audit.Actor{Username: "admin"}, roles: map[string]uuid.UUID{}}
	rows, err := db.QueryContext(ctx, `SELECT key, id FROM roles WHERE key IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		var id uuid.UUID
		if err := rows.Scan(&k, &id); err != nil {
			t.Fatal(err)
		}
		w.roles[k] = id
	}
	_ = rows.Close()

	w.accounts = accounts.NewService(db, auth.NewHasher(auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}, 4), &url.URL{Scheme: "https", Host: "linnet.acme.example"}, accounts.Config{})
	w.depts = departments.NewService(db, nil)
	w.tickets = tickets.NewService(db, rb, nil)
	fs, err := attachments.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.tickets.SetStore(fs)
	box, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) ([]netip.Prefix, error) {
		return []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, nil
	}
	w.svc = inbound.NewService(db, box, allow, inbound.Deps{Tickets: w.tickets, Accounts: w.accounts, Members: w.depts, Perms: rb}, nil)

	w.it = uuid.Must(uuid.NewV7())
	if _, err := db.ExecContext(ctx, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT')`, w.it); err != nil {
		t.Fatal(err)
	}
	w.ann = w.user("ann", "ann@example.com", rbac.RoleRequester)
	w.tech = w.user("tess", "tess@acme.example", rbac.RoleTechnician)
	w.imap = newIMAP(t, false)
	return w
}

func (w *world) user(name, email, role string) uuid.UUID {
	w.t.Helper()
	u, _, err := w.accounts.Invite(ctx, w.admin, accounts.InviteInput{Username: name, DisplayName: name, Email: email})
	if err != nil {
		w.t.Fatal(err)
	}
	if role != "" {
		if _, err := w.depts.AddMember(ctx, w.admin, w.it, name, w.roles[role]); err != nil {
			w.t.Fatal(err)
		}
	}
	return u.ID
}

func ptr[T any](v T) *T { return &v }

func (w *world) save(mod func(*inbound.Input)) {
	w.t.Helper()
	in := inbound.Input{
		Address: "it@acme.example", Host: "127.0.0.1", Port: w.imap.port, Security: inbound.SecurityTLS,
		Username: "it@acme.example", Password: ptr("secret"), Active: true, RequireAuth: true,
	}
	if mod != nil {
		mod(&in)
	}
	if _, err := w.svc.Save(ctx, w.admin, w.it, in); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) poll() {
	w.t.Helper()
	if err := w.svc.PollDepartment(ctx, w.it); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) recent() []inbound.Processed {
	w.t.Helper()
	r, err := w.svc.Recent(ctx, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) caller(user uuid.UUID) tickets.Caller {
	w.t.Helper()
	p, err := rbac.NewStore(w.db).PermissionsFor(ctx, user, w.it)
	if err != nil {
		w.t.Fatal(err)
	}
	return tickets.Caller{UserID: user, DepartmentID: w.it, Perms: p}
}

var seq int

func mailFrom(from, subject, body string, extra ...string) string {
	seq++
	h := fmt.Sprintf("From: %s\nTo: it@acme.example\nSubject: %s\nMessage-ID: <m%d-%d@example.com>\n", from, subject, seq, time.Now().UnixNano())
	h += "Authentication-Results: mx.acme.example; dmarc=pass header.from=" + after(from, "@") + "\n"
	for _, e := range extra {
		h += e + "\n"
	}
	return h + "Content-Type: text/plain; charset=utf-8\n\n" + body + "\n"
}

func after(s, sep string) string {
	_, a, _ := strings.Cut(s, sep)
	return strings.TrimSuffix(a, ">")
}

func TestEmailToTicket(t *testing.T) {
	w := newWorld(t)
	w.imap.deliver(t, mailFrom("ann@example.com", "Old mail", "before Linnet"))
	w.save(nil)

	// The first poll only notes where the mailbox is: old mail stays put.
	w.poll()
	if got := w.recent(); len(got) != 0 {
		t.Fatalf("first poll processed %+v", got)
	}

	w.imap.deliver(t, mailFrom(`"Ann" <ann@example.com>`, "Printer jammed", "The printer on floor 2 is jammed.\n\n-- \nAnn"))
	w.poll()
	got := w.recent()
	if len(got) != 1 || got[0].Outcome != inbound.OutcomeCreated || got[0].TicketKey != "IT-1" {
		t.Fatalf("recent %+v", got)
	}
	tk, err := w.tickets.Get(ctx, w.caller(w.ann), 1)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Title != "Printer jammed" || tk.DescriptionMD != "The printer on floor 2 is jammed." || tk.Requester.ID != w.ann {
		t.Errorf("ticket %q %q requester %v", tk.Title, tk.DescriptionMD, tk.Requester.ID)
	}
	if s := w.imap.seen(t); len(s) != 2 || s[0] || !s[1] {
		t.Errorf("seen %v: only handled mail is marked read", s)
	}

	// A reply, threaded by In-Reply-To, quoting the notification.
	reply := mailFrom("ann@example.com", "Re: [IT-1] Printer jammed", "It's working now.\n\nOn Mon, IT wrote:\n> old",
		"In-Reply-To: <ticket-"+tk.ID.String()+"@acme.example>")
	w.imap.deliver(t, reply)
	// The same message again (a second copy): handled once.
	w.imap.deliver(t, reply)
	w.poll()
	msgs, err := w.tickets.Messages(ctx, w.caller(w.ann), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].BodyMD != "It's working now." || msgs[0].Visibility != tickets.Public || msgs[0].Author.ID != w.ann {
		t.Fatalf("messages %+v", msgs)
	}
	if r := w.recent(); len(r) != 2 || r[0].Outcome != inbound.OutcomeReplied || r[0].TicketKey != "IT-1" {
		t.Errorf("recent %+v", r)
	}
	if s := w.imap.seen(t); len(s) != 4 || !s[2] || !s[3] {
		t.Errorf("seen %v: the duplicate is marked read too", s)
	}
}

func TestEmailSubjectThreadingAndPermissions(t *testing.T) {
	w := newWorld(t)
	w.save(nil)
	w.poll()
	w.imap.deliver(t, mailFrom("ann@example.com", "VPN down", "help"))
	w.poll()

	// Another requester using Ann's ticket number gets a ticket of their own.
	bob := w.user("bob", "bob@example.com", rbac.RoleRequester)
	w.imap.deliver(t, mailFrom("bob@example.com", "Re: [IT-1] VPN down", "me too"))
	// A technician replies by email: a public reply on the ticket.
	w.imap.deliver(t, mailFrom("tess@acme.example", "RE: [it-1] VPN down", "Restarted the concentrator."))
	w.poll()

	r := w.recent()
	if len(r) != 3 || r[1].Outcome != inbound.OutcomeCreated || r[1].TicketKey != "IT-2" || r[0].Outcome != inbound.OutcomeReplied || r[0].TicketKey != "IT-1" {
		t.Fatalf("recent %+v", r)
	}
	t2, err := w.tickets.Get(ctx, w.caller(bob), 2)
	if err != nil || t2.Title != "VPN down" || t2.Requester.ID != bob {
		t.Fatalf("IT-2 %+v %v", t2, err)
	}
	if strings.Contains(t2.DescriptionMD, "IT-1") {
		t.Errorf("bob's ticket mentions IT-1: %q", t2.DescriptionMD)
	}
	msgs, _ := w.tickets.Messages(ctx, w.caller(w.tech), 1)
	if len(msgs) != 1 || msgs[0].Author.ID != w.tech || msgs[0].Visibility != tickets.Public {
		t.Fatalf("IT-1 messages %+v", msgs)
	}
}

func TestEmailToClosedTicketFollowsUp(t *testing.T) {
	w := newWorld(t)
	w.save(nil)
	w.poll()
	w.imap.deliver(t, mailFrom("ann@example.com", "Laptop", "slow"))
	w.poll()
	tc := w.caller(w.tech)
	for _, st := range []tickets.Status{tickets.StatusResolved, tickets.StatusClosed} {
		if _, _, err := w.tickets.AddMessage(ctx, tc, 1, tickets.MessageInput{Body: "done", Visibility: tickets.Public, SetStatus: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	w.imap.deliver(t, mailFrom("ann@example.com", "Re: [IT-1] Laptop", "still slow"))
	w.poll()
	t2, err := w.tickets.Get(ctx, w.caller(w.ann), 2)
	if err != nil {
		t.Fatal(err)
	}
	if t2.Title != "Laptop" || !strings.HasPrefix(t2.DescriptionMD, "Follow-up to IT-1, which is closed.") {
		t.Errorf("follow-up %q %q", t2.Title, t2.DescriptionMD)
	}
}

func TestEmailIgnoredAndRejected(t *testing.T) {
	w := newWorld(t)
	w.save(nil)
	w.poll()
	for _, raw := range []string{
		mailFrom("stranger@example.org", "Hello", "who am I"),
		mailFrom("ann@example.com", "Out of office", "away", "Auto-Submitted: auto-replied"),
		mailFrom("it@acme.example", "[IT-1] loop", "from ourselves"),
		strings.Replace(mailFrom("ann@example.com", "Spoofed", "evil"), "dmarc=pass", "dmarc=fail", 1),
		"From: a@example.com, b@example.com\nSubject: two\nMessage-ID: <two@x>\n\nbody\n",
	} {
		w.imap.deliver(t, raw)
	}
	w.poll()
	r := w.recent()
	want := []struct{ outcome, reason string }{
		{inbound.OutcomeRejected, "exactly one address"},
		{inbound.OutcomeRejected, "sender not verified"},
		{inbound.OutcomeIgnored, "Linnet's own addresses"},
		{inbound.OutcomeIgnored, "automatic mail"},
		{inbound.OutcomeIgnored, "unknown sender"},
	}
	if len(r) != len(want) {
		t.Fatalf("recent %+v", r)
	}
	for i, wt := range want {
		if r[i].Outcome != wt.outcome || !strings.Contains(r[i].Reason, wt.reason) || r[i].TicketKey != "" {
			t.Errorf("%d: %+v, want %s %q", i, r[i], wt.outcome, wt.reason)
		}
	}
	var n int
	if err := w.db.QueryRowContext(ctx, `SELECT count(*) FROM tickets`).Scan(&n); err != nil || n != 0 {
		t.Errorf("tickets %d %v", n, err)
	}
}

func TestEmailCreatesRequesterWhenAllowed(t *testing.T) {
	w := newWorld(t)
	w.save(func(in *inbound.Input) { in.CreateRequesters = true })
	w.poll()
	w.imap.deliver(t, mailFrom(`"Carol Q" <Carol.Q+it@example.org>`, "New starter", "account please"))
	w.user("carol.q-it", "", "") // the obvious username is taken
	w.poll()
	var id uuid.UUID
	var username, name string
	if err := w.db.QueryRowContext(ctx, `SELECT id, username, display_name FROM users WHERE email = 'carol.q+it@example.org'`).Scan(&id, &username, &name); err != nil {
		t.Fatal(err)
	}
	if username != "carol.q-it-2" || name != "Carol Q" {
		t.Errorf("account %q %q", username, name)
	}
	c := w.caller(id)
	if !c.Perms.Has(rbac.TicketCreate) || c.Perms.Has(rbac.TicketReadInternal) {
		t.Errorf("perms %v: want a requester", c.Perms)
	}
	if tk, err := w.tickets.Get(ctx, c, 1); err != nil || tk.Requester.ID != id {
		t.Errorf("ticket %+v %v", tk, err)
	}
}

func TestEmailAttachments(t *testing.T) {
	w := newWorld(t)
	w.save(nil)
	w.poll()
	raw := strings.Join([]string{
		"From: ann@example.com", "Subject: Screenshot", "Message-ID: <att@example.com>",
		"Authentication-Results: mx; dkim=pass header.d=example.com",
		"Content-Type: multipart/mixed; boundary=b", "", "--b", "Content-Type: text/plain", "", "See attached.",
		"--b", "Content-Type: text/plain; name=log.txt", "Content-Disposition: attachment; filename=log.txt", "", "error 42",
		"--b", "Content-Type: application/octet-stream", "Content-Disposition: attachment; filename=setup.exe", "", "MZ...",
		"--b--", "",
	}, "\n")
	w.imap.deliver(t, raw)
	w.poll()
	c := w.caller(w.ann)
	tk, err := w.tickets.Get(ctx, c, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tk.DescriptionMD, "See attached.") || !strings.Contains(tk.DescriptionMD, "setup.exe (not an allowed file type)") {
		t.Errorf("description %q", tk.DescriptionMD)
	}
	msgs, _ := w.tickets.Messages(ctx, c, 1)
	if len(msgs) != 1 || len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0].Filename != "log.txt" {
		t.Fatalf("messages %+v", msgs)
	}
}

func TestMailboxSettings(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Get(ctx, w.it); !errors.Is(err, inbound.ErrNotFound) {
		t.Fatalf("Get before setup: %v", err)
	}
	for _, tc := range []struct {
		name  string
		mod   func(*inbound.Input)
		field string
	}{
		{"no password", func(in *inbound.Input) { in.Password = nil }, "password"},
		{"bad host", func(in *inbound.Input) { in.Host = "imap.example.com/x" }, "host"},
		{"private host not allowed", func(in *inbound.Input) { in.Host = "10.1.2.3" }, "host"},
		{"plain text", func(in *inbound.Input) { in.Security = "none" }, "security"},
		{"bad address", func(in *inbound.Input) { in.Address = "it" }, "address"},
		{"folder with newline", func(in *inbound.Input) { in.Folder = "INBOX\r\nA1 DELETE INBOX" }, "folder"},
	} {
		in := inbound.Input{Address: "it@acme.example", Host: "127.0.0.1", Port: w.imap.port, Username: "u", Password: ptr("p")}
		tc.mod(&in)
		_, err := w.svc.Save(ctx, w.admin, w.it, in)
		var fe validate.FieldErrors
		if !asFieldErrors(err, &fe) || fe[tc.field] == "" {
			t.Errorf("%s: %v, want a %s error", tc.name, err, tc.field)
		}
	}

	w.save(nil)
	m, err := w.svc.Get(ctx, w.it)
	if err != nil || m.Port != w.imap.port || m.Folder != "INBOX" || m.CreateRequesters {
		t.Fatalf("Get %+v %v", m, err)
	}
	if err := w.svc.Test(ctx, w.it); err != nil {
		t.Fatalf("Test: %v", err)
	}
	// Moving the stored password to another server needs it again.
	_, err = w.svc.Save(ctx, w.admin, w.it, inbound.Input{Address: "it@acme.example", Host: "127.0.0.2", Port: w.imap.port, Username: "it@acme.example"})
	var fe validate.FieldErrors
	if !asFieldErrors(err, &fe) || fe["password"] == "" {
		t.Errorf("host change without password: %v", err)
	}
	// Other changes keep it.
	if _, err := w.svc.Save(ctx, w.admin, w.it, inbound.Input{Address: "help@acme.example", Host: "127.0.0.1", Port: w.imap.port, Username: "it@acme.example", Active: true}); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Test(ctx, w.it); err != nil {
		t.Fatalf("Test after edit: %v", err)
	}
	// Wrong password and wrong folder come back as readable errors.
	w.save(func(in *inbound.Input) { in.Password = ptr("wrong") })
	if err := w.svc.Test(ctx, w.it); err == nil || !strings.Contains(err.Error(), "sign in failed") {
		t.Errorf("wrong password: %v", err)
	}
	w.save(func(in *inbound.Input) { in.Folder = "Tickets" })
	if err := w.svc.Test(ctx, w.it); err == nil || !strings.Contains(err.Error(), `couldn't open the folder "Tickets"`) {
		t.Errorf("wrong folder: %v", err)
	}
	var audits int
	_ = w.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'mailbox.%' AND details NOT LIKE '%secret%'`).Scan(&audits)
	if audits != 4 {
		t.Errorf("audit entries without the password: %d", audits)
	}
	if err := w.svc.Delete(ctx, w.admin, w.it); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Delete(ctx, w.admin, w.it); !errors.Is(err, inbound.ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestMailboxStartTLSAndBlockedHost(t *testing.T) {
	w := newWorld(t)
	w.imap = newIMAP(t, true)
	w.save(func(in *inbound.Input) { in.Security = inbound.SecurityStartTLS })
	if err := w.svc.Test(ctx, w.it); err != nil {
		t.Fatalf("STARTTLS: %v", err)
	}

	// A name that resolves to a private address is refused when dialled.
	blocked := inbound.NewService(w.db, mustBox(t), func(context.Context) ([]netip.Prefix, error) { return nil, nil }, inbound.Deps{}, nil)
	if _, err := w.db.ExecContext(ctx, `UPDATE mailboxes SET host = 'localhost'`); err != nil {
		t.Fatal(err)
	}
	if err := blocked.Test(ctx, w.it); err == nil || !strings.Contains(err.Error(), "private network") {
		t.Errorf("localhost: %v", err)
	}
}

func mustBox(t *testing.T) *secretbox.Box {
	b, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
