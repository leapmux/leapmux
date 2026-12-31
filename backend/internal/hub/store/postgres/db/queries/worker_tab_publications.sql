-- name: GetWorkerTabPublication :one
SELECT request_hash, receipt_kind, response_payload FROM worker_tab_publications
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id) AND tab_id = sqlc.arg(tab_id);

-- name: InsertWorkerTabPublication :exec
INSERT INTO worker_tab_publications(user_id, worker_id, tab_id, request_hash, receipt_kind, response_payload)
VALUES(sqlc.arg(user_id), sqlc.arg(worker_id), sqlc.arg(tab_id), sqlc.arg(request_hash), sqlc.arg(receipt_kind), sqlc.arg(response_payload));

-- name: GetWorkerTabPublicationByTabID :one
SELECT worker_id, request_hash, receipt_kind, response_payload FROM worker_tab_publications
WHERE user_id = sqlc.arg(user_id) AND tab_id = sqlc.arg(tab_id);

-- name: ListWorkerTabPublicationsByTabIDs :many
SELECT tab_id, worker_id, request_hash, receipt_kind, response_payload FROM worker_tab_publications
WHERE user_id = sqlc.arg(user_id) AND tab_id = ANY(sqlc.arg(tab_ids)::TEXT[]);

-- name: ListRetiredWorkerTabPublicationIDs :many
SELECT p.tab_id FROM worker_tab_publications p
WHERE p.user_id = sqlc.arg(user_id) AND p.worker_id = sqlc.arg(worker_id)
  AND p.receipt_kind = 0
  AND NOT EXISTS (SELECT 1 FROM layout_tabs t WHERE t.user_id = p.user_id AND t.tab_id = p.tab_id);

-- name: DeleteRetiredWorkerTabPublications :exec
-- A live tab keeps its receipt, whatever the caller lists.
DELETE FROM worker_tab_publications
WHERE worker_tab_publications.user_id = sqlc.arg(user_id)
  AND worker_tab_publications.worker_id = sqlc.arg(worker_id)
  AND worker_tab_publications.receipt_kind = 0
  AND worker_tab_publications.tab_id = ANY(sqlc.arg(tab_ids)::TEXT[])
  AND NOT EXISTS (
    SELECT 1 FROM layout_tabs t
    WHERE t.user_id = worker_tab_publications.user_id AND t.tab_id = worker_tab_publications.tab_id
  );

-- name: DeleteExpiredRetiredReplacementReceipts :execrows
-- NOTE: Use CTE + USING on primary key columns (not ctid or LIMIT in subquery)
-- for CockroachDB and YugabyteDB compatibility.
WITH to_delete AS (
    SELECT p.user_id, p.worker_id, p.tab_id FROM worker_tab_publications p
    WHERE p.receipt_kind = 1
      AND p.created_at < sqlc.arg(cutoff)
      AND NOT EXISTS (SELECT 1 FROM layout_tabs t WHERE t.user_id = p.user_id AND t.tab_id = p.tab_id)
    ORDER BY p.created_at, p.user_id, p.worker_id, p.tab_id
    LIMIT sqlc.arg(batch_limit)
)
DELETE FROM worker_tab_publications t
USING to_delete d
WHERE t.user_id = d.user_id
  AND t.worker_id = d.worker_id
  AND t.tab_id = d.tab_id;
