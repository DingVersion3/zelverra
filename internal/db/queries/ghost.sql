-- name: ListClosedPostingSpans :many
-- How long each closed, non-duplicate posting stayed open: from its
-- posted date, or when first seen if the source gives none, to when it
-- closed. Tunes the default ghost age threshold.
SELECT coalesce(posted_at, first_seen_at) AS opened_at, closed_at
FROM postings
WHERE closed_at IS NOT NULL
  AND duplicate_of IS NULL;
