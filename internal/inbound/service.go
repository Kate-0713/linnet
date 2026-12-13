// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/inbound/inbounddb"
	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// ErrNotFound means the department has no mailbox.
var ErrNotFound = errors.New("inbound: no mailbox")

// DB is what the service needs: queries plus transactions.
type DB interface {
	inbounddb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Tickets is the part of the tickets service mail uses.
type Tickets interface {
	Create(ctx context.Context, c tickets.Caller, in tickets.CreateInput) (tickets.Ticket, error)
	AddMessage(ctx context.Context, c tickets.Caller, number int64, in tickets.MessageInput) (tickets.Message, tickets.Ticket, error)
	StoreUpload(name string, r io.Reader) (tickets.Upload, error)
	DiscardUploads(ups []tickets.Upload)
}

// Accounts creates requester accounts for unknown senders.
type Accounts interface {
	Invite(ctx context.Context, actor audit.Actor, in accounts.InviteInput) (accounts.User, accounts.Link, error)
}

// Members adds a sender to the department.
type Members interface {
	AddMember(ctx context.Context, actor audit.Actor, dept uuid.UUID, username string, roleID uuid.UUID) (departments.Member, error)
}

// Perms resolves what a sender may do.
type Perms interface {
	PermissionsFor(ctx context.Context, userID, departmentID uuid.UUID) (rbac.Set, error)
}

// Deps are the services mail acts through: everything a sender does goes
// through the same permission checks as the API.
type Deps struct {
	Tickets  Tickets
	Accounts Accounts
	Members  Members
	Perms    Perms
}

// Service manages mailboxes and reads them.
type Service struct {
	db    DB
	q     *inbounddb.Queries
	box   *secretbox.Box
	allow notify.AllowList
	deps  Deps
	now   func() time.Time
	// timeout bounds one IMAP conversation.
	timeout time.Duration
}

// NewService returns a Service. allow gives the private networks a
// mailbox host may be on; now may be nil for the real clock.
func NewService(db DB, box *secretbox.Box, allow notify.AllowList, deps Deps, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: inbounddb.New(db), box: box, allow: allow, deps: deps, now: now, timeout: 2 * time.Minute}
}

// Security is how the connection is protected. There's no plain-text
// option: the password would cross the network in the clear.
const (
	SecurityTLS      = "tls"
	SecurityStartTLS = "starttls"
)

// Mailbox is a department's incoming mail settings. The password is never
// returned.
type Mailbox struct {
	Address          string
	Host             string
	Port             int
	Security         string
	Username         string
	Folder           string
	Active           bool
	CreateRequesters bool
	RequireAuth      bool
	AuthservID       string
	LastPolledAt     *time.Time
	LastError        string
}

// Input is the settings to save. Password is required when the mailbox
// is first set up and whenever the host, port or username changes, so a
// stored password is never sent anywhere it wasn't entered for.
type Input struct {
	Address          string
	Host             string
	Port             int
	Security         string
	Username         string
	Password         *string
	Folder           string
	Active           bool
	CreateRequesters bool
	RequireAuth      bool
	AuthservID       string
}

func toMailbox(r inbounddb.Mailbox) Mailbox {
	return Mailbox{
		Address: r.Address, Host: r.Host, Port: int(r.Port), Security: r.Security, Username: r.Username,
		Folder: r.Folder, Active: r.Active, CreateRequesters: r.CreateRequesters, RequireAuth: r.RequireAuth,
		AuthservID: r.AuthservID, LastPolledAt: r.LastPolledAt, LastError: r.LastError,
	}
}

func boxContext(id uuid.UUID) string { return "mailbox:" + id.String() }

// Get returns the department's mailbox.
func (s *Service) Get(ctx context.Context, dept uuid.UUID) (Mailbox, error) {
	r, err := s.q.GetMailbox(ctx, dept)
	if errors.Is(err, sql.ErrNoRows) {
		return Mailbox{}, ErrNotFound
	}
	if err != nil {
		return Mailbox{}, err
	}
	return toMailbox(r), nil
}

func (s *Service) check(ctx context.Context, in *Input) error {
	f := validate.FieldErrors{}
	in.Address = strings.ToLower(strings.TrimSpace(in.Address))
	if !validate.Email(in.Address) {
		f.Add("address", "must be the email address people write to")
	}
	in.Host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Host), "."))
	allow, err := s.allow(ctx)
	if err != nil {
		return err
	}
	switch {
	case !validHost(in.Host):
		f.Add("host", "must be a host name or IP address")
	case !notify.LiteralAllowed(in.Host, allow):
		f.Add("host", "is on a private network: allow it in Settings, Private destinations")
	}
	if in.Port == 0 {
		in.Port = 993
		if in.Security == SecurityStartTLS {
			in.Port = 143
		}
	}
	if in.Port < 1 || in.Port > 65535 {
		f.Add("port", "must be between 1 and 65535")
	}
	if in.Security == "" {
		in.Security = SecurityTLS
	}
	if in.Security != SecurityTLS && in.Security != SecurityStartTLS {
		f.Add("security", "must be tls or starttls")
	}
	in.Username = strings.TrimSpace(in.Username)
	if !validate.NonBlank(in.Username, 255) {
		f.Add("username", "is required")
	}
	if in.Password != nil && (*in.Password == "" || len(*in.Password) > 1000) {
		f.Add("password", "is required (at most 1000 characters)")
	}
	in.Folder = strings.TrimSpace(in.Folder)
	if in.Folder == "" {
		in.Folder = "INBOX"
	}
	if len(in.Folder) > 255 || strings.ContainsAny(in.Folder, "\r\n\x00") {
		f.Add("folder", "must be a mailbox folder name")
	}
	in.AuthservID = strings.TrimSpace(in.AuthservID)
	if len(in.AuthservID) > 253 || strings.ContainsAny(in.AuthservID, " ;()\r\n") {
		f.Add("authserv_id", "must be a mail server name, as in its Authentication-Results headers")
	}
	return f.Err()
}

func validHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// Save creates or changes the department's mailbox.
func (s *Service) Save(ctx context.Context, actor audit.Actor, dept uuid.UUID, in Input) (Mailbox, error) {
	if err := s.check(ctx, &in); err != nil {
		return Mailbox{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetMailbox(ctx, dept)
		created := errors.Is(err, sql.ErrNoRows)
		if err != nil && !created {
			return err
		}
		moved := created || cur.Host != in.Host || int(cur.Port) != in.Port || cur.Username != in.Username
		if moved && in.Password == nil {
			return validate.FieldErrors{"password": "is required when the server or username changes"}
		}
		id := cur.ID
		if created {
			id = uuid.Must(uuid.NewV7())
			err = q.InsertMailbox(ctx, inbounddb.InsertMailboxParams{
				ID: id, DepartmentID: dept, Address: in.Address, Host: in.Host, Port: int64(in.Port),
				Security: in.Security, Username: in.Username, Password: s.box.Seal([]byte(*in.Password), boxContext(id)),
				Folder: in.Folder, Active: in.Active, CreateRequesters: in.CreateRequesters,
				RequireAuth: in.RequireAuth, AuthservID: in.AuthservID,
			})
		} else {
			err = q.UpdateMailbox(ctx, inbounddb.UpdateMailboxParams{
				DepartmentID: dept, Address: in.Address, Host: in.Host, Port: int64(in.Port),
				Security: in.Security, Username: in.Username, Folder: in.Folder, Active: in.Active,
				CreateRequesters: in.CreateRequesters, RequireAuth: in.RequireAuth, AuthservID: in.AuthservID,
			})
			if err == nil && in.Password != nil {
				err = q.SetMailboxPassword(ctx, inbounddb.SetMailboxPasswordParams{
					DepartmentID: dept, Password: s.box.Seal([]byte(*in.Password), boxContext(id)),
				})
			}
		}
		if err != nil {
			return fmt.Errorf("save mailbox: %w", err)
		}
		action := "mailbox.updated"
		if created {
			action = "mailbox.created"
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: action, TargetType: "department", TargetID: dept,
			Details: map[string]any{
				"address": in.Address, "host": in.Host, "port": in.Port, "security": in.Security,
				"username": in.Username, "folder": in.Folder, "active": in.Active,
				"create_requesters": in.CreateRequesters, "require_auth": in.RequireAuth,
				"authserv_id": in.AuthservID, "password_changed": in.Password != nil,
			},
		})
	})
	if err != nil {
		return Mailbox{}, err
	}
	return s.Get(ctx, dept)
}

// Delete removes the department's mailbox and its log.
func (s *Service) Delete(ctx context.Context, actor audit.Actor, dept uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).DeleteMailbox(ctx, dept)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "mailbox.deleted", TargetType: "department", TargetID: dept})
	})
}

// Processed is one message read, for the settings page.
type Processed struct {
	ID         uuid.UUID
	From       string
	Subject    string
	Outcome    string // created, replied, ignored, rejected
	Reason     string
	TicketKey  string // "" when no ticket
	ReceivedAt time.Time
}

// Recent lists the last 50 messages read for the department.
func (s *Service) Recent(ctx context.Context, dept uuid.UUID) ([]Processed, error) {
	rows, err := s.q.RecentMessages(ctx, dept)
	if err != nil {
		return nil, err
	}
	out := make([]Processed, len(rows))
	for i, r := range rows {
		out[i] = Processed{ID: r.ID, From: r.FromAddress, Subject: r.Subject, Outcome: r.Outcome, Reason: r.Reason, ReceivedAt: r.ReceivedAt}
		if r.TicketNumber != nil {
			out[i].TicketKey = r.TicketPrefix + "-" + strconv.FormatInt(*r.TicketNumber, 10)
		}
	}
	return out, nil
}

// Test connects, logs in and opens the folder, without reading anything.
// Errors are for showing to the department admin who set the mailbox up.
func (s *Service) Test(ctx context.Context, dept uuid.UUID) error {
	r, err := s.q.GetMailbox(ctx, dept)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := s.connect(ctx, r)
	if err != nil {
		return err
	}
	defer c.close()
	_, err = c.selectFolder(r.Folder)
	return err
}

// TestError is a connection problem worth showing to an admin.
type TestError struct{ Msg string }

func (e *TestError) Error() string { return e.Msg }

// friendly turns connection errors into something an admin can act on,
// without echoing server responses that could carry anything.
func friendly(stage string, err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, notify.ErrBlocked):
		return &TestError{"the mail server's address is on a private network: allow it in Settings, Private destinations"}
	case errors.As(err, &ne) && ne.Timeout():
		return &TestError{stage + ": timed out"}
	case errors.Is(err, context.DeadlineExceeded):
		return &TestError{stage + ": timed out"}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return &TestError{"couldn't find the mail server: check the host name"}
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return &TestError{stage + ": " + msg}
}
