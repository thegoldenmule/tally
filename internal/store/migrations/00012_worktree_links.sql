-- +goose Up
CREATE TABLE worktree_links (
  seq INTEGER PRIMARY KEY,
  worktree_repo_id TEXT NOT NULL,
  main_repo_id TEXT NOT NULL,
  checkout_root TEXT NOT NULL,
  valid_from TEXT NOT NULL,
  valid_until TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX worktree_current ON worktree_links(worktree_repo_id) WHERE valid_until = '';

-- +goose Down
DROP TABLE worktree_links;
DELETE FROM projection_checkpoints WHERE name = 'repos';
