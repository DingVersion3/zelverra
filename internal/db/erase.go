package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/pressly/goose/v3"
)

// querier is what both *sql.DB, *sql.Conn and *sql.Tx offer.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// AppTables lists every table Zelverra stores data in, read from the
// schema itself so a table added by a later migration is never missed. It
// leaves out goose's record of applied migrations and SQLite's own tables,
// except sqlite_sequence (AUTOINCREMENT counters, which a fresh install
// does not have either). A virtual table is listed, its shadow tables are
// not: deleting from the virtual table empties them.
func AppTables(ctx context.Context, q querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM pragma_table_list
		WHERE schema = 'main' AND type IN ('table', 'virtual') ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list tables: %w", err)
		}
		switch {
		case name == goose.DefaultTablename:
		case strings.HasPrefix(name, "sqlite_") && name != "sqlite_sequence":
		default:
			out = append(out, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	return out, nil
}

// EraseAll deletes every row of every table AppTables lists, inside tx.
// Foreign keys are checked at commit, when every table is empty, so the
// order tables are emptied in does not matter.
func EraseAll(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return fmt.Errorf("defer foreign keys: %w", err)
	}
	tables, err := AppTables(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM "`+strings.ReplaceAll(t, `"`, `""`)+`"`); err != nil {
			return fmt.Errorf("empty table %s: %w", t, err)
		}
	}
	return nil
}
