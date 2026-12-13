-- +goose Up
-- Non-personal app settings: thresholds, windows, theme.
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Secrets land here only when the operating system has no credential store
-- (for example Linux without a Secret Service). Values are AES-256-GCM
-- encrypted; never store plain text here.
CREATE TABLE secret_fallback (
    name       TEXT PRIMARY KEY,
    nonce      BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- +goose Down
DROP TABLE secret_fallback;
DROP TABLE settings;
