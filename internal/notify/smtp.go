// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"github.com/kate-0713/linnet/internal/outbox"
)

// SMTP time limits: the connection, and the whole conversation.
const (
	smtpDialTimeout = 10 * time.Second
	smtpTimeout     = 60 * time.Second
)

// sendMail delivers one message to one recipient. The SMTP server is
// chosen by a system admin, who is trusted with the network, so it isn't
// subject to the webhook address guard (ADR 19).
func (s *Service) sendMail(ctx context.Context, cfg EmailSettings, password []byte, to string, msg []byte) error {
	addr := net.JoinHostPort(cfg.Host, portString(cfg.Port))
	tlsCfg := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	if t := testRoots(); t != nil {
		tlsCfg.RootCAs = t.RootCAs
	}
	d := &net.Dialer{Timeout: smtpDialTimeout}
	var conn net.Conn
	var err error
	if cfg.Security == SecurityTLS {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	deadline := time.Now().Add(smtpTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return smtpErr("greeting", err)
	}
	defer c.Close()
	if err := c.Hello(s.heloName()); err != nil {
		return smtpErr("EHLO", err)
	}
	if cfg.Security == SecuritySTARTTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return outbox.Permanent(errors.New("the server doesn't offer STARTTLS; choose TLS or none"))
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return outbox.Permanent(fmt.Errorf("STARTTLS: %w", err))
		}
	}
	if cfg.Username != "" {
		ok, mechs := c.Extension("AUTH")
		if !ok {
			return outbox.Permanent(errors.New("the server doesn't offer authentication; clear the user name"))
		}
		if err := c.Auth(chooseAuth(mechs, cfg, password)); err != nil {
			return smtpErr("authentication", err)
		}
	}
	if err := c.Mail(cfg.FromAddress); err != nil {
		return smtpErr("MAIL FROM", err)
	}
	if err := c.Rcpt(to); err != nil {
		return smtpErr("RCPT TO", err)
	}
	w, err := c.Data()
	if err != nil {
		return smtpErr("DATA", err)
	}
	if _, err := w.Write(msg); err != nil {
		return smtpErr("DATA", err)
	}
	if err := w.Close(); err != nil {
		return smtpErr("DATA", err)
	}
	_ = c.Quit()
	return nil
}

func (s *Service) heloName() string {
	if s.base != nil && s.base.Hostname() != "" {
		return s.base.Hostname()
	}
	return "localhost"
}

// smtpErr: 5xx replies are permanent, 4xx and network errors retry.
func smtpErr(step string, err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code >= 500 {
		return outbox.Permanent(fmt.Errorf("%s: %d %s", step, te.Code, short([]byte(te.Msg))))
	}
	if errors.As(err, &te) {
		return fmt.Errorf("%s: %d %s", step, te.Code, short([]byte(te.Msg)))
	}
	if strings.Contains(err.Error(), "unencrypted connection") {
		return outbox.Permanent(fmt.Errorf("%s: won't send the password without TLS", step))
	}
	return fmt.Errorf("%s: %w", step, err)
}

// chooseAuth prefers PLAIN, then LOGIN (Microsoft 365 offers only LOGIN).
// Both refuse to send the password over an unencrypted connection, except
// to localhost.
func chooseAuth(mechs string, cfg EmailSettings, password []byte) smtp.Auth {
	list := strings.Fields(strings.ToUpper(mechs))
	if !slices.Contains(list, "PLAIN") && slices.Contains(list, "LOGIN") {
		return loginAuth{user: cfg.Username, pass: string(password), host: cfg.Host}
	}
	return smtp.PlainAuth("", cfg.Username, string(password), cfg.Host)
}

type loginAuth struct{ user, pass, host string }

func (a loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	local := server.Name == "localhost" || server.Name == "127.0.0.1" || server.Name == "::1"
	if !server.TLS && !local {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (a loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(from))) {
	case "username:":
		return []byte(a.user), nil
	case "password:":
		return []byte(a.pass), nil
	default:
		return nil, fmt.Errorf("unexpected LOGIN challenge %q", from)
	}
}
