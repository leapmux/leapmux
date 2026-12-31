-- name: ListSearchDirtyBatch :many
SELECT ticket, kind, source_id
FROM search_dirty
ORDER BY ticket ASC
LIMIT sqlc.arg(limit_count);

-- name: ListAllSearchDirtyIDsByKind :many
SELECT source_id
FROM search_dirty
WHERE kind = sqlc.arg(kind)
ORDER BY ticket ASC;

-- name: DeleteSearchDirtyIfTicketMatches :exec
DELETE FROM search_dirty
WHERE kind = sqlc.arg(kind)
  AND source_id = sqlc.arg(source_id)
  AND ticket = sqlc.arg(ticket);

-- name: CountSearchDirty :one
SELECT COUNT(*) AS count
FROM search_dirty;

-- name: ClearSearchDirty :exec
DELETE FROM search_dirty;
