// Package dbtime formats times the way the database stores them: UTC text
// with millisecond precision, which sorts correctly as text.
package dbtime

import (
	"database/sql"
	"fmt"
	"time"
)

// Layout is the stored time format, matching SQLite's
// strftime('%Y-%m-%dT%H:%M:%fZ').
const Layout = "2006-01-02T15:04:05.000Z"

// Format returns t in UTC in the stored layout.
func Format(t time.Time) string {
	return t.UTC().Format(Layout)
}

// Null returns a NULL for the zero time, otherwise the formatted time.
func Null(t time.Time) sql.NullString {
	if t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: Format(t), Valid: true}
}

// Parse reads a stored time.
func Parse(s string) (time.Time, error) {
	t, err := time.Parse(Layout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse stored time %q: %w", s, err)
	}
	return t, nil
}
