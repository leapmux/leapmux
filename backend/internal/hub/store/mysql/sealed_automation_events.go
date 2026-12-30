package mysql

import (
	"context"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type automationMailbox struct{ conn *mysqlConn }

func (s *mysqlStore) AutomationMailbox() store.AutomationMailboxStore {
	return &automationMailbox{conn: s.conn}
}

func (s *automationMailbox) Lock(ctx context.Context, owner userid.UserID, workerID string) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return store.ErrNotFound
	}
	_, err := s.conn.q.LockSealedAutomationMailbox(ctx, gendb.LockSealedAutomationMailboxParams{
		WorkerID: workerID, OwnerUserID: ownerID,
	})
	return s.conn.queryError(err)
}

func (s *automationMailbox) Size(ctx context.Context, owner userid.UserID, workerID string) (int64, int64, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return 0, 0, nil
	}
	row, err := s.conn.q.SealedAutomationMailboxSize(ctx, gendb.SealedAutomationMailboxSizeParams{
		OwnerUserID: ownerID, WorkerID: workerID,
	})
	return row.EventCount, row.PayloadBytes, s.conn.queryError(err)
}

func (s *automationMailbox) Insert(ctx context.Context, e store.SealedAutomationEvent) error {
	err := s.conn.q.InsertSealedAutomationEvent(ctx, gendb.InsertSealedAutomationEventParams{
		ID: e.ID, OwnerUserID: e.Owner.String(), WorkerID: e.WorkerID,
		AutomationID: e.AutomationID, EventID: e.EventID, SealedPayload: e.Payload,
		CreatedAt: sqltime.NewMySQLTime(e.CreatedAt), ExpiresAt: sqltime.NewMySQLTime(e.ExpiresAt),
	})
	return s.conn.queryError(err)
}

func (s *automationMailbox) Claim(ctx context.Context, owner userid.UserID, workerID string, now time.Time, limit int32) ([]store.SealedAutomationEvent, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, nil
	}
	rows, err := s.conn.q.ClaimSealedAutomationEvents(ctx, gendb.ClaimSealedAutomationEventsParams{
		OwnerUserID: ownerID, WorkerID: workerID, Now: sqltime.NewMySQLTime(now), Limit: limit,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	events := make([]store.SealedAutomationEvent, 0, len(rows))
	for _, row := range rows {
		events = append(events, store.SealedAutomationEvent{
			ID: row.ID, Owner: owner, WorkerID: row.WorkerID, AutomationID: row.AutomationID, EventID: row.EventID,
			Payload: row.SealedPayload, CreatedAt: row.CreatedAt.Time, ExpiresAt: row.ExpiresAt.Time,
		})
	}
	return events, nil
}

func (s *automationMailbox) Ack(ctx context.Context, owner userid.UserID, workerID string, ids []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return 0, nil
	}
	count, err := s.conn.q.AckSealedAutomationEvents(ctx, gendb.AckSealedAutomationEventsParams{
		OwnerUserID: ownerID, WorkerID: workerID, EventIds: ids,
	})
	return count, s.conn.queryError(err)
}

func (s *automationMailbox) DeleteExpired(ctx context.Context, now time.Time, limit int32) (int64, error) {
	count, err := s.conn.q.DeleteExpiredSealedAutomationEvents(ctx, gendb.DeleteExpiredSealedAutomationEventsParams{
		Now: sqltime.NewMySQLTime(now), Limit: limit,
	})
	return count, s.conn.queryError(err)
}
