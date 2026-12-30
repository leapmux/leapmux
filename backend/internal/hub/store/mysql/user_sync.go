package mysql

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type userSyncStore struct {
	conn *mysqlConn
}

var _ store.UserSyncStore = (*userSyncStore)(nil)

func (s *userSyncStore) EnsureAndLockRev(ctx context.Context, userID userid.UserID) (uint64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	var rev uint64
	err := s.conn.withTransaction(ctx, func(tx *mysqlConn) error {
		rev = 0
		if err := tx.q.EnsureUserSyncHead(ctx, owner); err != nil {
			return tx.queryError(err)
		}
		got, err := tx.q.GetUserSyncRevForUpdate(ctx, owner)
		if err != nil {
			return tx.queryError(err)
		}
		rev = uint64(got)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return rev, nil
}

func (s *userSyncStore) EnsureAndBumpRev(ctx context.Context, userID userid.UserID) (uint64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	var rev uint64
	err := s.conn.withTransaction(ctx, func(tx *mysqlConn) error {
		rev = 0
		if err := tx.q.EnsureAndBumpUserSyncRev(ctx, owner); err != nil {
			return tx.queryError(err)
		}
		got, err := tx.q.GetUserSyncRevForUpdate(ctx, owner)
		if err != nil {
			return tx.queryError(err)
		}
		rev = uint64(got)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return rev, nil
}

func (s *userSyncStore) GetLastLayoutRev(ctx context.Context, userID userid.UserID) (uint64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	rev, err := s.conn.q.GetLastLayoutRev(ctx, owner)
	if err != nil {
		return 0, s.conn.queryError(err)
	}
	return uint64(rev), nil
}

func (s *userSyncStore) MarkLayoutRev(ctx context.Context, userID userid.UserID) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	n, err := s.conn.q.MarkLayoutRev(ctx, owner)
	if err != nil {
		return s.conn.queryError(err)
	}
	if n != 1 {
		return store.ErrNotFound
	}
	return nil
}

func (s *userSyncStore) GetRev(ctx context.Context, userID userid.UserID) (uint64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, nil
	}
	rev, err := s.conn.q.GetUserSyncRev(ctx, owner)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, s.conn.queryError(err)
	}
	return uint64(rev), nil
}

func (s *userSyncStore) UpsertClientAck(ctx context.Context, userID userid.UserID, clientID string, clientSeq uint64, updatedAt time.Time) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || clientID == "" || clientSeq > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpsertUserClientAck(ctx, gendb.UpsertUserClientAckParams{
		UserID:        owner,
		ClientID:      clientID,
		LastClientSeq: int64(clientSeq),
		UpdatedAt:     sqltime.NewMySQLTime(updatedAt),
	}))
}

func (s *userSyncStore) GetClientAck(ctx context.Context, userID userid.UserID, clientID string) (uint64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || clientID == "" {
		return 0, nil
	}
	seq, err := s.conn.q.GetUserClientAck(ctx, gendb.GetUserClientAckParams{
		UserID:   owner,
		ClientID: clientID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, s.conn.queryError(err)
	}
	return uint64(seq), nil
}

func (s *userSyncStore) ListClientAcksByPrefix(ctx context.Context, userID userid.UserID, lower, upper string) ([]store.ClientAck, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || lower == "" || upper == "" || lower >= upper {
		return nil, nil
	}
	rows, err := s.conn.q.ListClientAcksByPrefix(ctx, gendb.ListClientAcksByPrefixParams{
		UserID:     owner,
		ClientIDLo: lower,
		ClientIDHi: upper,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := make([]store.ClientAck, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.ClientAck{
			UserID:        r.UserID,
			ClientID:      r.ClientID,
			LastClientSeq: uint64(r.LastClientSeq),
			UpdatedAt:     r.UpdatedAt.Time,
		})
	}
	return out, nil
}

func (s *userSyncStore) PruneClientAcksBefore(ctx context.Context, before time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.PruneClientAcksBefore(ctx, sqltime.NewMySQLTime(before)))
}
