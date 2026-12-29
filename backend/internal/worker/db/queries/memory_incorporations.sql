-- name: AddMemoryIncorporation :exec
INSERT INTO memory_incorporations (task_id, owner_user_id, entry_id, created_at)
VALUES (?, ?, ?, ?);

-- name: HasMemoryIncorporation :one
SELECT EXISTS (
    SELECT 1 FROM memory_incorporations
    WHERE task_id = ? AND owner_user_id = ? AND entry_id = ?
);

-- name: DeleteMemoryIncorporationsBefore :execresult
DELETE FROM memory_incorporations WHERE created_at < ?;
