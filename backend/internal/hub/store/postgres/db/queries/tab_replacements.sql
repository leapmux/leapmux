-- name: InsertTabReplacement :exec
INSERT INTO tab_replacements (owner_user_id, old_tab_id, new_tab_id, worker_id)
VALUES (sqlc.arg(owner_user_id), sqlc.arg(old_tab_id), sqlc.arg(new_tab_id), sqlc.arg(worker_id));

-- name: GetTabReplacement :one
SELECT new_tab_id, worker_id FROM tab_replacements
WHERE owner_user_id = sqlc.arg(owner_user_id) AND old_tab_id = sqlc.arg(old_tab_id);

-- name: ListTabReplacementsByOldIDs :many
SELECT old_tab_id, new_tab_id, worker_id FROM tab_replacements
WHERE owner_user_id = sqlc.arg(owner_user_id) AND old_tab_id = ANY(sqlc.arg(old_tab_ids)::TEXT[]);

-- name: DeleteExpiredTabReplacements :execrows
-- NOTE: Use CTE + USING on primary key columns (not ctid or LIMIT in subquery)
-- for CockroachDB and YugabyteDB compatibility.
WITH to_delete AS (
    SELECT r.owner_user_id, r.old_tab_id FROM tab_replacements r
    WHERE r.created_at < sqlc.arg(cutoff)
    ORDER BY r.created_at, r.owner_user_id, r.old_tab_id
    LIMIT sqlc.arg(batch_limit)
)
DELETE FROM tab_replacements t
USING to_delete d
WHERE t.owner_user_id = d.owner_user_id
  AND t.old_tab_id = d.old_tab_id;
