-- name: ListFactEntries :many
SELECT * FROM fact_entries ORDER BY section, position, id;

-- name: GetFactEntry :one
SELECT * FROM fact_entries WHERE id = ? AND section = ?;

-- name: CreateFactEntry :one
INSERT INTO fact_entries (section, position, data, updated_at)
VALUES (sqlc.arg(section), sqlc.arg(position), sqlc.arg(data), sqlc.arg(updated_at))
RETURNING *;

-- name: NextFactPosition :one
SELECT CAST(COALESCE(MAX(f.position), 0) + 1 AS INTEGER) FROM fact_entries AS f WHERE f.section = ?;

-- name: UpdateFactEntry :execrows
UPDATE fact_entries SET data = ?, updated_at = ? WHERE id = ? AND section = ?;

-- name: DeleteFactEntry :execrows
DELETE FROM fact_entries WHERE id = ? AND section = ?;

-- name: DeleteAllFactEntries :exec
DELETE FROM fact_entries;

-- name: ListPersonalFiles :many
SELECT id, kind, name, format, size, text_found, imported_at FROM personal_files ORDER BY id;

-- name: ListPersonalFileTexts :many
SELECT id, kind, text, text_found FROM personal_files ORDER BY id;

-- name: CreatePersonalFile :one
INSERT INTO personal_files (kind, name, format, size, content, text, text_found, imported_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: DeletePersonalFile :execrows
DELETE FROM personal_files WHERE id = ?;

-- name: GetImportReading :one
SELECT * FROM import_reading WHERE id = 1;

-- name: SaveImportReading :exec
INSERT INTO import_reading (id, state, error, draft, model, updated_at)
VALUES (1, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET state = excluded.state, error = excluded.error,
    draft = excluded.draft, model = excluded.model, updated_at = excluded.updated_at;

-- name: ListCloudConsent :many
SELECT * FROM cloud_consent ORDER BY fingerprint;

-- name: AddCloudConsent :exec
INSERT INTO cloud_consent (fingerprint, given_at) VALUES (?, ?)
ON CONFLICT (fingerprint) DO UPDATE SET given_at = excluded.given_at;

-- name: DeleteAllCloudConsent :exec
DELETE FROM cloud_consent;

-- name: DeleteAllPersonalFiles :exec
DELETE FROM personal_files;

-- name: DeleteImportReading :exec
DELETE FROM import_reading;

-- name: DeleteSetting :exec
DELETE FROM settings WHERE key = ?;
