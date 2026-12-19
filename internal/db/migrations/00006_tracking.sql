-- +goose Up
-- Review queue answers are rules of kind 'answer': field is the fact
-- (seniority, years_required, stack, work_modes, locations, salary, other),
-- value the phrase as quoted, and answer 'fine' or 'rules_out'. norm_value
-- is "<field>:<normalized phrase>", so a phrase is answered once per fact.
ALTER TABLE rules ADD COLUMN field TEXT NOT NULL DEFAULT '';
ALTER TABLE rules ADD COLUMN answer TEXT NOT NULL DEFAULT '';

-- Questions the user skipped. A skip holds for the posting's text at the
-- time; when the text changes the question is asked again.
CREATE TABLE review_skips (
    posting_id   INTEGER NOT NULL REFERENCES postings (id) ON DELETE CASCADE,
    field        TEXT    NOT NULL,
    norm_phrase  TEXT    NOT NULL,
    content_hash TEXT    NOT NULL,
    created_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (posting_id, field, norm_phrase)
);

-- The tracker. A posting is tracked once it is shortlisted; its status is
-- postings.status. The snapshot is the posting_versions row current when it
-- was shortlisted (no foreign key, so the down migration can drop it;
-- versions are deleted only with their posting).
ALTER TABLE postings ADD COLUMN shortlisted_at TEXT;
ALTER TABLE postings ADD COLUMN snapshot_version_id INTEGER;
ALTER TABLE postings ADD COLUMN status_changed_at TEXT;
ALTER TABLE postings ADD COLUMN no_response_dismissed_at TEXT;

-- Every status change of a tracked job, oldest first by id.
CREATE TABLE status_changes (
    id         INTEGER PRIMARY KEY,
    posting_id INTEGER NOT NULL REFERENCES postings (id) ON DELETE CASCADE,
    status     TEXT    NOT NULL,
    changed_at TEXT    NOT NULL
);
CREATE INDEX status_changes_posting ON status_changes (posting_id, id);

-- Postings shortlisted before the tracker existed: when they were
-- shortlisted is unknown, so use when they were last seen, and snapshot
-- their latest version.
UPDATE postings
SET shortlisted_at = last_seen_at,
    status_changed_at = last_seen_at,
    snapshot_version_id = (SELECT max(v.id) FROM posting_versions v WHERE v.posting_id = postings.id)
WHERE status IN ('shortlisted', 'ready', 'applied', 'interviewing', 'rejected', 'offer', 'no_response');
INSERT INTO status_changes (posting_id, status, changed_at)
SELECT id, 'shortlisted', shortlisted_at FROM postings WHERE shortlisted_at IS NOT NULL ORDER BY id;

-- +goose Down
DROP INDEX status_changes_posting;
DROP TABLE status_changes;
ALTER TABLE postings DROP COLUMN no_response_dismissed_at;
ALTER TABLE postings DROP COLUMN status_changed_at;
ALTER TABLE postings DROP COLUMN snapshot_version_id;
ALTER TABLE postings DROP COLUMN shortlisted_at;
DROP TABLE review_skips;
ALTER TABLE rules DROP COLUMN answer;
ALTER TABLE rules DROP COLUMN field;
