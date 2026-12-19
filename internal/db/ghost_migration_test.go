package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestGhostMigration: postings from before ghost scoring start unscored
// and unflagged, and the migration goes down and up again with signals
// stored.
func TestGhostMigration(t *testing.T) {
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
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.DownTo(ctx, 6); err != nil {
		t.Fatalf("down to 6: %v", err)
	}
	exec(`INSERT INTO postings (id, external_key, company, title, url, content_hash, first_seen_at, last_seen_at, closed_at)
	      VALUES (1, 'k1', 'Acme Robotics', 'Backend Engineer', 'https://example.com/1', 'h1', '2026-08-01T00:00:00.000Z', '2026-09-01T00:00:00.000Z', '2026-09-01T00:00:00.000Z'),
	             (2, 'k2', 'Acme Robotics', 'Backend Engineer', 'https://example.com/2', 'h2', '2026-10-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z', NULL)`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	var score int
	var flagged, cleared *string
	if err := conn.QueryRowContext(ctx, `SELECT ghost_score, ghost_flagged_at, ghost_cleared_at FROM postings WHERE id = 2`).Scan(&score, &flagged, &cleared); err != nil {
		t.Fatal(err)
	}
	if score != 0 || flagged != nil || cleared != nil {
		t.Errorf("an old posting starts scored %d, flagged %v, cleared %v", score, flagged, cleared)
	}

	exec(`UPDATE postings SET ghost_score = 70, ghost_flagged_at = '2026-12-01T00:00:00.000Z' WHERE id = 2`)
	exec(`INSERT INTO ghost_signals (posting_id, kind, points, detail, related_posting_id)
	      VALUES (2, 'age', 40, 'Open 74 days, past your 60-day threshold', NULL),
	             (2, 'repost', 30, 'Posted before and closed on 1 September', 1)`)
	exec(`INSERT INTO evergreen_signals (posting_id, phrase, content_hash) VALUES (2, 'always accepting applications', 'h2')`)

	// Deleting the earlier posting keeps the signal, without its link.
	exec(`DELETE FROM postings WHERE id = 1`)
	var related *int64
	if err := conn.QueryRowContext(ctx, `SELECT related_posting_id FROM ghost_signals WHERE kind = 'repost'`).Scan(&related); err != nil || related != nil {
		t.Errorf("repost link after its posting was deleted = %v, %v", related, err)
	}

	if _, err := p.DownTo(ctx, 6); err != nil {
		t.Fatalf("down to 6 with signals stored: %v", err)
	}
	var left int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM postings`).Scan(&left); err != nil || left != 1 {
		t.Errorf("postings after down = %d, %v; want 1", left, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	var signals int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM ghost_signals`).Scan(&signals); err != nil || signals != 0 {
		t.Errorf("ghost signals after down and up = %d, %v", signals, err)
	}

	// Deleting a posting deletes its signals.
	exec(`INSERT INTO ghost_signals (posting_id, kind, points) VALUES (2, 'age', 40)`)
	exec(`INSERT INTO evergreen_signals (posting_id, phrase, content_hash) VALUES (2, 'join our talent community', 'h2')`)
	exec(`DELETE FROM postings WHERE id = 2`)
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM ghost_signals) + (SELECT count(*) FROM evergreen_signals)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("signals left after their posting was deleted = %d, %v", n, err)
	}
}
