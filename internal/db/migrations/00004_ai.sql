-- +goose Up

-- The AI router's ranked slots: one provider and model each. API keys live
-- in the OS credential store under "slot.<id>.api_key", never here.
CREATE TABLE provider_slots (
    id             INTEGER PRIMARY KEY,
    -- Lower ranks are tried first. Unique, kept dense (1, 2, 3, ...).
    rank           INTEGER NOT NULL,
    adapter        TEXT    NOT NULL, -- openai | anthropic
    base_url       TEXT    NOT NULL DEFAULT '',
    model          TEXT    NOT NULL,
    created_at     TEXT    NOT NULL,
    -- The built-in check set: untested, running, passed, failed.
    check_state    TEXT    NOT NULL DEFAULT 'untested',
    check_score    REAL,
    checked_at     TEXT,
    -- Set when the slot hit a limit or failed: the router skips it until then.
    cooldown_until TEXT,
    -- 1 when the provider refused the key: out of rotation until edited.
    key_refused    INTEGER NOT NULL DEFAULT 0,
    last_error     TEXT    NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX provider_slots_rank ON provider_slots (rank);

-- Facts AI extraction read from a posting's text, cached by the text's
-- content hash (posting_versions.content_hash), so the same text is never
-- sent to a model twice. schema_version changes when the extraction prompt
-- or schema does, which makes older rows stale.
CREATE TABLE posting_facts (
    content_hash   TEXT    NOT NULL,
    schema_version INTEGER NOT NULL,
    -- done: facts holds the validated JSON. failed: error says why, and
    -- attempts counts tries so a broken posting is not retried forever.
    state          TEXT    NOT NULL,
    facts          TEXT    NOT NULL DEFAULT '{}',
    error          TEXT    NOT NULL DEFAULT '',
    attempts       INTEGER NOT NULL DEFAULT 0,
    -- Which slot and model answered; the slot may since have been removed.
    slot_id        INTEGER REFERENCES provider_slots (id) ON DELETE SET NULL,
    model          TEXT    NOT NULL DEFAULT '',
    extracted_at   TEXT    NOT NULL,
    PRIMARY KEY (content_hash, schema_version)
);

-- +goose Down
DROP TABLE posting_facts;
DROP TABLE provider_slots;
