package postgres

import (
	"context"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/postgres/generated/db"
	"github.com/leapmux/leapmux/internal/util/sqltime/pgtime"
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
	return mapErr(err)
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
		return store.TabReplacement{}, mapErr(err)
	}
	return store.TabReplacement{NewTabID: row.NewTabID, WorkerID: row.WorkerID}, nil
}

func (s *layoutStore) ListTabReplacementsByOldIDs(ctx context.Context, owner userid.UserID, oldTabIDs []string) (map[string]store.TabReplacement, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || len(oldTabIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListTabReplacementsByOldIDs(ctx, gendb.ListTabReplacementsByOldIDsParams{
		OwnerUserID: ownerID,
		OldTabIds:   oldTabIDs,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make(map[string]store.TabReplacement, len(rows))
	for _, row := range rows {
		out[row.OldTabID] = store.TabReplacement{NewTabID: row.NewTabID, WorkerID: row.WorkerID}
	}
	return out, nil
}

func (s *layoutStore) DeleteExpiredTabReplacements(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	deleted, err := s.conn.q.DeleteExpiredTabReplacements(ctx, gendb.DeleteExpiredTabReplacementsParams{
		Cutoff:     pgtime.New(cutoff),
		BatchLimit: limit,
	})
	return deleted, mapErr(err)
}
