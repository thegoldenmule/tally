-- name: StartWorktreeLink :exec
INSERT INTO worktree_links(seq, worktree_repo_id, main_repo_id, checkout_root, valid_from)
VALUES (?, ?, ?, ?, ?);

-- name: EndWorktreeLink :exec
UPDATE worktree_links SET valid_until = ?
WHERE worktree_repo_id = ? AND valid_until = '';

-- name: CurrentWorktreeLinks :many
SELECT * FROM worktree_links WHERE valid_until = '' ORDER BY worktree_repo_id;

-- name: WorktreeLinksBetween :many
SELECT * FROM worktree_links
WHERE valid_from < sqlc.arg(to_at) AND (valid_until = '' OR valid_until > sqlc.arg(from_at))
ORDER BY worktree_repo_id, valid_from, seq;
