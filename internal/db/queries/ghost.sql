-- name: ListClosedPostingSpans :many
-- How long each closed, non-duplicate posting stayed open: from its
-- posted date, or when first seen if the source gives none, to when it
-- closed. Tunes the default ghost age threshold.
SELECT coalesce(posted_at, first_seen_at) AS opened_at, closed_at
FROM postings
WHERE closed_at IS NOT NULL
  AND duplicate_of IS NULL;

-- name: ListPostingsToScore :many
-- Every non-duplicate posting, without its text, for one scoring pass.
SELECT id, company, title, locations, status, content_hash, posted_at,
       first_seen_at, last_seen_at, closed_at, ghost_score, ghost_flagged_at,
       ghost_cleared_at
FROM postings
WHERE duplicate_of IS NULL
ORDER BY id;

-- name: ListNoResponsePostingIDs :many
-- Postings the user has logged no response on, now or at any time.
SELECT posting_id AS id FROM status_changes WHERE status = 'no_response'
UNION
SELECT id FROM postings WHERE status = 'no_response';

-- name: ListAllGhostSignals :many
SELECT posting_id, kind, points, detail, related_posting_id, created_at
FROM ghost_signals
ORDER BY posting_id, id;

-- name: ListAllEvergreenSignals :many
SELECT posting_id, phrase, content_hash
FROM evergreen_signals
ORDER BY posting_id, id;

-- name: DeleteGhostSignals :exec
DELETE FROM ghost_signals WHERE posting_id = ?;

-- name: CreateGhostSignal :exec
INSERT INTO ghost_signals (posting_id, kind, points, detail, related_posting_id, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: DeleteEvergreenSignals :exec
DELETE FROM evergreen_signals WHERE posting_id = ?;

-- name: CreateEvergreenSignal :exec
INSERT INTO evergreen_signals (posting_id, phrase, content_hash, created_at)
VALUES (?, ?, ?, ?);

-- name: SetGhostScore :exec
-- A posting the user un-flagged is never flagged again.
UPDATE postings
SET ghost_score = sqlc.arg(score),
    ghost_flagged_at = CASE WHEN ghost_cleared_at IS NULL THEN sqlc.narg(flagged_at) ELSE NULL END
WHERE id = sqlc.arg(id);

-- name: ClearDuplicateGhostSignals :exec
-- Duplicates are not scored: a posting hidden behind another copy loses
-- whatever it had before.
DELETE FROM ghost_signals
WHERE posting_id IN (SELECT id FROM postings WHERE duplicate_of IS NOT NULL);

-- name: ClearDuplicateEvergreenSignals :exec
DELETE FROM evergreen_signals
WHERE posting_id IN (SELECT id FROM postings WHERE duplicate_of IS NOT NULL);

-- name: ClearDuplicateGhostScores :exec
UPDATE postings SET ghost_score = 0, ghost_flagged_at = NULL
WHERE duplicate_of IS NOT NULL AND (ghost_score != 0 OR ghost_flagged_at IS NOT NULL);

-- name: ListGhostSignals :many
-- One posting's signals, highest points first.
SELECT kind, points, detail, related_posting_id, created_at
FROM ghost_signals
WHERE posting_id = ?
ORDER BY points DESC, id;

-- name: ListCurrentEvergreenPhrases :many
-- The evergreen phrases found in a posting's current text.
SELECT e.phrase
FROM evergreen_signals e JOIN postings p ON p.id = e.posting_id
WHERE e.posting_id = ? AND e.content_hash = p.content_hash
ORDER BY e.id;

-- The ghost and evergreen lists show what the postings list would show
-- without ghost scoring (open, not filtered out, not a duplicate) and
-- every tracked job.

-- name: ListFlaggedPostingIDs :many
-- At most max postings; total counts every one that matches.
SELECT id, count(*) OVER () AS total FROM postings
WHERE ghost_flagged_at IS NOT NULL
  AND duplicate_of IS NULL
  AND (shortlisted_at IS NOT NULL OR (closed_at IS NULL AND status != 'filtered_out'))
ORDER BY ghost_score DESC, ghost_flagged_at DESC, id DESC
LIMIT sqlc.arg(max);

-- name: ListEvergreenPostingIDs :many
-- At most max postings; total counts every one that matches.
SELECT p.id, count(*) OVER () AS total FROM postings p
WHERE p.ghost_flagged_at IS NULL
  AND p.duplicate_of IS NULL
  AND (p.shortlisted_at IS NOT NULL OR (p.closed_at IS NULL AND p.status != 'filtered_out'))
  AND EXISTS (SELECT 1 FROM evergreen_signals e WHERE e.posting_id = p.id AND e.content_hash = p.content_hash)
ORDER BY p.first_seen_at DESC, p.id DESC
LIMIT sqlc.arg(max);

-- name: ListGhostSignalsFor :many
-- The signals of several postings, each posting's highest points first.
SELECT posting_id, kind, points, detail, related_posting_id, created_at
FROM ghost_signals
WHERE posting_id IN (sqlc.slice(ids))
ORDER BY posting_id, points DESC, id;

-- name: UnflagPosting :execrows
UPDATE postings SET ghost_cleared_at = ?, ghost_flagged_at = NULL
WHERE id = ? AND ghost_flagged_at IS NOT NULL AND duplicate_of IS NULL;
