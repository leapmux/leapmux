-- name: ListMemoryBranchTips :many
SELECT * FROM memory_branch_tips
WHERE owner_user_id = sqlc.arg(owner_user_id)
ORDER BY git_dir, branch, entry_commit, before_first_commit;

-- name: PutMemoryBranchTip :exec
INSERT INTO memory_branch_tips (owner_user_id, git_dir, branch, entry_commit, before_first_commit, tip, missed_base)
VALUES (sqlc.arg(owner_user_id), sqlc.arg(git_dir), sqlc.arg(branch), sqlc.arg(entry_commit), sqlc.arg(before_first_commit), sqlc.arg(tip), sqlc.arg(missed_base))
ON CONFLICT (owner_user_id, git_dir, branch, entry_commit, before_first_commit) DO UPDATE SET tip = excluded.tip, missed_base = excluded.missed_base;

-- name: DeleteMemoryBranchTip :exec
DELETE FROM memory_branch_tips
WHERE owner_user_id = sqlc.arg(owner_user_id) AND git_dir = sqlc.arg(git_dir) AND branch = sqlc.arg(branch) AND entry_commit = sqlc.arg(entry_commit)
  AND before_first_commit = sqlc.arg(before_first_commit);
