// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package settings holds instance-wide settings managed in the admin UI.
package settings

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/settings/settingsdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	settingsdb.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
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
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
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
