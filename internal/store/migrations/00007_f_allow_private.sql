-- CCR K-1 (implemented in WP K1): the per-source private-address opt-in
-- (calendar.source_added/updated allow_private). The calendar projector's
-- schema version 2 rebuilds the table, which fills the column from the log.

-- +goose Up
ALTER TABLE calendar_sources ADD COLUMN allow_private INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE calendar_sources DROP COLUMN allow_private;
