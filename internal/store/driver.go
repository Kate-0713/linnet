// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"modernc.org/sqlite"
)

// DriverName is the database/sql driver this package registers: the pure-Go
// SQLite driver, wrapped so that time.Time round-trips through the fixed
// timestamp format below.
const DriverName = "linnet-sqlite"

// TimeLayout is how timestamps are stored: UTC, RFC 3339, always six
// fractional digits. Fixed width, so text order is time order.
const TimeLayout = "2006-01-02T15:04:05.000000Z"

// IsTimeColumn reports whether a result column holds a timestamp, by name.
// Timestamp columns, and any alias a query gives a timestamp expression,
// end in _at or _until; sqlc's overrides use the same rule, so the Go field
// is a time.Time exactly when the driver delivers one.
func IsTimeColumn(name string) bool {
	return strings.HasSuffix(name, "_at") || strings.HasSuffix(name, "_until")
}

// FormatTime renders t as stored. It rounds to the microsecond, as
// PostgreSQL did, so values compare equal after a round trip.
func FormatTime(t time.Time) string {
	return t.UTC().Round(time.Microsecond).Format(TimeLayout)
}

func init() {
	base := &sqlite.Driver{}
	// casefold(x) is Unicode simple case folding, for case-insensitive
	// matching beyond ASCII: SQLite's lower() and LIKE fold ASCII only.
	// Deterministic, so it may appear in indexes, but then the schema needs
	// Linnet to open it; keep it to queries.
	base.MustRegisterDeterministicScalarFunction("casefold", 1, casefold)
	sql.Register(DriverName, wrapDriver{base})
}

func casefold(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	switch v := args[0].(type) {
	case string:
		return cases.Fold().String(v), nil
	case []byte:
		return cases.Fold().String(string(v)), nil
	default: // NULL and numbers pass through, as with lower()
		return v, nil
	}
}

// The wrapper changes two things and forwards everything else:
//
//   - Arguments: every time.Time (also behind a pointer or a driver.Valuer
//     such as sql.NullTime) is written in TimeLayout. Without this the
//     driver would store t.String(), which doesn't sort.
//   - Results: a TEXT value in a column named by IsTimeColumn that parses
//     as TimeLayout is delivered as a time.Time in UTC, so it scans into
//     time.Time. Other columns are untouched, so a ticket title that
//     happens to look like a timestamp stays a string.
type wrapDriver struct{ base *sqlite.Driver }

func (d wrapDriver) Open(name string) (driver.Conn, error) {
	c, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	in, ok := c.(innerConn)
	if !ok {
		_ = c.Close()
		return nil, errUnexpectedConn
	}
	return &conn{in}, nil
}

// innerConn is what the SQLite driver's connections implement and the
// wrapper forwards. The type assertion in Open fails loudly if a driver
// upgrade drops one, rather than database/sql quietly falling back.
type innerConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type conn struct{ in innerConn }

var (
	_ driver.Conn               = (*conn)(nil)
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.SessionResetter    = (*conn)(nil)
	_ driver.Validator          = (*conn)(nil)
	_ driver.NamedValueChecker  = (*conn)(nil)
)

// Unwrap lets the SQLite package's helpers that take a *sql.Conn reach the
// underlying connection.
func (c *conn) Unwrap() driver.Conn { return c.in }

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *conn) Close() error { return c.in.Close() }

//nolint:staticcheck // driver.Conn requires Begin; database/sql calls BeginTx.
func (c *conn) Begin() (driver.Tx, error) { return c.in.Begin() }

func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.in.BeginTx(ctx, opts)
}

func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	s, err := c.in.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &stmt{s}, nil
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.in.ExecContext(ctx, query, args)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	r, err := c.in.QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}
	return wrapRows(r), nil
}

func (c *conn) Ping(ctx context.Context) error              { return c.in.Ping(ctx) }
func (c *conn) ResetSession(ctx context.Context) error      { return c.in.ResetSession(ctx) }
func (c *conn) IsValid() bool                               { return c.in.IsValid() }
func (c *conn) CheckNamedValue(nv *driver.NamedValue) error { return checkNamedValue(nv) }

// checkNamedValue does database/sql's default conversion (Valuers, pointers,
// basic kinds), then writes any time.Time in TimeLayout.
func checkNamedValue(nv *driver.NamedValue) error {
	v, err := driver.DefaultParameterConverter.ConvertValue(nv.Value)
	if err != nil {
		return err
	}
	if t, ok := v.(time.Time); ok {
		v = FormatTime(t)
	}
	nv.Value = v
	return nil
}

type stmt struct{ driver.Stmt }

var (
	_ driver.StmtExecContext   = (*stmt)(nil)
	_ driver.StmtQueryContext  = (*stmt)(nil)
	_ driver.NamedValueChecker = (*stmt)(nil)
)

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	ec, ok := s.Stmt.(driver.StmtExecContext)
	if !ok {
		return nil, errUnexpectedConn
	}
	return ec.ExecContext(ctx, args)
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	qc, ok := s.Stmt.(driver.StmtQueryContext)
	if !ok {
		return nil, errUnexpectedConn
	}
	r, err := qc.QueryContext(ctx, args)
	if err != nil {
		return nil, err
	}
	return wrapRows(r), nil
}

func (s *stmt) CheckNamedValue(nv *driver.NamedValue) error { return checkNamedValue(nv) }

type rows struct {
	driver.Rows
	timeCols []int
}

func wrapRows(r driver.Rows) driver.Rows {
	var cols []int
	for i, name := range r.Columns() {
		if IsTimeColumn(name) {
			cols = append(cols, i)
		}
	}
	if cols == nil {
		return r
	}
	return &rows{Rows: r, timeCols: cols}
}

func (r *rows) Next(dest []driver.Value) error {
	if err := r.Rows.Next(dest); err != nil {
		return err
	}
	for _, i := range r.timeCols {
		s, ok := dest[i].(string)
		if !ok || len(s) != len(TimeLayout) {
			continue
		}
		if t, err := time.Parse(TimeLayout, s); err == nil {
			dest[i] = t
		}
	}
	return nil
}
