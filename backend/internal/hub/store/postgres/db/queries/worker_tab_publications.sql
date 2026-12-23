-- name: GetWorkerTabPublication :one
SELECT request_hash, response_payload FROM worker_tab_publications
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id) AND tab_id = sqlc.arg(tab_id);

-- name: InsertWorkerTabPublication :exec
INSERT INTO worker_tab_publications(user_id, worker_id, tab_id, request_hash, response_payload)
VALUES(sqlc.arg(user_id), sqlc.arg(worker_id), sqlc.arg(tab_id), sqlc.arg(request_hash), sqlc.arg(response_payload));

-- name: GetWorkerTabPublicationByTabID :one
SELECT worker_id, request_hash, response_payload FROM worker_tab_publications
WHERE user_id = sqlc.arg(user_id) AND tab_id = sqlc.arg(tab_id);

-- name: ListWorkerTabPublicationsByTabIDs :many
SELECT tab_id, worker_id, request_hash, response_payload FROM worker_tab_publications
WHERE user_id = sqlc.arg(user_id) AND tab_id = ANY(sqlc.arg(tab_ids)::TEXT[]);

-- name: DeleteOrphanedWorkerTabPublications :execresult
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT p.user_id, p.tab_id
    FROM worker_tab_publications p
    WHERE p.created_at < sqlc.arg(cutoff)
      AND NOT EXISTS (SELECT 1 FROM layout_tabs t WHERE t.user_id = p.user_id AND t.tab_id = p.tab_id)
    LIMIT 1000
)
DELETE FROM worker_tab_publications w
USING to_delete d
WHERE w.user_id = d.user_id AND w.tab_id = d.tab_id;
