-- name: HasSourceRun :one
-- Whether any source has been checked once: Home's first-run prompt.
SELECT EXISTS (SELECT 1 FROM source_runs) AS checked;

-- name: CountNewMatches :one
-- Open, non-duplicate postings that passed the rules with no question
-- waiting, first seen after since (stored time text; '' counts them all).
SELECT count(*) FROM postings
WHERE closed_at IS NULL
  AND duplicate_of IS NULL
  AND status = 'found'
  AND first_seen_at > sqlc.arg(since);

-- name: CountMatches :one
-- Open, non-duplicate postings that passed the rules, with or without a
-- question waiting.
SELECT count(*) FROM postings
WHERE closed_at IS NULL
  AND duplicate_of IS NULL
  AND status IN ('found', 'needs_your_call');

-- name: CountTrackedByStatus :many
-- Tracked (shortlisted), non-duplicate postings by status.
SELECT status, count(*) AS n FROM postings
WHERE shortlisted_at IS NOT NULL
  AND duplicate_of IS NULL
GROUP BY status;
