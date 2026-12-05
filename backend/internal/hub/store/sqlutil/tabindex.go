package sqlutil

import (
	"context"
	"database/sql"
	"strings"

	"github.com/leapmux/leapmux/internal/hub/store"
)

// TabIndexTable is the one table of the derived tab index. Every bulk
// statement below targets it.
const TabIndexTable = "workspace_tab_owned"

// DBExec is the subset of database/sql.DB / *sql.Tx that the generic
// bulk helpers need. Both sqlite/mysql's `gendb.DBTX` interfaces
// satisfy it; the typed alias keeps callers from importing the
// per-dialect generated package just for the exec parameter type.
type DBExec interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// BulkUpsertTabsConfig holds the dialect-specific knobs for
// BulkUpsertTabs. The static suffix is the conflict / duplicate-key
// clause appended after the VALUES list; chunkRows caps the per-
// statement bind count.
type BulkUpsertTabsConfig struct {
	// ConflictSuffix is the ` ON CONFLICT ... DO UPDATE ...` clause
	// (sqlite) or ` ON DUPLICATE KEY UPDATE ...` clause (mysql)
	// appended after the VALUES list. Must start with a leading
	// space, and must update `rendered` along with the other columns,
	// or a flip of the flag alone is lost.
	ConflictSuffix string
	// ChunkRows caps the per-statement row count so each chunk stays
	// under the dialect's bound-parameter limit (999 for sqlite, much
	// larger for mysql).
	ChunkRows int
}

// BulkUpsertTabs runs `INSERT INTO workspace_tab_owned ... VALUES (...)
// ... <ConflictSuffix>` against `exec`, chunking the input to stay under
// the dialect's bound-parameter limit. Each chunk uses 9 placeholders
// per row (user_id, workspace_id, tab_type, tab_id, worker_id, tile_id,
// position, parent_tab_id, rendered) and casts TabType through int64, which both sqlite
// and mysql accept for an integer column.
//
// mapErr lets the caller convert dialect-specific errors into the
// store-package errors.
func BulkUpsertTabs(ctx context.Context, exec DBExec, rows []store.UpsertTabParams, cfg BulkUpsertTabsConfig, mapErr func(error) error) error {
	if len(rows) == 0 {
		return nil
	}
	return ChunkRange(len(rows), cfg.ChunkRows, func(start, end int) error {
		chunk := rows[start:end]
		var sb strings.Builder
		sb.Grow(160 + len(chunk)*27)
		sb.WriteString("INSERT INTO ")
		sb.WriteString(TabIndexTable)
		sb.WriteString(" (user_id, workspace_id, tab_type, tab_id, worker_id, tile_id, position, parent_tab_id, rendered) VALUES ")
		args := make([]any, 0, len(chunk)*9)
		for i, r := range chunk {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("(?, ?, ?, ?, ?, ?, ?, ?, ?)")
			args = append(args, r.UserID.String(), r.WorkspaceID, int64(r.TabType), r.TabID, r.WorkerID, r.TileID, r.Position, r.ParentTabID, r.Rendered)
		}
		sb.WriteString(cfg.ConflictSuffix)
		if _, err := exec.ExecContext(ctx, sb.String(), args...); err != nil {
			return mapErr(err)
		}
		return nil
	})
}

// BulkDeleteTabs runs `DELETE FROM workspace_tab_owned WHERE (user_id, tab_id)
// IN (...)` against `exec`, chunking the keys to stay under the dialect's
// bound-parameter limit. Both sqlite and mysql support the row-value
// IN syntax on currently-supported versions.
// Keys whose owner is zero are dropped before binding: a blank user_id does not
// fail to match, it MATCHES every blank-owner row, so binding one here would
// delete rows the caller never named. store.FilterTabIndexKeys performs that
// drop and hands back the survivors already unwrapped for binding -- postgres
// applies the same filter in its own (non-sqlutil) bulk path, so all three
// dialects agree.
//
// A drop is logged rather than swallowed: it means an upstream tenancy
// invariant broke, and a delete that silently covers fewer keys than it was
// handed still returns nil.
func BulkDeleteTabs(ctx context.Context, exec DBExec, keys []store.TabIndexKey, chunkRows int, mapErr func(error) error) error {
	bound := store.FilterTabIndexKeysForTable(TabIndexTable, keys)
	if len(bound) == 0 {
		return nil
	}
	return ChunkRange(len(bound), chunkRows, func(start, end int) error {
		chunk := bound[start:end]
		var sb strings.Builder
		sb.Grow(80 + len(chunk)*8)
		sb.WriteString("DELETE FROM ")
		sb.WriteString(TabIndexTable)
		sb.WriteString(" WHERE (user_id, tab_id) IN (")
		args := make([]any, 0, len(chunk)*2)
		for i, k := range chunk {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("(?, ?)")
			args = append(args, k.Owner(), k.TabID())
		}
		sb.WriteString(")")
		if _, err := exec.ExecContext(ctx, sb.String(), args...); err != nil {
			return mapErr(err)
		}
		return nil
	})
}
