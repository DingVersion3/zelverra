-- name: ListCurrentSkips :many
-- Questions skipped for postings with ids from_id..to_id, only where the
-- skip was for the posting's current text.
SELECT s.posting_id, s.field, s.norm_phrase
FROM review_skips s
JOIN postings p ON p.id = s.posting_id AND p.content_hash = s.content_hash
WHERE s.posting_id BETWEEN sqlc.arg(from_id) AND sqlc.arg(to_id)
ORDER BY s.posting_id;

-- name: SaveReviewSkip :exec
-- Skips a question for a posting's text; a skip for older text is replaced.
INSERT INTO review_skips (posting_id, field, norm_phrase, content_hash)
VALUES (?, ?, ?, ?)
ON CONFLICT (posting_id, field, norm_phrase) DO UPDATE
SET content_hash = excluded.content_hash,
    created_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now');

-- name: SaveAnswerRule :one
-- Saves a review queue answer; an answer already saved for the same fact
-- and phrase gets the new answer.
INSERT INTO rules (kind, field, value, norm_value, answer)
VALUES ('answer', sqlc.arg(field), sqlc.arg(value), sqlc.arg(norm_value), sqlc.arg(answer))
ON CONFLICT (kind, norm_value) DO UPDATE
SET answer = excluded.answer, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
RETURNING *;

-- name: ListAnswerRules :many
-- Saved answers, newest first.
SELECT * FROM rules WHERE kind = 'answer' ORDER BY created_at DESC, id DESC;

-- name: ListSkills :many
-- The user's skills, oldest first.
SELECT value FROM rules WHERE kind = 'skill' ORDER BY id;

-- name: ListReviewPostings :many
-- Open, listed postings waiting for the user's call, newest first, with
-- the facts read from their current text under this schema version.
-- Ghost-flagged postings ask nothing: they are hidden from Postings too.
SELECT p.id, p.title, p.company, p.url, p.content_hash, f.facts
FROM postings p
JOIN posting_facts f ON f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version) AND f.state = 'done'
WHERE p.status = 'needs_your_call' AND p.closed_at IS NULL AND p.duplicate_of IS NULL
  AND p.ghost_flagged_at IS NULL
ORDER BY p.first_seen_at DESC, p.id DESC;
