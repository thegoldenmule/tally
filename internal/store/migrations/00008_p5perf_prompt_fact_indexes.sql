-- WP P5-perf: the turns projector looks turn facts up by session and time,
-- and by prompt id, only for prompt facts (hook UserPromptSubmit and
-- backfilled transcript prompts, a few percent of the facts). The full
-- indexes from 00006_k_sources made every heartbeat insert maintain two
-- more B-trees; partial indexes over the prompt facts answer the same
-- lookups (queries/p5perf.sql repeats the IN predicate so the planner can
-- use them).

-- +goose Up
DROP INDEX turn_facts_kind_at;
DROP INDEX turn_facts_prompt;
CREATE INDEX turn_facts_prompt_near ON turn_facts(session_id, hook_event, at)
  WHERE hook_event IN ('UserPromptSubmit', 'transcript.prompt');
CREATE INDEX turn_facts_prompt_id ON turn_facts(prompt_id)
  WHERE hook_event IN ('UserPromptSubmit', 'transcript.prompt');

-- +goose Down
DROP INDEX turn_facts_prompt_id;
DROP INDEX turn_facts_prompt_near;
CREATE INDEX turn_facts_kind_at ON turn_facts(session_id, hook_event, at);
CREATE INDEX turn_facts_prompt ON turn_facts(prompt_id);
