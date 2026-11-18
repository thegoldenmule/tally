-- name: StartWorktreeLink :exec
INSERT INTO worktree_links(seq, worktree_repo_id, main_repo_id, checkout_root, valid_from)
VALUES (?, ?, ?, ?, ?);

-- name: EndWorktreeLink :exec
UPDATE worktree_links SET valid_until = ?
WHERE worktree_repo_id = ? AND valid_until = '';

-- name: CurrentWorktreeLinks :many
SELECT worktree_links.*, CAST(coalesce(json_extract(events.data, '$.main_root'), '') AS TEXT) AS main_root
FROM worktree_links JOIN events USING (seq) WHERE valid_until = '' ORDER BY worktree_repo_id;

-- name: WorktreeLinksBetween :many
SELECT worktree_links.*, CAST(coalesce(json_extract(events.data, '$.main_root'), '') AS TEXT) AS main_root
FROM worktree_links JOIN events USING (seq)
WHERE valid_from < sqlc.arg(to_at) AND (valid_until = '' OR valid_until > sqlc.arg(from_at))
ORDER BY worktree_repo_id, valid_from, seq;
