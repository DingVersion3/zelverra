package db

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestAppTablesAndEraseAll(t *testing.T) {
	ctx := context.Background()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Tables a later migration might add: a foreign key with no ON DELETE
	// action, an AUTOINCREMENT counter and a full-text index.
	for _, q := range []string{
		`CREATE TABLE made_up_parent (id INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT)`,
		`CREATE TABLE made_up_child (id INTEGER PRIMARY KEY, parent INTEGER NOT NULL REFERENCES made_up_parent (id))`,
		`CREATE VIRTUAL TABLE made_up_search USING fts5 (body)`,
		`INSERT INTO made_up_parent (v) VALUES ('a')`,
		`INSERT INTO made_up_child (parent) VALUES (1)`,
		`INSERT INTO made_up_search (body) VALUES ('made-up text')`,
		`INSERT INTO settings (key, value) VALUES ('made.up', 'x')`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	tables, err := AppTables(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"settings", "secret_fallback", "postings", "made_up_child", "made_up_parent", "made_up_search", "sqlite_sequence"} {
		if !slices.Contains(tables, want) {
			t.Errorf("tables %v miss %s", tables, want)
		}
	}
	for _, not := range []string{goose.DefaultTablename, "sqlite_schema", "made_up_search_data", "made_up_search_idx"} {
		if slices.Contains(tables, not) {
			t.Errorf("tables %v list %s", tables, not)
		}
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := EraseAll(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d rows (%v)", table, n, err)
		}
	}
	var applied int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM "+goose.DefaultTablename).Scan(&applied); err != nil || applied == 0 {
		t.Errorf("migration record = %d rows, %v; want it kept", applied, err)
	}
	// Foreign keys are on again: a dangling child is refused.
	if _, err := conn.ExecContext(ctx, `INSERT INTO made_up_child (parent) VALUES (9)`); err == nil {
		t.Error("foreign keys are off after EraseAll")
	}
}
