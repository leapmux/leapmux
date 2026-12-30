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

func (s *layoutStore) DeleteExpiredTabReplacements(ctx context.Context, cutoff time.Time) (int64, error) {
	deleted, err := s.conn.q.DeleteExpiredTabReplacements(ctx, pgtime.New(cutoff))
	return deleted, mapErr(err)
}
