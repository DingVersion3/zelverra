-- name: CreateSource :one
INSERT INTO sources (kind, name, enabled, config, created_at)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: GetSource :one
SELECT * FROM sources WHERE id = ?;

-- name: GetSourceByKindConfig :one
SELECT * FROM sources WHERE kind = ? AND config = ?;

-- name: ListSources :many
SELECT * FROM sources ORDER BY kind, name, id;

-- name: UpdateSourceConfig :exec
UPDATE sources SET name = ?, config = ? WHERE id = ?;

-- name: SetSourceEnabled :exec
UPDATE sources SET enabled = ? WHERE id = ?;

-- name: DeleteSource :exec
DELETE FROM sources WHERE id = ?;

-- name: ListDueSources :many
SELECT * FROM sources
WHERE enabled = 1
  AND kind != 'link'
  AND (next_run_at IS NULL OR next_run_at <= ?)
ORDER BY next_run_at, id;

-- name: SetSourceSchedule :exec
UPDATE sources SET next_run_at = ?, consecutive_failures = ? WHERE id = ?;

-- name: CreateSourceRun :exec
INSERT INTO source_runs (source_id, started_at, finished_at, ok, error, fetched, new_postings, changed_postings)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: LatestSourceRun :one
SELECT * FROM source_runs WHERE source_id = ? ORDER BY id DESC LIMIT 1;

-- name: PruneSourceRuns :exec
-- Keeps the newest 50 runs per source.
DELETE FROM source_runs
WHERE source_runs.source_id = ?
  AND source_runs.id NOT IN (
    SELECT r.id FROM source_runs r WHERE r.source_id = ? ORDER BY r.id DESC LIMIT 50
  );
