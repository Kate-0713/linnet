// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/notify/notifydb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Email to requesters (ADR 19): one SMTP server for the instance; each
// department turns it on and may set its own From.

// SMTP security modes.
const (
	SecuritySTARTTLS = "starttls"
	SecurityTLS      = "tls"
	SecurityNone     = "none"
)

const smtpBoxContext = "smtp"

// EmailSettings is the instance's SMTP server and default From. The
// password is never returned; HasPassword says whether one is set.
type EmailSettings struct {
	Host        string
	Port        int
	Security    string
	Username    string
	HasPassword bool
	FromName    string
	FromAddress string
}

// Configured reports whether email can be sent at all.
func (e EmailSettings) Configured() bool { return e.Host != "" && e.FromAddress != "" }

// EmailSettingsInput changes the settings (nil: unchanged). Password ""
// removes it.
type EmailSettingsInput struct {
	Host        *string
	Port        *int
	Security    *string
	Username    *string
	Password    *string
	FromName    *string
	FromAddress *string
}

func fromEmailRow(r notifydb.EmailSettingsRow) EmailSettings {
	return EmailSettings{
		Host: r.SmtpHost, Port: int(r.SmtpPort), Security: r.SmtpSecurity, Username: r.SmtpUsername,
		HasPassword: len(r.SmtpPassword) > 0, FromName: r.EmailFromName, FromAddress: r.EmailFromAddress,
	}
}

// EmailSettings returns the instance's email settings.
func (s *Service) EmailSettings(ctx context.Context) (EmailSettings, error) {
	r, err := s.q.EmailSettings(ctx)
	if err != nil {
		return EmailSettings{}, fmt.Errorf("email settings: %w", err)
	}
	return fromEmailRow(r), nil
}

// validHost: a DNS name or IP literal, no port or path.
func validHost(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, " /:\t\r\n@[]") {
		return false
	}
	for _, c := range h {
		if c < '!' || c > '~' {
			return false
		}
	}
	return true
}

// cleanHeader drops control characters, so a value can't add a header.
func cleanHeader(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s))
}

// SetEmailSettings changes the instance's email settings (system admins).
func (s *Service) SetEmailSettings(ctx context.Context, actor audit.Actor, in EmailSettingsInput) (EmailSettings, error) {
	var out EmailSettings
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.EmailSettings(ctx)
		if err != nil {
			return err
		}
		e := fromEmailRow(r)
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = strings.TrimSpace(*v)
			}
		}
		set(&e.Host, in.Host)
		set(&e.Security, in.Security)
		set(&e.Username, in.Username)
		set(&e.FromAddress, in.FromAddress)
		if in.FromName != nil {
			e.FromName = cleanHeader(*in.FromName)
		}
		if in.Port != nil {
			e.Port = *in.Port
		}
		e.Host = strings.ToLower(e.Host)
		f := validate.FieldErrors{}
		if e.Host != "" && !validHost(e.Host) {
			f.Add("host", "must be a host name or IP address, without a port")
		}
		if e.Port < 1 || e.Port > 65535 {
			f.Add("port", "must be between 1 and 65535")
		}
		if e.Security != SecuritySTARTTLS && e.Security != SecurityTLS && e.Security != SecurityNone {
			f.Add("security", "must be starttls, tls or none")
		}
		if len(e.Username) > 255 || strings.ContainsAny(e.Username, "\r\n") {
			f.Add("username", "is too long")
		}
		if e.FromName == "" || len(e.FromName) > 100 {
			f.Add("from_name", "is required (at most 100 characters)")
		}
		if e.FromAddress != "" && !validate.Email(e.FromAddress) {
			f.Add("from_address", "must be an email address")
		}
		if e.Host != "" && e.FromAddress == "" {
			f.Add("from_address", "is required to send email")
		}
		if in.Password != nil && len(*in.Password) > 1024 {
			f.Add("password", "is too long")
		}
		if err := f.Err(); err != nil {
			return err
		}
		if err := q.SetEmailSettings(ctx, notifydb.SetEmailSettingsParams{
			SmtpHost: e.Host, SmtpPort: int64(e.Port), SmtpSecurity: e.Security, SmtpUsername: e.Username,
			EmailFromName: e.FromName, EmailFromAddress: e.FromAddress,
		}); err != nil {
			return fmt.Errorf("save email settings: %w", err)
		}
		if in.Password != nil {
			var sealed []byte
			if *in.Password != "" {
				sealed = s.box.Seal([]byte(*in.Password), smtpBoxContext)
			}
			if err := q.SetSMTPPassword(ctx, sealed); err != nil {
				return err
			}
			e.HasPassword = *in.Password != ""
		}
		out = e
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "settings.email_changed", TargetType: "instance",
			Details: map[string]any{
				"host": e.Host, "port": e.Port, "security": e.Security, "username": e.Username,
				"from": e.FromAddress, "password_changed": in.Password != nil,
			},
		})
	})
	return out, err
}

// DepartmentEmail is a department's requester-email settings.
type DepartmentEmail struct {
	Enabled     bool
	FromName    string // "" for the instance's
	FromAddress string // "" for the instance's
}

// DepartmentEmailInput changes them (nil: unchanged).
type DepartmentEmailInput struct {
	Enabled     *bool
	FromName    *string
	FromAddress *string
}

// GetDepartmentEmail returns a department's email settings.
func (s *Service) GetDepartmentEmail(ctx context.Context, dept uuid.UUID) (DepartmentEmail, error) {
	r, err := s.q.DepartmentEmail(ctx, dept)
	if errors.Is(err, sql.ErrNoRows) {
		return DepartmentEmail{}, ErrNotFound
	}
	if err != nil {
		return DepartmentEmail{}, err
	}
	return DepartmentEmail{Enabled: r.EmailEnabled, FromName: r.EmailFromName, FromAddress: r.EmailFromAddress}, nil
}

// SetDepartmentEmail changes a department's email settings (department
// admins). Its From address must be one the SMTP server may send as;
// Linnet can't check that, so the test email is the check.
func (s *Service) SetDepartmentEmail(ctx context.Context, actor audit.Actor, dept uuid.UUID, in DepartmentEmailInput) (DepartmentEmail, error) {
	var out DepartmentEmail
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.DepartmentEmail(ctx, dept)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d := DepartmentEmail{Enabled: r.EmailEnabled, FromName: r.EmailFromName, FromAddress: r.EmailFromAddress}
		if in.Enabled != nil {
			d.Enabled = *in.Enabled
		}
		if in.FromName != nil {
			d.FromName = cleanHeader(*in.FromName)
		}
		if in.FromAddress != nil {
			d.FromAddress = strings.TrimSpace(*in.FromAddress)
		}
		f := validate.FieldErrors{}
		if len(d.FromName) > 100 {
			f.Add("from_name", "is too long (at most 100 characters)")
		}
		if d.FromAddress != "" && !validate.Email(d.FromAddress) {
			f.Add("from_address", "must be an email address")
		}
		if err := f.Err(); err != nil {
			return err
		}
		if err := q.SetDepartmentEmail(ctx, notifydb.SetDepartmentEmailParams{
			ID: dept, EmailEnabled: d.Enabled, EmailFromName: d.FromName, EmailFromAddress: d.FromAddress,
		}); err != nil {
			return err
		}
		out = d
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "department.email_changed", TargetType: "department", TargetID: dept,
			Details: map[string]any{"enabled": d.Enabled, "from_name": d.FromName, "from": d.FromAddress},
		})
	})
	return out, err
}

// sender works out the From for a department, or "" if email is off.
func (s *Service) sender(ctx context.Context, dept uuid.UUID) (cfg EmailSettings, d notifydb.DepartmentEmailRow, ok bool, err error) {
	d, err = s.q.DepartmentEmail(ctx, dept)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, d, false, nil
	}
	if err != nil || !d.EmailEnabled {
		return cfg, d, false, err
	}
	cfg, err = s.EmailSettings(ctx)
	if err != nil || !cfg.Configured() {
		return cfg, d, false, err
	}
	if d.EmailFromAddress != "" {
		cfg.FromAddress = d.EmailFromAddress
	}
	if d.EmailFromName != "" {
		cfg.FromName = d.EmailFromName
	} else {
		cfg.FromName = d.Name
	}
	return cfg, d, true, nil
}

func portString(p int) string { return strconv.Itoa(p) }
