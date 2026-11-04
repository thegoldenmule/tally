-- WP P5-perf: queries for the performance work (PLAN.md section 15.3
-- Phase 5 item 5).

-- name: LastTurnFact :one
-- The latest fact of one turn key by (at, event_id), the order the turns
-- projector derives rows in. The turn_facts_turn index answers it.
SELECT at, event_id FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id)
ORDER BY at DESC, event_id DESC
LIMIT 1;
