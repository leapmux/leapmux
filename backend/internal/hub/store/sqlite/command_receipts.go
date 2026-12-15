package sqlite

import (
	"context"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type commandReceiptStore struct {
	conn *sqliteConn
}

var _ store.CommandReceiptStore = (*commandReceiptStore)(nil)

func (s *commandReceiptStore) GetCommandReceipt(ctx context.Context, userID userid.UserID, idempotencyKey string) (*store.CommandReceipt, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || idempotencyKey == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetCommandReceipt(ctx, gendb.GetCommandReceiptParams{
		UserID:         owner,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	payload, err := s.conn.ks.OpenBytes(row.ResponsePayload, sqlutil.UserCommandReceiptResponseAAD(owner, idempotencyKey))
	if err != nil {
		return nil, err
	}
	return &store.CommandReceipt{
		UserID:          row.UserID,
		IdempotencyKey:  row.IdempotencyKey,
		PrincipalID:     row.PrincipalID,
		RequestHash:     row.RequestHash,
		ResponsePayload: payload,
		ExpiresAt:       row.ExpiresAt.Time,
	}, nil
}

func (s *commandReceiptStore) ListCommandReceiptsByKeys(ctx context.Context, userID userid.UserID, idempotencyKeys []string) ([]store.CommandReceipt, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(idempotencyKeys) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListCommandReceiptsByKeys(ctx, gendb.ListCommandReceiptsByKeysParams{
		UserID:          owner,
		IdempotencyKeys: idempotencyKeys,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := make([]store.CommandReceipt, 0, len(rows))
	for _, row := range rows {
		payload, err := s.conn.ks.OpenBytes(row.ResponsePayload, sqlutil.UserCommandReceiptResponseAAD(owner, row.IdempotencyKey))
		if err != nil {
			return nil, err
		}
		out = append(out, store.CommandReceipt{
			UserID:          row.UserID,
			IdempotencyKey:  row.IdempotencyKey,
			PrincipalID:     row.PrincipalID,
			RequestHash:     row.RequestHash,
			ResponsePayload: payload,
			ExpiresAt:       row.ExpiresAt.Time,
		})
	}
	return out, nil
}

func (s *commandReceiptStore) InsertCommandReceipt(ctx context.Context, p store.InsertCommandReceiptParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		return store.ErrInvalidArgument
	}
	sealed, err := s.conn.ks.SealBytes(p.ResponsePayload, sqlutil.UserCommandReceiptResponseAAD(owner, p.IdempotencyKey))
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.InsertCommandReceipt(ctx, gendb.InsertCommandReceiptParams{
		UserID:          owner,
		IdempotencyKey:  p.IdempotencyKey,
		PrincipalID:     p.PrincipalID,
		RequestHash:     p.RequestHash,
		ResponsePayload: sealed,
		ExpiresAt:       sqltime.NewSQLiteTime(p.ExpiresAt),
	}))
}
