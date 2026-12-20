-- +goose Up

-- 1 marks the AI slot the local model fills. The Local model screen
-- creates, moves and removes it; the AI providers screen cannot edit or
-- remove it. There is at most one.
ALTER TABLE provider_slots ADD COLUMN managed INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE provider_slots DROP COLUMN managed;
