-- +goose Up
CREATE TABLE repo_worktrees (
  checkout_root TEXT PRIMARY KEY,
  common_root   TEXT NOT NULL
);

-- +goose Down
DROP TABLE repo_worktrees;
