-- +goose Up
-- A third kind of alert record: held. An instant alert over the hourly
-- cap is held for the next digest instead of being sent on its own.
-- SQLite can't change a CHECK, so the table is rebuilt.
CREATE TABLE alerts_sent_new (
    posting_id INTEGER PRIMARY KEY REFERENCES postings (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('instant', 'digest', 'held')),
    state      TEXT NOT NULL CHECK (state IN ('sent', 'pending')),
    at         TEXT NOT NULL
);
INSERT INTO alerts_sent_new (posting_id, kind, state, at)
SELECT posting_id, kind, state, at FROM alerts_sent;
DROP INDEX alerts_sent_state;
DROP TABLE alerts_sent;
ALTER TABLE alerts_sent_new RENAME TO alerts_sent;
CREATE INDEX alerts_sent_state ON alerts_sent (state);

-- +goose Down
DELETE FROM alerts_sent WHERE kind = 'held';
CREATE TABLE alerts_sent_old (
    posting_id INTEGER PRIMARY KEY REFERENCES postings (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('instant', 'digest')),
    state      TEXT NOT NULL CHECK (state IN ('sent', 'pending')),
    at         TEXT NOT NULL
);
INSERT INTO alerts_sent_old (posting_id, kind, state, at)
SELECT posting_id, kind, state, at FROM alerts_sent;
DROP INDEX alerts_sent_state;
DROP TABLE alerts_sent;
ALTER TABLE alerts_sent_old RENAME TO alerts_sent;
CREATE INDEX alerts_sent_state ON alerts_sent (state);
