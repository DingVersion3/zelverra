-- +goose Up
-- Ghost scoring. Each signal adds points; a posting is flagged at 60 or
-- more. ghost_score is the sum of its ghost_signals; ghost_flagged_at is
-- when it crossed the line, and ghost_cleared_at is when the user
-- un-flagged it: a cleared posting stays un-flagged.
ALTER TABLE postings ADD COLUMN ghost_score INTEGER NOT NULL DEFAULT 0;
ALTER TABLE postings ADD COLUMN ghost_flagged_at TEXT;
ALTER TABLE postings ADD COLUMN ghost_cleared_at TEXT;

-- The signals behind a posting's ghost score. kind is age, repost,
-- no_response_comeback or year_round. detail is plain words the app
-- writes, never text from the posting. related_posting_id is the earlier
-- posting a repost or comeback points to.
CREATE TABLE ghost_signals (
    id                 INTEGER PRIMARY KEY,
    posting_id         INTEGER NOT NULL REFERENCES postings (id) ON DELETE CASCADE,
    kind               TEXT    NOT NULL,
    points             INTEGER NOT NULL,
    detail             TEXT    NOT NULL DEFAULT '',
    related_posting_id INTEGER REFERENCES postings (id) ON DELETE SET NULL,
    created_at         TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX ghost_signals_posting ON ghost_signals (posting_id);

-- Evergreen phrases found in a posting's title and text, from the app's
-- fixed list. content_hash is the version they were found in.
CREATE TABLE evergreen_signals (
    id           INTEGER PRIMARY KEY,
    posting_id   INTEGER NOT NULL REFERENCES postings (id) ON DELETE CASCADE,
    phrase       TEXT    NOT NULL,
    content_hash TEXT    NOT NULL,
    created_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX evergreen_signals_posting ON evergreen_signals (posting_id);

-- +goose Down
DROP INDEX evergreen_signals_posting;
DROP TABLE evergreen_signals;
DROP INDEX ghost_signals_posting;
DROP TABLE ghost_signals;
ALTER TABLE postings DROP COLUMN ghost_cleared_at;
ALTER TABLE postings DROP COLUMN ghost_flagged_at;
ALTER TABLE postings DROP COLUMN ghost_score;
