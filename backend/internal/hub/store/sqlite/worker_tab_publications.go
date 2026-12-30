package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type workerTabPublicationStore struct{ conn *sqliteConn }

func (s *workerTabPublicationStore) Get(ctx context.Context, key store.WorkerTabPublicationKey) (*store.WorkerTabPublication, error) {
	owner, ok := userid.OwnerFilter(key.UserID)
	if !ok || key.WorkerID == "" || key.TabID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetWorkerTabPublication(ctx, gendb.GetWorkerTabPublicationParams{UserID: owner, WorkerID: key.WorkerID, TabID: key.TabID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return s.decode(owner, key.WorkerID, key.TabID, row.RequestHash, store.WorkerTabPublicationReceiptKind(row.ReceiptKind), row.ResponsePayload)
}

func (s *workerTabPublicationStore) GetByTabID(ctx context.Context, userID userid.UserID, tabID string) (*store.LocatedWorkerTabPublication, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || tabID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetWorkerTabPublicationByTabID(ctx, gendb.GetWorkerTabPublicationByTabIDParams{UserID: owner, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	publication, err := s.decode(owner, row.WorkerID, tabID, row.RequestHash, store.WorkerTabPublicationReceiptKind(row.ReceiptKind), row.ResponsePayload)
	if err != nil {
		return nil, err
	}
	return &store.LocatedWorkerTabPublication{WorkerID: row.WorkerID, WorkerTabPublication: *publication}, nil
}

func (s *workerTabPublicationStore) ListByTabIDs(ctx context.Context, userID userid.UserID, tabIDs []string) (map[string]*store.LocatedWorkerTabPublication, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(tabIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListWorkerTabPublicationsByTabIDs(ctx, gendb.ListWorkerTabPublicationsByTabIDsParams{
		UserID: owner,
		TabIds: tabIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := make(map[string]*store.LocatedWorkerTabPublication, len(rows))
	for _, row := range rows {
		publication, err := s.decode(owner, row.WorkerID, row.TabID, row.RequestHash, store.WorkerTabPublicationReceiptKind(row.ReceiptKind), row.ResponsePayload)
		if err != nil {
			return nil, err
		}
		out[row.TabID] = &store.LocatedWorkerTabPublication{WorkerID: row.WorkerID, WorkerTabPublication: *publication}
	}
	return out, nil
}

func (s *workerTabPublicationStore) decode(owner, workerID, tabID string, hash []byte, kind store.WorkerTabPublicationReceiptKind, payload keystore.Ciphertext) (*store.WorkerTabPublication, error) {
	response, err := s.conn.ks.OpenBytes(payload, sqlutil.WorkerTabPublicationResponseAAD(owner, workerID, tabID))
	if err != nil {
		return nil, err
	}
	return &store.WorkerTabPublication{RequestHash: hash, ReceiptKind: kind, ResponsePayload: response}, nil
}

func (s *workerTabPublicationStore) Insert(ctx context.Context, p store.InsertWorkerTabPublicationParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	userID := p.UserID.String()
	responsePayload, err := s.conn.ks.SealBytes(p.ResponsePayload, sqlutil.WorkerTabPublicationResponseAAD(userID, p.WorkerID, p.TabID))
	if err != nil {
		return err
	}
	err = s.conn.q.InsertWorkerTabPublication(ctx, gendb.InsertWorkerTabPublicationParams{
		UserID:          userID,
		WorkerID:        p.WorkerID,
		TabID:           p.TabID,
		RequestHash:     p.RequestHash,
		ReceiptKind:     int64(p.ReceiptKind),
		ResponsePayload: responsePayload,
	})
	return s.conn.queryError(err)
}

func (s *workerTabPublicationStore) ListRetiredTabIDs(ctx context.Context, userID userid.UserID, workerID string) ([]string, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workerID == "" {
		return nil, nil
	}
	tabIDs, err := s.conn.q.ListRetiredWorkerTabPublicationIDs(ctx, gendb.ListRetiredWorkerTabPublicationIDsParams{UserID: owner, WorkerID: workerID})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return tabIDs, nil
}

func (s *workerTabPublicationStore) DeleteRetired(ctx context.Context, userID userid.UserID, workerID string, tabIDs []string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workerID == "" {
		return store.ErrInvalidArgument
	}
	return sqlutil.ChunkRange(len(tabIDs), sqlutil.TabIDsPerDelete, func(start, end int) error {
		return s.conn.queryError(s.conn.q.DeleteRetiredWorkerTabPublications(ctx, gendb.DeleteRetiredWorkerTabPublicationsParams{
			UserID: owner, WorkerID: workerID, TabIds: tabIDs[start:end],
		}))
	})
}

func (s *workerTabPublicationStore) DeleteExpiredRetiredReplacements(ctx context.Context, cutoff time.Time, limit int32) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	deleted, err := s.conn.q.DeleteExpiredRetiredReplacementReceipts(ctx, gendb.DeleteExpiredRetiredReplacementReceiptsParams{
		Cutoff:     sqltime.NewSQLiteTime(cutoff),
		BatchLimit: int64(limit),
	})
	return deleted, s.conn.queryError(err)
}
