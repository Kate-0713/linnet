// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package outbox

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestValidType(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		typ  string
		want bool
	}{
		{"ticket.created", true},
		{"ticket.message_added", true},
		{"sla.breached", true},
		{"change.awaiting_approval", true},
		{"kb.article.published", true},
		{"ticket", false},
		{"ticket.", false},
		{".created", false},
		{"ticket..created", false},
		{"Ticket.created", false},
		{"ticket.created-now", false},
		{"ticket created", false},
		{"", false},
	} {
		if got := ValidType(tc.typ); got != tc.want {
			t.Errorf("ValidType(%q) = %v, want %v", tc.typ, got, tc.want)
		}
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		attempts int64
		jitter   float64
		want     time.Duration
	}{
		{1, 0, 30 * time.Second},
		{2, 0, time.Minute},
		{3, 0, 2 * time.Minute},
		{7, 0, 32 * time.Minute},
		{8, 0, time.Hour}, // 64m, capped
		{100, 0, time.Hour},
		{0, 0, 30 * time.Second}, // treated as the first
		{1, -1, 24 * time.Second},
		{1, 0.5, 33 * time.Second},
		{100, -1, 48 * time.Minute},
	} {
		d := &Dispatcher{cfg: Config{Jitter: func() float64 { return tc.jitter }}.withDefaults()}
		if got := d.backoff(tc.attempts); got != tc.want {
			t.Errorf("backoff(%d, jitter %v) = %v, want %v", tc.attempts, tc.jitter, got, tc.want)
		}
	}
}

func TestErrText(t *testing.T) {
	t.Parallel()
	if got := errText(errors.New("short")); got != "short" {
		t.Errorf("got %q", got)
	}
	long := errText(errors.New(strings.Repeat("é", 1500)))
	if n := len([]rune(long)); n != 1000 || !strings.HasSuffix(long, "...") {
		t.Errorf("truncated to %d runes: …%q", n, long[len(long)-10:])
	}
}

func TestPermanent(t *testing.T) {
	t.Parallel()
	base := errors.New("404")
	p := Permanent(fmt.Errorf("deliver: %w", base))
	if !IsPermanent(p) || !errors.Is(p, base) {
		t.Errorf("Permanent lost something: %v", p)
	}
	if !IsPermanent(fmt.Errorf("wrapped: %w", p)) {
		t.Error("wrapping a permanent error hides it")
	}
	if IsPermanent(base) || Permanent(nil) != nil {
		t.Error("plain errors and nil must not be permanent")
	}
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()
	c := Config{AttemptTimeout: 5 * time.Minute}.withDefaults()
	if c.Lease <= c.AttemptTimeout {
		t.Errorf("lease %v doesn't outlast an attempt (%v)", c.Lease, c.AttemptTimeout)
	}
	if c.MaxAge != 24*time.Hour || c.Workers != 4 || c.Retention != 30*24*time.Hour {
		t.Errorf("defaults = %+v", c)
	}
}
