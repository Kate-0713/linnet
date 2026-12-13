// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package settings holds instance-wide settings managed in the admin UI.
package settings

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/settings/settingsdb"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/validate"
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	settingsdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service reads and changes settings.
type Service struct {
	db DB
	q  *settingsdb.Queries
}

// NewService returns a Service.
func NewService(db DB) *Service { return &Service{db: db, q: settingsdb.New(db)} }

// Settings are the current instance settings.
type Settings struct {
	Timezone  string
	UpdatedAt time.Time
}

// Get returns the settings.
func (s *Service) Get(ctx context.Context) (Settings, error) {
	r, err := s.q.GetSettings(ctx)
	if err != nil {
		return Settings{}, fmt.Errorf("load settings: %w", err)
	}
	return Settings{Timezone: r.Timezone, UpdatedAt: r.UpdatedAt}, nil
}

// Location returns the instance timezone. It falls back to UTC if the
// stored name can't be loaded, so a bad value can't break search.
func (s *Service) Location(ctx context.Context) (*time.Location, error) {
	st, err := s.Get(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(st.Timezone)
	if err != nil {
		return time.UTC, nil //nolint:nilerr // validated on write; UTC is the safe fallback
	}
	return loc, nil
}

// ValidTimezone reports whether name is a loadable IANA timezone.
// "Local" is refused: it would mean the server's zone, which isn't a
// setting anyone chose.
func ValidTimezone(name string) bool {
	if name == "" || strings.EqualFold(name, "local") {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// SetTimezone changes the instance timezone (system admins).
func (s *Service) SetTimezone(ctx context.Context, actor audit.Actor, name string) (Settings, error) {
	name = strings.TrimSpace(name)
	if !ValidTimezone(name) {
		return Settings{}, validate.FieldErrors{"timezone": "must be an IANA timezone such as Europe/London"}
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetSettings(ctx)
		if err != nil {
			return fmt.Errorf("load settings: %w", err)
		}
		if cur.Timezone == name {
			return nil
		}
		if err := q.SetTimezone(ctx, name); err != nil {
			return fmt.Errorf("set timezone: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "settings.updated", TargetType: "settings",
			Details: map[string]any{"timezone": map[string]string{"before": cur.Timezone, "after": name}},
		})
	})
	if err != nil {
		return Settings{}, err
	}
	return s.Get(ctx)
}

// MaxPrivateDestinations bounds the allowlist.
const MaxPrivateDestinations = 50

// PrivateDestinations are the private networks outgoing webhooks may
// reach (ADR 17). Everything special-purpose is refused unless listed.
func (s *Service) PrivateDestinations(ctx context.Context) ([]netip.Prefix, error) {
	raw, err := s.q.PrivateDestinations(ctx)
	if err != nil {
		return nil, fmt.Errorf("load private destinations: %w", err)
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, x := range raw {
		p, err := ParseDestination(x)
		if err != nil {
			continue // validated on write
		}
		out = append(out, p)
	}
	return out, nil
}

// ParseDestination reads a CIDR, or a single address (as a /32 or /128).
func ParseDestination(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an address or CIDR range", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// SetPrivateDestinations replaces the allowlist (system admins).
func (s *Service) SetPrivateDestinations(ctx context.Context, actor audit.Actor, in []string) ([]netip.Prefix, error) {
	if len(in) > MaxPrivateDestinations {
		return nil, validate.FieldErrors{"private_destinations": fmt.Sprintf("at most %d", MaxPrivateDestinations)}
	}
	list := store.StringList{}
	var out []netip.Prefix
	for _, x := range in {
		p, err := ParseDestination(x)
		if err != nil {
			return nil, validate.FieldErrors{"private_destinations": err.Error()}
		}
		if p.Bits() < 8 && p.Addr().Is4() || p.Bits() < 16 && p.Addr().Is6() {
			return nil, validate.FieldErrors{"private_destinations": fmt.Sprintf("%s is too wide", p)}
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
			list = append(list, p.String())
		}
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).SetPrivateDestinations(ctx, list); err != nil {
			return fmt.Errorf("save private destinations: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "settings.private_destinations_changed", TargetType: "instance",
			Details: map[string]any{"private_destinations": list},
		})
	})
	return out, err
}

// Metrics (ADR 27): /metrics answers only a bearer token made here. With
// none, it's off.

// MetricsEnabled reports whether a scrape token exists.
func (s *Service) MetricsEnabled(ctx context.Context) (bool, error) {
	h, err := s.q.MetricsTokenHash(ctx)
	return len(h) == sha256.Size, err
}

// CheckMetricsToken reports whether tok is the scrape token.
func (s *Service) CheckMetricsToken(ctx context.Context, tok string) (bool, error) {
	h, err := s.q.MetricsTokenHash(ctx)
	if err != nil || len(h) != sha256.Size || !strings.HasPrefix(tok, "lnm_") {
		return false, err
	}
	got := sha256.Sum256([]byte(tok))
	return subtle.ConstantTimeCompare(got[:], h) == 1, nil
}

// RotateMetricsToken turns metrics on with a new token, replacing any old
// one at once. The token is returned this once.
func (s *Service) RotateMetricsToken(ctx context.Context, actor audit.Actor) (string, error) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := "lnm_" + base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(tok))
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).SetMetricsTokenHash(ctx, h[:]); err != nil {
			return fmt.Errorf("save metrics token: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "settings.metrics_token_rotated", TargetType: "instance"})
	})
	if err != nil {
		return "", err
	}
	return tok, nil
}

// DisableMetrics forgets the scrape token.
func (s *Service) DisableMetrics(ctx context.Context, actor audit.Actor) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).SetMetricsTokenHash(ctx, nil); err != nil {
			return fmt.Errorf("disable metrics: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "settings.metrics_disabled", TargetType: "instance"})
	})
}

// MetricsCheck is metrics.Handler's Check: whether tok is the scrape
// token, and whether metrics are on.
func (s *Service) MetricsCheck(ctx context.Context, tok string) (ok, enabled bool, err error) {
	enabled, err = s.MetricsEnabled(ctx)
	if err != nil || !enabled {
		return false, false, err
	}
	ok, err = s.CheckMetricsToken(ctx, tok)
	return ok, true, err
}

// ReleaseCheck reports whether Linnet checks for new releases (ADR 28).
func (s *Service) ReleaseCheck(ctx context.Context) (bool, error) {
	return s.q.ReleaseCheck(ctx)
}

// SetReleaseCheck turns the daily release check on or off.
func (s *Service) SetReleaseCheck(ctx context.Context, actor audit.Actor, on bool) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.q.WithTx(tx).SetReleaseCheck(ctx, on); err != nil {
			return fmt.Errorf("save release check: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "settings.release_check_changed", TargetType: "instance", Details: map[string]any{"enabled": on}})
	})
}

// RecordUpdate audits an admin starting an in-app update (ADR 29).
func (s *Service) RecordUpdate(ctx context.Context, actor audit.Actor, from, to string) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "system.update_started", TargetType: "instance", Details: map[string]any{"from": from, "to": to}})
	})
}
