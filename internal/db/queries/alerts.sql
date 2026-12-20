-- name: GetAlertSettings :one
SELECT * FROM alert_settings WHERE id = 1;

-- name: SaveAlertSettings :exec
-- Writes the whole settings row, making it on the first save.
INSERT INTO alert_settings (id, enabled, preset_id, host, port, security, username, to_address,
                            has_password, digest_time, on_since, last_sent_at, last_error,
                            digest_since, digest_slot, digest_failed)
VALUES (1, sqlc.arg(enabled), sqlc.arg(preset_id), sqlc.arg(host), sqlc.arg(port), sqlc.arg(security),
        sqlc.arg(username), sqlc.arg(to_address), sqlc.arg(has_password), sqlc.arg(digest_time),
        sqlc.arg(on_since), sqlc.arg(last_sent_at), sqlc.arg(last_error), sqlc.arg(digest_since),
        sqlc.arg(digest_slot), sqlc.arg(digest_failed))
ON CONFLICT (id) DO UPDATE
SET enabled = excluded.enabled, preset_id = excluded.preset_id, host = excluded.host,
    port = excluded.port, security = excluded.security, username = excluded.username,
    to_address = excluded.to_address, has_password = excluded.has_password,
    digest_time = excluded.digest_time, on_since = excluded.on_since,
    last_sent_at = excluded.last_sent_at, last_error = excluded.last_error,
    digest_since = excluded.digest_since, digest_slot = excluded.digest_slot,
    digest_failed = excluded.digest_failed;

-- name: ListInstantAlertCandidates :many
-- Open, listed Tier 1 postings that pass every rule with nothing waiting
-- in the review queue, not ghost-flagged, found at or after since, with
-- the facts read from their current text, and no alert yet.
SELECT p.id, f.facts
FROM postings p
JOIN posting_facts f ON f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version) AND f.state = 'done'
WHERE p.tier = 'tier1' AND p.status IN ('found', 'shortlisted')
  AND p.closed_at IS NULL AND p.duplicate_of IS NULL AND p.ghost_flagged_at IS NULL
  AND p.first_seen_at >= sqlc.arg(since)
  AND NOT EXISTS (SELECT 1 FROM alerts_sent a WHERE a.posting_id = p.id)
ORDER BY p.first_seen_at, p.id;

-- name: ListPendingInstantAlerts :many
-- Instant alerts not sent yet, with whether the posting still qualifies
-- as the candidates above do (skills are compared by the caller) and its
-- facts (empty when it doesn't qualify).
SELECT a.posting_id,
       CAST(coalesce((SELECT f.facts
        FROM postings p
        JOIN posting_facts f ON f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version) AND f.state = 'done'
        WHERE p.id = a.posting_id AND p.tier = 'tier1' AND p.status IN ('found', 'shortlisted')
          AND p.closed_at IS NULL AND p.duplicate_of IS NULL AND p.ghost_flagged_at IS NULL), '') AS TEXT) AS facts
FROM alerts_sent a
WHERE a.state = 'pending' AND a.kind = 'instant'
ORDER BY a.at, a.posting_id;

-- name: ListDigestPostings :many
-- Open, listed postings that pass the rules (or wait for the user's call
-- on one), not ghost-flagged, found at or after since and not alerted
-- yet, with the facts read from their current text (empty if none).
SELECT p.id, CAST(coalesce(f.facts, '') AS TEXT) AS facts
FROM postings p
LEFT JOIN posting_facts f ON f.content_hash = p.content_hash AND f.schema_version = sqlc.arg(schema_version) AND f.state = 'done'
WHERE p.status IN ('found', 'needs_your_call', 'shortlisted')
  AND p.closed_at IS NULL AND p.duplicate_of IS NULL AND p.ghost_flagged_at IS NULL
  AND p.first_seen_at >= sqlc.arg(since)
  AND NOT EXISTS (SELECT 1 FROM alerts_sent a WHERE a.posting_id = p.id AND a.kind <> 'held')
ORDER BY p.first_seen_at DESC, p.id DESC;

-- name: CountDigestPostings :one
-- How many postings ListDigestPostings would return.
SELECT count(*)
FROM postings p
WHERE p.status IN ('found', 'needs_your_call', 'shortlisted')
  AND p.closed_at IS NULL AND p.duplicate_of IS NULL AND p.ghost_flagged_at IS NULL
  AND p.first_seen_at >= sqlc.arg(since)
  AND NOT EXISTS (SELECT 1 FROM alerts_sent a WHERE a.posting_id = p.id AND a.kind <> 'held');

-- name: CountInstantSentSince :one
-- How many instant alerts went out at or after since, for the hourly cap.
SELECT count(*) FROM alerts_sent
WHERE kind = 'instant' AND state = 'sent' AND at >= sqlc.arg(since);

-- name: RecordAlert :exec
INSERT INTO alerts_sent (posting_id, kind, state, at)
VALUES (?, ?, ?, ?)
ON CONFLICT (posting_id) DO UPDATE
SET kind = excluded.kind, state = excluded.state, at = excluded.at;

-- name: DeleteAlertRecord :exec
DELETE FROM alerts_sent WHERE posting_id = ?;
