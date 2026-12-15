-- +goose Up
-- The user's filters. Each row is one word or place the user added; the
-- kinds are listed in internal/rules. Answer rules (saved from the review
-- queue) arrive in phase 5 with kind 'answer'.
CREATE TABLE rules (
    id         INTEGER PRIMARY KEY,
    kind       TEXT NOT NULL,
    value      TEXT NOT NULL,
    norm_value TEXT NOT NULL, -- lower-cased, spaces collapsed: one rule per kind and value
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (kind, norm_value)
);

-- Companies the user picked: Tier 1 or blocked. A company is on one list
-- at most. The big-company list ships with the app and is not stored here.
CREATE TABLE companies (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    norm_name  TEXT NOT NULL UNIQUE,
    list       TEXT NOT NULL CHECK (list IN ('tier1', 'blocked')),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- What the rules decided about each posting: its company tier, and why it
-- was filtered out (empty when it passed).
ALTER TABLE postings ADD COLUMN tier TEXT NOT NULL DEFAULT 'midsize_small';
ALTER TABLE postings ADD COLUMN filter_code TEXT NOT NULL DEFAULT '';
ALTER TABLE postings ADD COLUMN filter_rule_id INTEGER; -- the rule that filtered it, if one did
ALTER TABLE postings ADD COLUMN filter_detail TEXT NOT NULL DEFAULT ''; -- the word or level that matched
CREATE INDEX postings_tier ON postings (tier);

-- +goose Down
DROP INDEX postings_tier;
ALTER TABLE postings DROP COLUMN filter_detail;
ALTER TABLE postings DROP COLUMN filter_rule_id;
ALTER TABLE postings DROP COLUMN filter_code;
ALTER TABLE postings DROP COLUMN tier;
DROP TABLE companies;
DROP TABLE rules;
