package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestTrackingMigration: postings shortlisted before the tracker existed
// enter it with a snapshot and a first history entry, and the migration
// goes down and up again.
func TestTrackingMigration(t *testing.T) {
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
	if _, err := p.DownTo(ctx, 5); err != nil {
		t.Fatalf("down to 5: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO postings (id, external_key, company, title, url, status, content_hash, first_seen_at, last_seen_at)
		 VALUES (1, 'k1', 'Acme Robotics', 'Backend Engineer', 'https://example.com/1', 'applied', 'h1', '2026-11-01T00:00:00Z', '2026-11-05T00:00:00Z'),
		        (2, 'k2', 'Globex', 'Platform Engineer', 'https://example.com/2', 'found', 'h2', '2026-11-01T00:00:00Z', '2026-11-05T00:00:00Z')`,
		`INSERT INTO posting_versions (id, posting_id, kind, content_hash, title, description, seen_at)
		 VALUES (10, 1, 'first_seen', 'h0', 'Backend Engineer', 'old', '2026-11-01T00:00:00Z'),
		        (11, 1, 'edited', 'h1', 'Backend Engineer', 'new', '2026-11-03T00:00:00Z')`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	var shortlisted, changed string
	var snapshot int64
	if err := conn.QueryRowContext(ctx, `SELECT shortlisted_at, status_changed_at, snapshot_version_id FROM postings WHERE id = 1`).Scan(&shortlisted, &changed, &snapshot); err != nil {
		t.Fatal(err)
	}
	if shortlisted != "2026-11-05T00:00:00Z" || changed != shortlisted || snapshot != 11 {
		t.Errorf("tracked posting = %s, %s, snapshot %d; want last seen and the latest version", shortlisted, changed, snapshot)
	}
	var untracked int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM postings WHERE id = 2 AND shortlisted_at IS NULL`).Scan(&untracked); err != nil || untracked != 1 {
		t.Errorf("a found posting entered the tracker (%v)", err)
	}
	var history int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM status_changes WHERE posting_id = 1 AND status = 'shortlisted'`).Scan(&history); err != nil || history != 1 {
		t.Errorf("history entries = %d (%v), want 1", history, err)
	}
}
