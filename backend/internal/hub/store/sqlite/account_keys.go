package sqlite

import (
	"context"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type accountKeyStore struct {
	conn *sqliteConn
}

var _ store.AccountKeyStore = (*accountKeyStore)(nil)

func (s *accountKeyStore) GetHead(ctx context.Context, userID userid.UserID) (*store.AccountKeyHead, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	row, err := s.conn.q.GetAccountKeyHead(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return &store.AccountKeyHead{
		UserID:           userID,
		CurrentEpoch:     uint32(row.CurrentEpoch),
		KeyFingerprint:   row.KeyFingerprint,
		FirstEpoch:       uint32(row.FirstEpoch),
		RotationRequired: row.RotationRequired != 0,
	}, nil
}

func (s *accountKeyStore) CreateHead(ctx context.Context, head store.AccountKeyHead) error {
	owner, ok := userid.OwnerFilter(head.UserID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.CreateAccountKeyHead(ctx, gendb.CreateAccountKeyHeadParams{
		UserID:         owner,
		CurrentEpoch:   int64(head.CurrentEpoch),
		KeyFingerprint: head.KeyFingerprint,
		FirstEpoch:     int64(head.FirstEpoch),
	}))
}

func (s *accountKeyStore) AdvanceHead(ctx context.Context, p store.AdvanceAccountKeyHeadParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.Head.UserID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	return s.conn.rowsAffected(s.conn.q.AdvanceAccountKeyHead(ctx, gendb.AdvanceAccountKeyHeadParams{
		CurrentEpoch:           int64(p.Head.CurrentEpoch),
		KeyFingerprint:         p.Head.KeyFingerprint,
		FirstEpoch:             int64(p.Head.FirstEpoch),
		UserID:                 owner,
		ExpectedEpoch:          int64(p.ExpectedEpoch),
		ExpectedKeyFingerprint: p.ExpectedKeyFingerprint,
	}))
}

func (s *accountKeyStore) PutEnvelope(ctx context.Context, userID userid.UserID, envelope store.WorkerSealedAccountKey) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.PutWorkerSealedAccountKey(ctx, gendb.PutWorkerSealedAccountKeyParams{
		UserID:        owner,
		WorkerID:      envelope.WorkerID,
		Epoch:         int64(envelope.Epoch),
		SealedKeyring: envelope.SealedKeyring,
	}))
}

func (s *accountKeyStore) DeleteEnvelopesFrom(ctx context.Context, userID userid.UserID, workerID string, firstEpoch uint32) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteWorkerSealedAccountKeysFromEpoch(ctx, gendb.DeleteWorkerSealedAccountKeysFromEpochParams{
		UserID:     owner,
		WorkerID:   workerID,
		FirstEpoch: int64(firstEpoch),
	}))
}

func (s *accountKeyStore) ListEnvelopes(ctx context.Context, userID userid.UserID, workerID string) ([]store.WorkerSealedAccountKey, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	rows, err := s.conn.q.ListWorkerSealedAccountKeys(ctx, gendb.ListWorkerSealedAccountKeysParams{
		UserID:   owner,
		WorkerID: workerID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.WorkerSealedAccountKey) store.WorkerSealedAccountKey {
		return store.WorkerSealedAccountKey{WorkerID: row.WorkerID, Epoch: uint32(row.Epoch), SealedKeyring: row.SealedKeyring}
	}), nil
}

func (s *accountKeyStore) ListWorkerIDsWithoutKey(ctx context.Context, userID userid.UserID, epoch uint32) ([]string, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	ids, err := s.conn.q.ListWorkerIDsWithoutAccountKey(ctx, gendb.ListWorkerIDsWithoutAccountKeyParams{
		UserID: owner,
		Epoch:  int64(epoch),
	})
	return ids, s.conn.queryError(err)
}
