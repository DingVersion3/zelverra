-- name: GetPostingByKey :one
SELECT * FROM postings WHERE external_key = ?;

-- name: GetPosting :one
SELECT * FROM postings WHERE id = ?;

-- name: FindPostingByHash :one
-- The oldest stored posting with this content, to mark cross-source duplicates.
SELECT * FROM postings
WHERE content_hash = ? AND duplicate_of IS NULL AND external_key != ?
ORDER BY id LIMIT 1;

-- name: CreatePosting :one
INSERT INTO postings (
    source_id, external_key, company, title, locations, work_modes, salary,
    url, apply_url, status, content_hash, duplicate_of, posted_at,
    first_seen_at, last_seen_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'found', ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdatePostingContent :exec
UPDATE postings
SET source_id = ?, company = ?, title = ?, locations = ?, work_modes = ?,
    salary = ?, url = ?, apply_url = ?, content_hash = ?, posted_at = ?,
    last_seen_at = ?, closed_at = NULL
WHERE id = ?;

-- name: TouchPosting :exec
UPDATE postings SET source_id = ?, last_seen_at = ?, closed_at = NULL WHERE id = ?;

-- name: ListOpenPostingKeysForSource :many
SELECT id, external_key FROM postings WHERE source_id = ? AND closed_at IS NULL;

-- name: ClosePosting :exec
UPDATE postings SET closed_at = ? WHERE id = ?;

-- name: SetPostingStatus :exec
UPDATE postings SET status = ? WHERE id = ?;

-- name: CreatePostingVersion :exec
INSERT INTO posting_versions (posting_id, kind, content_hash, title, description, seen_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: LatestPostingVersion :one
SELECT * FROM posting_versions WHERE posting_id = ? ORDER BY id DESC LIMIT 1;

-- name: ListPostingVersions :many
SELECT * FROM posting_versions WHERE posting_id = ? ORDER BY id DESC;

-- name: MakeDuplicateOf :exec
-- Hides a posting, and any copies of it, behind a more trusted copy.
UPDATE postings SET duplicate_of = sqlc.arg(original_id)
WHERE id = sqlc.arg(copy_id) OR duplicate_of = sqlc.arg(copy_id);
