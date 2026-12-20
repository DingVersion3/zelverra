-- name: ListSlots :many
SELECT * FROM provider_slots ORDER BY rank;

-- name: GetSlot :one
SELECT * FROM provider_slots WHERE id = ?;

-- name: CreateSlot :one
-- New slots go to the bottom of the list.
INSERT INTO provider_slots (rank, adapter, base_url, model, created_at)
VALUES ((SELECT COALESCE(MAX(rank), 0) + 1 FROM provider_slots), ?, ?, ?, ?)
RETURNING *;

-- name: UpdateSlotSettings :exec
-- New settings need a new check-set run.
UPDATE provider_slots
SET adapter = ?, base_url = ?, model = ?,
    check_state = 'untested', check_score = NULL, checked_at = NULL
WHERE id = ?;

-- name: DeleteSlot :exec
DELETE FROM provider_slots WHERE id = ?;

-- name: ParkSlotRanks :exec
-- Moves every slot to a unique negative rank, so ranks can be set again one
-- by one without breaking the unique index.
UPDATE provider_slots SET rank = -id;

-- name: SetSlotRank :exec
UPDATE provider_slots SET rank = ? WHERE id = ?;

-- name: SetSlotCheck :exec
UPDATE provider_slots SET check_state = ?, check_score = ?, checked_at = ? WHERE id = ?;

-- name: SetSlotCooldown :exec
UPDATE provider_slots SET cooldown_until = ?, last_error = ? WHERE id = ?;

-- name: SetSlotKeyRefused :exec
UPDATE provider_slots SET key_refused = ?, last_error = ? WHERE id = ?;

-- name: SetSlotLastError :exec
UPDATE provider_slots SET last_error = ? WHERE id = ?;

-- name: ClearSlotError :exec
-- After a slot answers: no cooldown, no error.
UPDATE provider_slots SET cooldown_until = NULL, last_error = '' WHERE id = ?;

-- name: ClearSlotTrouble :exec
-- After an edit: the slot gets a fresh start.
UPDATE provider_slots SET cooldown_until = NULL, key_refused = 0, last_error = '' WHERE id = ?;

-- name: CreateManagedSlot :one
-- The local model's slot. It starts at the bottom; the caller moves it to
-- the top.
INSERT INTO provider_slots (rank, adapter, base_url, model, created_at, managed)
VALUES ((SELECT COALESCE(MAX(rank), 0) + 1 FROM provider_slots), 'openai', ?, ?, ?, 1)
RETURNING *;

-- name: ListManagedSlots :many
SELECT * FROM provider_slots WHERE managed = 1 ORDER BY id;

-- name: SetSlotBaseURL :exec
-- The local model's address changes with its port; its check result stays.
UPDATE provider_slots SET base_url = ? WHERE id = ?;
