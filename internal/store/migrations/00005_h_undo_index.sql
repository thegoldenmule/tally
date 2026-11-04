-- WP H: indexes for undo/redo (PLAN.md section 8.2, section 9 POST /api/undo,
-- /api/redo). Undo and redo read the events of one user action by its
-- correlation id, and the undo/redo applications of that action, whose
-- events carry the action's correlation id as causation_id. Both are
-- partial: sensor events (the bulk of the log) have neither.

-- +goose Up
CREATE INDEX events_correlation ON events(correlation_id) WHERE correlation_id IS NOT NULL;
CREATE INDEX events_causation ON events(causation_id) WHERE causation_id IS NOT NULL;

-- +goose Down
DROP INDEX events_causation;
DROP INDEX events_correlation;
