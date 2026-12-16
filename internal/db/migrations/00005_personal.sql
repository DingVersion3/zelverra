-- +goose Up

-- Personal data. Every column that could hold the user's details is sealed
-- with the vault (AES-256-GCM, key in the OS credential store): data,
-- name, content, text and draft below are ciphertext, never plain text.

-- The fact bank: one row per entry. section is contact (a single row),
-- experience, education, project or skill; data is the entry as sealed
-- JSON.
CREATE TABLE fact_entries (
    id         INTEGER PRIMARY KEY,
    section    TEXT    NOT NULL,
    position   INTEGER NOT NULL,
    data       BLOB    NOT NULL,
    updated_at TEXT    NOT NULL
);
CREATE INDEX fact_entries_section ON fact_entries (section, position);

-- Imported resumes and cover letters: the file as imported and the plain
-- text pulled out of it.
CREATE TABLE personal_files (
    id          INTEGER PRIMARY KEY,
    kind        TEXT    NOT NULL, -- resume | cover_letter
    name        BLOB    NOT NULL,
    format      TEXT    NOT NULL, -- pdf | docx | text
    size        INTEGER NOT NULL,
    content     BLOB    NOT NULL,
    text        BLOB    NOT NULL,
    text_found  INTEGER NOT NULL,
    imported_at TEXT    NOT NULL
);

-- Where the AI reading of the imported files stands: one row. draft is the
-- sealed JSON a model read, waiting for the user to confirm.
CREATE TABLE import_reading (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    state      TEXT    NOT NULL,
    error      TEXT    NOT NULL DEFAULT '',
    draft      BLOB,
    model      TEXT    NOT NULL DEFAULT '',
    updated_at TEXT    NOT NULL
);

-- Cloud models the user agreed may receive personal data, by fingerprint
-- (adapter|origin|model). A slot moved to another server or model is no
-- longer covered.
CREATE TABLE cloud_consent (
    fingerprint TEXT PRIMARY KEY,
    given_at    TEXT NOT NULL
);

-- +goose Down
DROP TABLE cloud_consent;
DROP TABLE import_reading;
DROP TABLE personal_files;
DROP TABLE fact_entries;
