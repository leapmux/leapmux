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

type lifecycleOutboxStore struct {
	conn *sqliteConn
}

var _ store.LifecycleOutboxStore = (*lifecycleOutboxStore)(nil)

func (s *lifecycleOutboxStore) Insert(ctx context.Context, p store.InsertLifecycleOutboxParams) error {
	userID := p.UserID.String()
	payload, err := s.conn.ks.SealBytes(p.Payload, sqlutil.LifecycleOutboxPayloadAAD(userID, int32(p.OpType)))
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.InsertLifecycleOutbox(ctx, gendb.InsertLifecycleOutboxParams{
		UserID:  userID,
		OpType:  p.OpType,
		Payload: payload,
	}))
}

func (s *lifecycleOutboxStore) ListPending(ctx context.Context, p store.ListPendingLifecycleOutboxParams) ([]store.LifecycleOutboxRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	rows, err := s.conn.q.ListPendingLifecycleOutbox(ctx, gendb.ListPendingLifecycleOutboxParams{
		UserID: owner,
		Limit:  int64(p.Limit),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := make([]store.LifecycleOutboxRow, len(rows))
	for i, r := range rows {
		payload, err := s.conn.ks.OpenBytes(r.Payload, sqlutil.LifecycleOutboxPayloadAAD(r.UserID, int32(r.OpType)))
		if err != nil {
			return nil, err
		}
		out[i] = store.LifecycleOutboxRow{
			ID:                r.ID,
			UserID:            r.UserID,
			OpType:            r.OpType,
			Payload:           payload,
			LayoutFactWritten: r.LayoutFactWritten,
			ConsumedAt:        r.ConsumedAt.Ptr(),
		}
	}
	return out, nil
}

func (s *lifecycleOutboxStore) MarkConsumed(ctx context.Context, p store.MarkLifecycleOutboxConsumedParams) error {
	return s.conn.queryError(s.conn.q.MarkLifecycleOutboxConsumed(ctx, gendb.MarkLifecycleOutboxConsumedParams{
		ID:         p.ID,
		ConsumedAt: sqltime.SQLiteNullTimeOf(p.ConsumedAt),
	}))
}

func (s *lifecycleOutboxStore) DeleteConsumedBefore(ctx context.Context, before time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteConsumedLifecycleOutboxBefore(ctx, sqltime.SQLiteNullTimeOf(before)))
}

func (s *lifecycleOutboxStore) ListPendingLifecycleOwners(ctx context.Context, afterUserID string, pageLimit int32) ([]string, error) {
	owners, err := s.conn.q.ListPendingLifecycleOwners(ctx, gendb.ListPendingLifecycleOwnersParams{AfterUserID: afterUserID, PageLimit: int64(pageLimit)})
	return owners, s.conn.queryError(err)
}
