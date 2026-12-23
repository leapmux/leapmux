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
WHERE user_id = sqlc.arg(user_id) AND tab_id IN (sqlc.slice('tab_ids'));

-- name: DeleteOrphanedWorkerTabPublications :execresult
DELETE FROM worker_tab_publications
WHERE worker_tab_publications.created_at < sqlc.arg(cutoff)
  AND NOT EXISTS (
    SELECT 1 FROM layout_tabs t
    WHERE t.user_id = worker_tab_publications.user_id AND t.tab_id = worker_tab_publications.tab_id
  )
ORDER BY worker_tab_publications.created_at ASC, worker_tab_publications.user_id ASC, worker_tab_publications.tab_id ASC
LIMIT 1000;
