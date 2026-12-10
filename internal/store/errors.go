// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"errors"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Constraint is the kind of constraint a statement violated.
type Constraint int

// Constraint kinds. NotConstraint means the error isn't a constraint
// violation (or isn't from SQLite at all).
const (
	NotConstraint Constraint = iota
	Unique                   // UNIQUE, including unique indexes and primary keys
	ForeignKey
	Check
	NotNull
	Trigger // RAISE(ABORT, ...) in a trigger, e.g. the append-only tables
)

// ConstraintOf classifies err.
func ConstraintOf(err error) Constraint {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return NotConstraint
	}
	switch se.Code() {
	case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
		return Unique
	case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		return ForeignKey
	case sqlite3.SQLITE_CONSTRAINT_CHECK:
		return Check
	case sqlite3.SQLITE_CONSTRAINT_NOTNULL:
		return NotNull
	case sqlite3.SQLITE_CONSTRAINT_TRIGGER:
		// A constraint that fails while a trigger program runs (say a
		// foreign key checked during a delete that fires a trigger) is
		// reported with the trigger code; its message says which.
		msg := se.Error()
		switch {
		case strings.Contains(msg, "FOREIGN KEY constraint failed"):
			return ForeignKey
		case strings.Contains(msg, "UNIQUE constraint failed"):
			return Unique
		case strings.Contains(msg, "CHECK constraint failed"):
			return Check
		case strings.Contains(msg, "NOT NULL constraint failed"):
			return NotNull
		}
		return Trigger
	}
	return NotConstraint
}

// UniqueTarget names what a UNIQUE violation was on, for mapping it to a
// domain error: "table.column" (comma-separated for several columns) for a
// column constraint, or the index name for an expression index such as
// users_username_lower_key. It returns "" for any other error.
func UniqueTarget(err error) string {
	if ConstraintOf(err) != Unique {
		return ""
	}
	var se *sqlite.Error
	errors.As(err, &se)
	// "UNIQUE constraint failed: users.email" or
	// "UNIQUE constraint failed: index 'users_username_lower_key'",
	// possibly followed by " (2067)".
	msg := se.Error()
	i := strings.LastIndex(msg, "constraint failed: ")
	if i < 0 {
		return ""
	}
	rest := msg[i+len("constraint failed: "):]
	if i := strings.LastIndex(rest, " ("); i >= 0 {
		rest = rest[:i]
	}
	if name, ok := strings.CutPrefix(rest, "index '"); ok {
		return strings.TrimSuffix(name, "'")
	}
	return strings.ReplaceAll(rest, ", ", ",")
}
