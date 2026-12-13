// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/kate-0713/linnet/internal/inbound/inbounddb"
	"github.com/kate-0713/linnet/internal/notify"
)

// testTLS lets tests trust their IMAP server's certificate.
var testTLS = func() *tls.Config { return nil }

type conn struct {
	c *imapclient.Client
}

// connect dials the mailbox's server through the SSRF guard (department
// admins choose the host), always with TLS, and logs in. The whole
// conversation runs under one deadline, so a stalled server can't hold
// the poller.
func (s *Service) connect(ctx context.Context, m inbounddb.Mailbox) (*conn, error) {
	allow, err := s.allow(ctx)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(m.Host, strconv.FormatInt(m.Port, 10))
	raw, err := notify.Dialer(allow, 15*time.Second).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, friendly("connect", err)
	}
	deadline := time.Now().Add(s.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = raw.SetDeadline(deadline)

	cfg := &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	if t := testTLS(); t != nil {
		cfg.RootCAs = t.RootCAs
	}
	opts := &imapclient.Options{TLSConfig: cfg}
	var c *imapclient.Client
	switch m.Security {
	case SecurityStartTLS:
		c, err = imapclient.NewStartTLS(raw, opts)
		if err != nil {
			return nil, friendly("STARTTLS", err)
		}
	default:
		tc := tls.Client(raw, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, friendly("TLS", err)
		}
		c = imapclient.New(tc, opts)
		if err := c.WaitGreeting(); err != nil {
			_ = c.Close()
			return nil, friendly("connect", err)
		}
	}
	pw, err := s.box.Open(m.Password, boxContext(m.ID))
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("open mailbox password: %w", err)
	}
	if err := c.Login(m.Username, string(pw)).Wait(); err != nil {
		_ = c.Close()
		var ie *imap.Error
		if errors.As(err, &ie) {
			return nil, &TestError{"sign in failed: check the username and password"}
		}
		return nil, friendly("sign in", err)
	}
	return &conn{c: c}, nil
}

func (c *conn) close() {
	_ = c.c.Logout().Wait()
	_ = c.c.Close()
}

func (c *conn) selectFolder(name string) (*imap.SelectData, error) {
	d, err := c.c.Select(name, nil).Wait()
	if err != nil {
		var ie *imap.Error
		if errors.As(err, &ie) {
			return nil, &TestError{"couldn't open the folder " + strconv.Quote(name)}
		}
		return nil, friendly("open folder", err)
	}
	return d, nil
}

// newUIDs lists messages after last, oldest first. "last+1:*" always
// matches the newest message even when it isn't new, so the result is
// filtered.
func (c *conn) newUIDs(last imap.UID) ([]imap.UID, error) {
	var set imap.UIDSet
	set.AddRange(last+1, 0)
	d, err := c.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}}, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	var out []imap.UID
	for _, u := range d.AllUIDs() {
		if u > last {
			out = append(out, u)
		}
	}
	sortUIDs(out)
	return out, nil
}

func sortUIDs(u []imap.UID) {
	for i := 1; i < len(u); i++ {
		for j := i; j > 0 && u[j] < u[j-1]; j-- {
			u[j], u[j-1] = u[j-1], u[j]
		}
	}
}

// size returns a message's size without reading it.
func (c *conn) size(uid imap.UID) (int64, error) {
	bufs, err := c.c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, RFC822Size: true}).Collect()
	if err != nil {
		return 0, fmt.Errorf("fetch size: %w", err)
	}
	if len(bufs) == 0 {
		return -1, nil // gone (deleted meanwhile)
	}
	return bufs[0].RFC822Size, nil
}

// fetch reads a whole message without marking it read.
func (c *conn) fetch(uid imap.UID) ([]byte, error) {
	sec := &imap.FetchItemBodySection{Peek: true}
	bufs, err := c.c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	if len(bufs) == 0 {
		return nil, nil
	}
	return bufs[0].FindBodySection(sec), nil
}

// markSeen flags a handled message as read, so people looking at the
// mailbox see what Linnet has taken.
func (c *conn) markSeen(uid imap.UID) error {
	return c.c.Store(imap.UIDSetNum(uid), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close()
}
