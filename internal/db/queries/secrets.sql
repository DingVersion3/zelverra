-- name: GetFallbackSecret :one
SELECT nonce, ciphertext FROM secret_fallback WHERE name = ?;

-- name: UpsertFallbackSecret :exec
INSERT INTO secret_fallback (name, nonce, ciphertext)
VALUES (?, ?, ?)
ON CONFLICT (name) DO UPDATE
SET nonce = excluded.nonce,
    ciphertext = excluded.ciphertext,
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now');

-- name: DeleteFallbackSecret :exec
DELETE FROM secret_fallback WHERE name = ?;

-- name: DeleteAllFallbackSecrets :exec
DELETE FROM secret_fallback;
