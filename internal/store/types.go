// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// JSON is a JSON document in a TEXT column (ADR 14: jsonb becomes checked
// TEXT). It has the same underlying type as the []byte the Postgres code
// used, so plain []byte values assign to it and back without conversion.
// A nil JSON is NULL.
type JSON []byte

// Value implements driver.Valuer. It sends text, not a BLOB, which a STRICT
// TEXT column would refuse.
func (j JSON) Value() (driver.Value, error) {
	if j == nil {
		return nil, nil
	}
	return string(j), nil
}

// Scan implements sql.Scanner.
func (j *JSON) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*j = nil
	case string:
		*j = JSON(v)
	case []byte:
		*j = append(JSON(nil), v...)
	default:
		return fmt.Errorf("store.JSON: cannot scan %T", src)
	}
	return nil
}

// StringList is a list of strings stored as a JSON array in a TEXT column,
// in place of Postgres text[] (role permissions, built-in baselines,
// aggregated names). Its underlying type is []string, so it assigns to and
// from plain slices. A nil StringList is NULL; an empty one is [].
type StringList []string

// Value implements driver.Valuer.
func (l StringList) Value() (driver.Value, error) {
	if l == nil {
		return nil, nil
	}
	b, err := json.Marshal([]string(l))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan implements sql.Scanner. NULL scans as nil, and every non-NULL value
// as a non-nil slice, as pgx did with text[].
func (l *StringList) Scan(src any) error {
	var b []byte
	switch v := src.(type) {
	case nil:
		*l = nil
		return nil
	case string:
		b = []byte(v)
	case []byte:
		b = v
	default:
		return fmt.Errorf("store.StringList: cannot scan %T", src)
	}
	out := []string{}
	if err := json.Unmarshal(b, &out); err != nil {
		return fmt.Errorf("store.StringList: %w", err)
	}
	*l = out
	return nil
}
