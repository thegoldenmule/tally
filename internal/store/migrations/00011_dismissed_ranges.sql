-- Sticky dismissals: dismissed_proposals keeps the time and project of each
-- dismissed proposal (proposal.dismissed ranges), so the engine can keep
-- that project's suggestions out of that time after the proposal's range
-- changes.
-- Rows from events without ranges keep '' and match by id only.

-- +goose Up
ALTER TABLE dismissed_proposals ADD COLUMN start_at TEXT NOT NULL DEFAULT '';
ALTER TABLE dismissed_proposals ADD COLUMN end_at   TEXT NOT NULL DEFAULT '';
ALTER TABLE dismissed_proposals ADD COLUMN project_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE dismissed_proposals DROP COLUMN project_id;
ALTER TABLE dismissed_proposals DROP COLUMN end_at;
ALTER TABLE dismissed_proposals DROP COLUMN start_at;
