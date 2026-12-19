package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestLocalSlotMigration: slots from before the local model are not
// managed, and the migration goes down and up again with a managed slot
// stored.
func TestLocalSlotMigration(t *testing.T) {
	ctx := context.Background()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fsys, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, fsys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 7); err != nil {
		t.Fatalf("down to 7: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO provider_slots (id, rank, adapter, base_url, model, created_at)
	      VALUES (1, 1, 'openai', 'https://api.example.com/v1', 'made-up-model', '2026-12-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	var managed int
	if err := conn.QueryRowContext(ctx, `SELECT managed FROM provider_slots WHERE id = 1`).Scan(&managed); err != nil || managed != 0 {
		t.Errorf("an old slot is managed = %d, %v", managed, err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO provider_slots (id, rank, adapter, base_url, model, created_at, managed)
	      VALUES (2, 2, 'openai', 'http://127.0.0.1:45678/v1', 'qwen3.5:9b', '2026-12-01T00:00:00.000Z', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 7); err != nil {
		t.Fatalf("down to 7 with a managed slot: %v", err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM provider_slots WHERE managed = 0`).Scan(&n); err != nil || n != 2 {
		t.Errorf("slots after down and up = %d, %v", n, err)
	}
}
