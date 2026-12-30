-- name: InsertTabReplacement :exec
INSERT INTO tab_replacements (owner_user_id, old_tab_id, new_tab_id, worker_id)
VALUES (sqlc.arg(owner_user_id), sqlc.arg(old_tab_id), sqlc.arg(new_tab_id), sqlc.arg(worker_id));

-- name: GetTabReplacement :one
SELECT new_tab_id, worker_id FROM tab_replacements
WHERE owner_user_id = sqlc.arg(owner_user_id) AND old_tab_id = sqlc.arg(old_tab_id);

-- name: DeleteExpiredTabReplacements :execrows
DELETE FROM tab_replacements WHERE created_at < sqlc.arg(cutoff);
