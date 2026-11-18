-- +goose Up
DROP TABLE repo_worktrees;
CREATE TABLE repo_worktree_ignores (
  checkout_id TEXT NOT NULL,
  repo_id     TEXT NOT NULL,
  PRIMARY KEY (checkout_id, repo_id)
);
ALTER TABLE turn_facts ADD COLUMN common_root TEXT NOT NULL DEFAULT '';
ALTER TABLE turn_facts ADD COLUMN checkout_id TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE turn_facts DROP COLUMN checkout_id;
ALTER TABLE turn_facts DROP COLUMN common_root;
DROP TABLE repo_worktree_ignores;
CREATE TABLE repo_worktrees (
  checkout_root TEXT PRIMARY KEY,
  common_root   TEXT NOT NULL
);
