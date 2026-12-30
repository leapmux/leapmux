package sqlutil

import (
	"context"
	"strings"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// WorkspaceLocationOrderTable is the table storing workspace sidebar location order rows.
const WorkspaceLocationOrderTable = "workspace_location_order"

// BulkInsertLocationRanks inserts rows into workspace_location_order in chunked
// multi-row INSERT statements. Each row uses 5 placeholders
// (user_id, workspace_id, worker_id, location_id, ordinal).
func BulkInsertLocationRanks(
	ctx context.Context,
	exec DBExec,
	rows []store.LocationRank,
	chunkRows int,
	mapErr func(error) error,
) error {
	if len(rows) == 0 {
		return nil
	}
	owners := make([]string, len(rows))
	for i, r := range rows {
		owner, ok := userid.OwnerFilter(r.UserID)
		if !ok || r.WorkspaceID == "" || r.WorkerID == "" {
			return store.ErrInvalidArgument
		}
		owners[i] = owner
	}
	return ChunkRange(len(rows), chunkRows, func(start, end int) error {
		chunk := rows[start:end]
		var sb strings.Builder
		sb.Grow(104 + len(chunk)*18)
		sb.WriteString("INSERT INTO ")
		sb.WriteString(WorkspaceLocationOrderTable)
		sb.WriteString(" (user_id, workspace_id, worker_id, location_id, ordinal) VALUES ")
		args := make([]any, 0, len(chunk)*5)
		for i, r := range chunk {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("(?, ?, ?, ?, ?)")
			args = append(args, owners[start+i], r.WorkspaceID, r.WorkerID, r.LocationID, r.Ordinal)
		}
		if _, err := exec.ExecContext(ctx, sb.String(), args...); err != nil {
			return mapErr(err)
		}
		return nil
	})
}
