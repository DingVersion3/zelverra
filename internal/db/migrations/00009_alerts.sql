-- +goose Up

-- Email alert settings: one row, id 1, made on the first save. The app
-- password is never here; it is in the credential store, and
-- has_password says one was saved. preset_id is empty until an account is
-- saved.
CREATE TABLE alert_settings (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    enabled       INTEGER NOT NULL DEFAULT 0,
    preset_id     TEXT    NOT NULL DEFAULT '',
    host          TEXT    NOT NULL DEFAULT '',
    port          INTEGER NOT NULL DEFAULT 0,
    security      TEXT    NOT NULL DEFAULT '',
    username      TEXT    NOT NULL DEFAULT '',
    to_address    TEXT    NOT NULL DEFAULT '',
    has_password  INTEGER NOT NULL DEFAULT 0,
    -- The daily digest's local time, "HH:MM".
    digest_time   TEXT    NOT NULL DEFAULT '08:00',
    -- When alerts were last turned on: nothing found before is sent.
    on_since      TEXT,
    -- When the last alert or test email went out.
    last_sent_at  TEXT,
    -- The last failed send in plain words; empty once a send works.
    last_error    TEXT    NOT NULL DEFAULT '',
    -- The start of the next digest's window: when the last digest read
    -- its postings (sent or skipped as empty).
    digest_since  TEXT,
    -- The scheduled time of the last digest tried, and whether that try
    -- failed (then it is tried again at the next start).
    digest_slot   TEXT,
    digest_failed INTEGER NOT NULL DEFAULT 0
);

-- Postings an alert was sent for, so none is sent twice. kind is instant
-- or digest. state is sent, or pending: an instant alert that could not
-- be sent yet, tried again at the next digest or start.
CREATE TABLE alerts_sent (
    posting_id INTEGER PRIMARY KEY REFERENCES postings (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('instant', 'digest')),
    state      TEXT NOT NULL CHECK (state IN ('sent', 'pending')),
    at         TEXT NOT NULL
);
CREATE INDEX alerts_sent_state ON alerts_sent (state);

-- +goose Down
DROP INDEX alerts_sent_state;
DROP TABLE alerts_sent;
DROP TABLE alert_settings;
