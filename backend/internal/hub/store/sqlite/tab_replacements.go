package sqlite

import (
	"context"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *layoutStore) InsertTabReplacement(ctx context.Context, owner userid.UserID, oldTabID, newTabID, workerID string) error {
	if owner.IsZero() || oldTabID == "" || newTabID == "" || oldTabID == newTabID || workerID == "" {
		return store.ErrInvalidArgument
	}
	err := s.conn.q.InsertTabReplacement(ctx, gendb.InsertTabReplacementParams{
		OwnerUserID: owner.String(),
		OldTabID:    oldTabID,
		NewTabID:    newTabID,
		WorkerID:    workerID,
	})
	return s.conn.queryError(err)
}

func (s *layoutStore) GetTabReplacement(ctx context.Context, owner userid.UserID, oldTabID string) (store.TabReplacement, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || oldTabID == "" {
		return store.TabReplacement{}, store.ErrNotFound
	}
	row, err := s.conn.q.GetTabReplacement(ctx, gendb.GetTabReplacementParams{
		OwnerUserID: ownerID,
		OldTabID:    oldTabID,
	})
	if err != nil {
		return store.TabReplacement{}, s.conn.queryError(err)
	}
	return store.TabReplacement{NewTabID: row.NewTabID, WorkerID: row.WorkerID}, nil
}

func (s *layoutStore) ListTabReplacementsByOldIDs(ctx context.Context, owner userid.UserID, oldTabIDs []string) (map[string]store.TabReplacement, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || len(oldTabIDs) == 0 {
		return nil, nil
	}
	out := make(map[string]store.TabReplacement, len(oldTabIDs))
	err := sqlutil.ChunkRange(len(oldTabIDs), sqlutil.TabIDsPerDelete, func(start, end int) error {
		rows, err := s.conn.q.ListTabReplacementsByOldIDs(ctx, gendb.ListTabReplacementsByOldIDsParams{
			OwnerUserID: ownerID,
			OldTabIds:   oldTabIDs[start:end],
		})
		if err != nil {
			return s.conn.queryError(err)
		}
		for _, row := range rows {
			out[row.OldTabID] = store.TabReplacement{NewTabID: row.NewTabID, WorkerID: row.WorkerID}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *layoutStore) DeleteExpiredTabReplacements(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	deleted, err := s.conn.q.DeleteExpiredTabReplacements(ctx, gendb.DeleteExpiredTabReplacementsParams{
		Cutoff:     sqltime.NewSQLiteTime(cutoff),
		BatchLimit: int64(limit),
	})
	return deleted, s.conn.queryError(err)
}
