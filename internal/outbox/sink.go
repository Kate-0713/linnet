// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package outbox

import (
	"context"
	"errors"
	"regexp"
)

// Route is one target that wants an event.
type Route struct {
	// Target identifies the target within its sink, e.g. a webhook's ID.
	// At most 200 characters.
	Target string
	// Internal targets may receive internal events. Requester-facing
	// targets (email to requesters, a client's channel) must say false.
	Internal bool
}

// Sink delivers events of one kind. Its methods may be called
// concurrently.
type Sink interface {
	// Kind names the sink: lower case letters and underscores, e.g.
	// "webhook". It's stored with each delivery, so it must not change.
	Kind() string
	// Routes lists the targets that want e: matching department and event
	// type. It reads configuration only (no network I/O): it runs while
	// events are being fanned out. Visibility is the Dispatcher's job;
	// return every matching target with its Internal flag.
	Routes(ctx context.Context, e Event) ([]Route, error)
	// Lookup returns the target's current route, or ErrGone if it has
	// been removed or disabled. It's called before every attempt, so a
	// target that stops being internal stops receiving internal events.
	Lookup(ctx context.Context, target string) (Route, error)
	// Deliver sends e. Wrap an error with Permanent when retrying can't
	// help (a 4xx response, say); any other error is retried.
	Deliver(ctx context.Context, target string, e Event) error
}

// ErrGone means a target no longer exists or is disabled.
var ErrGone = errors.New("outbox: target gone")

type permanentError struct{ err error }

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

// Permanent marks err as not worth retrying. Permanent(nil) is nil.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err was marked with Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

var kindRE = regexp.MustCompile(`^[a-z][a-z_]*$`)

const maxTargetLen = 200
