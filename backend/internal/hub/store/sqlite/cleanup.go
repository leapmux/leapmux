package sqlite

import (
	"context"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/sqltime"
)

type cleanupStore struct {
	conn *sqliteConn
}

var _ store.CleanupStore = (*cleanupStore)(nil)

func (s *cleanupStore) HardDeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteExpiredUserSessions(ctx, sqltime.NewSQLiteTime(now)))
}

func (s *cleanupStore) ExpirePinReservations(ctx context.Context, cutoffMS int64) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.ExpirePinReservations(ctx, cutoffMS))
}

func (s *cleanupStore) HardDeleteWorkspacesBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.HardDeleteWorkspacesBefore(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) HardDeleteWorkersBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.HardDeleteWorkersBefore(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) HardDeleteExpiredRegistrationKeysBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.HardDeleteExpiredRegistrationKeysBefore(ctx, sqltime.NewSQLiteTime(cutoff)))
}

func (s *cleanupStore) ClearStalePendingEmails(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.ClearStalePendingEmails(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) HardDeleteUsersBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.HardDeleteUsersBefore(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) DeleteExpiredOAuthAuthorizationCodes(ctx context.Context, now time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteExpiredOAuthAuthorizationCodes(ctx, sqltime.NewSQLiteTime(now)))
}

func (s *cleanupStore) DeleteExpiredAPITokensBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteExpiredAPITokensBefore(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) DeleteRevokedAPITokensBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteRevokedAPITokensBefore(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) DeleteRevokedDelegationTokensBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteRevokedDelegationTokensBefore(ctx, sqltime.SQLiteNullTimeOf(cutoff)))
}

func (s *cleanupStore) DeleteExpiredDelegationTokensBefore(ctx context.Context, now time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteExpiredDelegationTokensBefore(ctx, sqltime.NewSQLiteTime(now)))
}

func (s *cleanupStore) DeleteExpiredAltchaSalts(ctx context.Context, now time.Time) (int64, error) {
	rows, err := s.conn.q.DeleteExpiredAltchaSalts(ctx, sqltime.NewSQLiteTime(now))
	if err != nil {
		return 0, s.conn.queryError(err)
	}
	return rows, nil
}

func (s *cleanupStore) CompactPublishedRevocationEvents(
	ctx context.Context,
	p store.CompactRevocationEventsParams,
) (int64, error) {
	return newRevocationEventStore(s.conn).CompactPublished(ctx, p.Cutoff)
}

func (s *cleanupStore) DeleteExpiredCommandReceipts(ctx context.Context, before time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteExpiredCommandReceipts(ctx, sqltime.NewSQLiteTime(before)))
}

func (s *cleanupStore) DeleteOrphanedWorkerTabPublications(ctx context.Context, cutoff time.Time) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.DeleteOrphanedWorkerTabPublications(ctx, sqltime.NewSQLiteTime(cutoff)))
}
