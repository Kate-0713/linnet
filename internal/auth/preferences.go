// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/auth/authdb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Preferences are a user's appearance settings. They are personal and
// harmless, so changing them isn't audited.
type Preferences struct {
	Theme string // "standard" or "rosepine"
	Mode  string // "system", "light" or "dark"
}

// Default appearance: Standard, following the system.
const (
	DefaultTheme = "standard"
	DefaultMode  = "system"
)

func prefsFrom(theme, mode *string) Preferences {
	p := Preferences{Theme: DefaultTheme, Mode: DefaultMode}
	if theme != nil {
		p.Theme = *theme
	}
	if mode != nil {
		p.Mode = *mode
	}
	return p
}

// PreferencesPatch changes some settings; nil fields stay as they are.
type PreferencesPatch struct {
	Theme *string
	Mode  *string
}

// SetPreferences saves a user's own appearance settings and returns them.
func (s *Service) SetPreferences(ctx context.Context, userID uuid.UUID, cur Preferences, p PreferencesPatch) (Preferences, error) {
	f := validate.FieldErrors{}
	if p.Theme != nil {
		if *p.Theme != "standard" && *p.Theme != "rosepine" {
			f.Add("theme", "must be standard or rosepine")
		}
		cur.Theme = *p.Theme
	}
	if p.Mode != nil {
		if *p.Mode != "system" && *p.Mode != "light" && *p.Mode != "dark" {
			f.Add("mode", "must be system, light or dark")
		}
		cur.Mode = *p.Mode
	}
	if err := f.Err(); err != nil {
		return Preferences{}, err
	}
	if err := s.q.SetPreferences(ctx, authdb.SetPreferencesParams{ID: userID, UiTheme: &cur.Theme, UiMode: &cur.Mode}); err != nil {
		return Preferences{}, fmt.Errorf("save preferences: %w", err)
	}
	return cur, nil
}
