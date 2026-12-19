-- name: HasSourceRun :one
-- Whether any source has been checked once: Home's first-run prompt.
SELECT EXISTS (SELECT 1 FROM source_runs) AS checked;

-- name: CountNewMatches :one
-- Open, non-duplicate, unflagged postings that passed the rules with no question
-- waiting, first seen after since (stored time text; '' counts them all).
SELECT count(*) FROM postings
WHERE closed_at IS NULL
  AND duplicate_of IS NULL
  AND status = 'found'
  AND ghost_flagged_at IS NULL
  AND first_seen_at > sqlc.arg(since);

-- name: CountMatches :one
-- Open, non-duplicate, unflagged postings that passed the rules, with or without a
-- question waiting.
SELECT count(*) FROM postings
WHERE closed_at IS NULL
  AND duplicate_of IS NULL
  AND status IN ('found', 'needs_your_call')
  AND ghost_flagged_at IS NULL;

-- name: CountTrackedForHome :many
-- Tracked (shortlisted) postings by status, as the tracker counts them:
-- a tracked job hidden as a duplicate is still the user's.
SELECT status, count(*) AS n FROM postings
WHERE shortlisted_at IS NOT NULL
GROUP BY status;
