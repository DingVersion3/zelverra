-- +goose Up
-- Times are UTC text in the form 2006-01-02T15:04:05.000Z, so they sort as text.

-- Every place postings come from: a company board, an aggregator search, a
-- feed, or the manual-link source. Keys and other secrets for a source live
-- in the OS credential store, never here.
CREATE TABLE sources (
    id                   INTEGER PRIMARY KEY,
    kind                 TEXT    NOT NULL,
    name                 TEXT    NOT NULL,
    enabled              INTEGER NOT NULL DEFAULT 1,
    -- JSON object of the adapter's settings: board token, feed URL, search terms.
    config               TEXT    NOT NULL DEFAULT '{}',
    created_at           TEXT    NOT NULL,
    -- Scheduling: when the poller should next run this source, and how many
    -- runs in a row have failed (drives the backoff).
    next_run_at          TEXT,
    consecutive_failures INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX sources_kind_config ON sources (kind, config);

-- One row per poll. The latest row per source drives its health and the
-- failure banner.
CREATE TABLE source_runs (
    id               INTEGER PRIMARY KEY,
    source_id        INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    started_at       TEXT    NOT NULL,
    finished_at      TEXT    NOT NULL,
    ok               INTEGER NOT NULL,
    error            TEXT    NOT NULL DEFAULT '',
    fetched          INTEGER NOT NULL DEFAULT 0,
    new_postings     INTEGER NOT NULL DEFAULT 0,
    changed_postings INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX source_runs_latest ON source_runs (source_id, id DESC);

-- One row per job. A posting keeps its row for life: edits, closes and
-- reopens are recorded in posting_versions, never overwritten.
CREATE TABLE postings (
    id            INTEGER PRIMARY KEY,
    -- The source that last returned it. Removing a source keeps its postings.
    source_id     INTEGER REFERENCES sources (id) ON DELETE SET NULL,
    -- Stable identity across polls: "<kind>:<board>:<job id>" or "link:<url>".
    external_key  TEXT    NOT NULL UNIQUE,
    company       TEXT    NOT NULL,
    title         TEXT    NOT NULL,
    locations     TEXT    NOT NULL DEFAULT '[]', -- JSON array of strings
    work_modes    TEXT    NOT NULL DEFAULT '[]', -- JSON array: remote, hybrid, onsite
    salary        TEXT    NOT NULL DEFAULT '',
    url           TEXT    NOT NULL,
    apply_url     TEXT    NOT NULL DEFAULT '',
    status        TEXT    NOT NULL DEFAULT 'found',
    content_hash  TEXT    NOT NULL,
    -- Set when the same content was already stored from another source; the
    -- duplicate is hidden from lists.
    duplicate_of  INTEGER REFERENCES postings (id) ON DELETE SET NULL,
    posted_at     TEXT,
    first_seen_at TEXT    NOT NULL,
    last_seen_at  TEXT    NOT NULL,
    closed_at     TEXT
);
CREATE INDEX postings_content_hash ON postings (content_hash);
CREATE INDEX postings_source ON postings (source_id);
CREATE INDEX postings_first_seen ON postings (first_seen_at);

-- The history of each posting: first seen, edited, closed, reopened. Each row
-- keeps the full text as it was, so a snapshot survives the posting being
-- taken down.
CREATE TABLE posting_versions (
    id           INTEGER PRIMARY KEY,
    posting_id   INTEGER NOT NULL REFERENCES postings (id) ON DELETE CASCADE,
    kind         TEXT    NOT NULL,
    content_hash TEXT    NOT NULL,
    title        TEXT    NOT NULL,
    description  TEXT    NOT NULL,
    seen_at      TEXT    NOT NULL
);
CREATE INDEX posting_versions_posting ON posting_versions (posting_id, id);

-- +goose Down
DROP TABLE posting_versions;
DROP TABLE postings;
DROP TABLE source_runs;
DROP TABLE sources;
