-- The tracker. A posting is tracked while shortlisted_at is set; its status
-- is postings.status and its history is status_changes.

-- name: ShortlistPosting :execrows
-- Puts a posting in the tracker, snapshotting its latest version. Only a
-- posting the user has not acted on yet can be shortlisted.
UPDATE postings
SET status = 'shortlisted',
    shortlisted_at = CAST(sqlc.arg(at) AS TEXT),
    status_changed_at = CAST(sqlc.arg(at) AS TEXT),
    no_response_dismissed_at = NULL,
    snapshot_version_id = (SELECT max(v.id) FROM posting_versions v WHERE v.posting_id = postings.id)
WHERE postings.id = sqlc.arg(id) AND shortlisted_at IS NULL
  AND status IN ('found', 'filtered_out', 'needs_your_call');

-- name: CreateStatusChange :exec
INSERT INTO status_changes (posting_id, status, changed_at) VALUES (?, ?, ?);

-- name: ListStatusChanges :many
-- A tracked job's history, oldest first.
SELECT status, changed_at FROM status_changes WHERE posting_id = ? ORDER BY id;

-- name: GetTrackedPosting :one
SELECT * FROM postings WHERE id = ? AND shortlisted_at IS NOT NULL;

-- name: GetPostingVersion :one
SELECT * FROM posting_versions WHERE id = ? AND posting_id = ?;

-- name: SetTrackedStatus :execrows
-- A new status clears a dismissed no-response suggestion.
UPDATE postings
SET status = ?, status_changed_at = ?, no_response_dismissed_at = NULL
WHERE id = ? AND shortlisted_at IS NOT NULL;

-- name: DismissNoResponse :execrows
UPDATE postings SET no_response_dismissed_at = ?
WHERE id = ? AND shortlisted_at IS NOT NULL;

-- name: UntrackPosting :execrows
-- Takes a posting out of the tracker; the rules then judge it again.
UPDATE postings
SET status = 'found', shortlisted_at = NULL, snapshot_version_id = NULL,
    status_changed_at = NULL, no_response_dismissed_at = NULL
WHERE id = ? AND shortlisted_at IS NOT NULL;

-- name: DeleteStatusChanges :exec
DELETE FROM status_changes WHERE posting_id = ?;

-- name: CountTrackedByStatus :many
SELECT status, count(*) AS n FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
GROUP BY status;

-- The tracker list, one query per sort and direction so the ORDER BY is
-- fixed SQL. An empty status lists every tracked job. The status rank
-- follows services.TrackerStatuses.

-- name: ListTrackedUpdatedDesc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY status_changed_at DESC, id DESC;

-- name: ListTrackedUpdatedAsc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY status_changed_at ASC, id ASC;

-- name: ListTrackedStatusAsc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY CASE status
           WHEN 'shortlisted' THEN 0 WHEN 'ready' THEN 1 WHEN 'applied' THEN 2
           WHEN 'interviewing' THEN 3 WHEN 'rejected' THEN 4 WHEN 'offer' THEN 5
           WHEN 'no_response' THEN 6 ELSE 7 END ASC,
         status_changed_at DESC, id DESC;

-- name: ListTrackedStatusDesc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY CASE status
           WHEN 'shortlisted' THEN 0 WHEN 'ready' THEN 1 WHEN 'applied' THEN 2
           WHEN 'interviewing' THEN 3 WHEN 'rejected' THEN 4 WHEN 'offer' THEN 5
           WHEN 'no_response' THEN 6 ELSE 7 END DESC,
         status_changed_at ASC, id ASC;

-- name: ListTrackedCompanyAsc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY company COLLATE NOCASE ASC, status_changed_at DESC, id DESC;

-- name: ListTrackedCompanyDesc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY company COLLATE NOCASE DESC, status_changed_at ASC, id ASC;

-- name: ListTrackedTitleAsc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY title COLLATE NOCASE ASC, status_changed_at DESC, id DESC;

-- name: ListTrackedTitleDesc :many
SELECT * FROM postings
WHERE shortlisted_at IS NOT NULL AND duplicate_of IS NULL
  AND (CAST(sqlc.arg(status) AS TEXT) = '' OR status = CAST(sqlc.arg(status) AS TEXT))
ORDER BY title COLLATE NOCASE DESC, status_changed_at ASC, id ASC;
