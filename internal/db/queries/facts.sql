-- name: GetPostingFacts :one
-- Cached facts for one text under one schema version.
SELECT * FROM posting_facts WHERE content_hash = ? AND schema_version = ?;

-- name: SaveFactsDone :exec
-- Stores validated facts. The slot is kept only if it is still set up.
INSERT INTO posting_facts (content_hash, schema_version, state, facts, error, attempts, slot_id, model, extracted_at)
SELECT sqlc.arg(content_hash), sqlc.arg(schema_version), 'done', sqlc.arg(facts), '', 1,
       (SELECT s.id FROM provider_slots s WHERE s.id = sqlc.arg(slot_id)), sqlc.arg(model), sqlc.arg(extracted_at)
WHERE true
ON CONFLICT (content_hash, schema_version) DO UPDATE
SET state = 'done', facts = excluded.facts, error = '', attempts = posting_facts.attempts + 1,
    slot_id = excluded.slot_id, model = excluded.model, extracted_at = excluded.extracted_at;

-- name: SaveFactsFailed :exec
-- Records a failed try. Facts already read are never replaced by a failure.
INSERT INTO posting_facts (content_hash, schema_version, state, facts, error, attempts, model, extracted_at)
VALUES (sqlc.arg(content_hash), sqlc.arg(schema_version), 'failed', '{}', sqlc.arg(error), 1, '', sqlc.arg(extracted_at))
ON CONFLICT (content_hash, schema_version) DO UPDATE
SET error = excluded.error, attempts = posting_facts.attempts + 1, extracted_at = excluded.extracted_at
WHERE posting_facts.state = 'failed';

-- name: ResetFactsAttempts :execrows
-- Lets a failed text be tried again.
UPDATE posting_facts SET attempts = 0
WHERE content_hash = ? AND schema_version = ? AND state = 'failed';

-- name: ListPostingsToExtract :many
-- Open, listed postings the rules let through whose current text has no
-- facts under this schema version yet, never-tried first, then newest
-- first. A text that failed max_attempts times is left alone.
SELECT p.id, p.company, p.title, p.locations, p.salary, p.content_hash,
       CAST(COALESCE((SELECT v.description FROM posting_versions v
                      WHERE v.posting_id = p.id ORDER BY v.id DESC LIMIT 1), '') AS TEXT) AS description
FROM postings p
LEFT JOIN posting_facts f ON f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version)
WHERE p.status != 'filtered_out' AND p.closed_at IS NULL AND p.duplicate_of IS NULL
  AND (f.state IS NULL OR (f.state = 'failed' AND f.attempts < sqlc.arg(max_attempts)))
ORDER BY f.state IS NOT NULL, p.first_seen_at DESC, p.id DESC
LIMIT sqlc.arg(max_rows);

-- name: CountPostingsToExtract :one
-- How many postings ListPostingsToExtract would return without a limit.
SELECT count(*)
FROM postings p
LEFT JOIN posting_facts f ON f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version)
WHERE p.status != 'filtered_out' AND p.closed_at IS NULL AND p.duplicate_of IS NULL
  AND (f.state IS NULL OR (f.state = 'failed' AND f.attempts < sqlc.arg(max_attempts)));

-- name: ListPostingIDsByHash :many
-- Every posting whose current text has this hash, to re-run the rules on
-- each once facts for the text are stored.
SELECT id FROM postings WHERE content_hash = ? ORDER BY id;
