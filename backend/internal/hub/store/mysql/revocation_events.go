package mysql

import (
	"context"
	"database/sql"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
)

// revocationEventStore embeds the shared RevocationCore, which promotes
// PublishPending, the Acquire/Renew/Release lease methods, and CompactPublished
// directly onto the store -- so those coordination methods are defined once in
// store.RevocationCore instead of forwarded by hand in each dialect. Only the
// genuinely dialect-specific reads (ListPublishedAfter, MaxPublishedSeq) and the
// row-conversion stay here.
type revocationEventStore struct {
	conn *mysqlConn
	store.RevocationCore[*mysqlConn]
}

var _ store.RevocationEventStore = (*revocationEventStore)(nil)

// sqlc cannot resolve the pending alias in this valid multi-table UPDATE.
const publishPendingRevocationEventsQuery = `
UPDATE revocation_events AS event
JOIN (
    SELECT id, ROW_NUMBER() OVER (ORDER BY created_at ASC, id ASC) AS seq_offset
    FROM revocation_events
    WHERE seq IS NULL
    ORDER BY created_at ASC, id ASC
    LIMIT ?
) AS pending ON pending.id = event.id
SET event.seq = ? + pending.seq_offset,
    event.published_at = ?
`

func insertRevocationEvent(
	ctx context.Context,
	conn *mysqlConn,
	kind leapmuxv1.RevocationEventKind,
	subjectID string,
	userID string,
	userAuthGeneration int64,
	policyGeneration int64,
) error {
	return conn.queryError(conn.q.InsertRevocationEvent(ctx, gendb.InsertRevocationEventParams{
		ID:                 id.Generate(),
		Kind:               kind,
		SubjectID:          subjectID,
		UserID:             userID,
		UserAuthGeneration: userAuthGeneration,
		PolicyGeneration:   policyGeneration,
	}))
}

// emitCredentialEvent inserts one durable revocation event for a credential
// mutation. Shared by every RunCredentialMutation call site so the kind ->
// insert mapping lives in one place per backend instead of an inline closure.
func emitCredentialEvent(ctx context.Context, conn *mysqlConn, event store.CredentialEvent) error {
	return insertRevocationEvent(ctx, conn, event.Kind, event.SubjectID, event.UserID, event.UserAuthGeneration, event.PolicyGeneration)
}

// emitCredentialEvents inserts a batch of durable revocation events in bounded
// multi-row INSERT chunks so app-wide revocations and policy updates avoid N
// round-trips inside a single open transaction.
func emitCredentialEvents(ctx context.Context, conn *mysqlConn, events []store.CredentialEvent) error {
	if len(events) == 1 {
		return emitCredentialEvent(ctx, conn, events[0])
	}
	return sqlutil.ChunkRange(len(events), sqlutil.RevocationEventsInsertChunkSize, func(start, end int) error {
		chunk := events[start:end]
		args := make([]any, 0, len(chunk)*6)
		for _, ev := range chunk {
			args = append(args, id.Generate(), ev.Kind, ev.SubjectID, ev.UserID, ev.UserAuthGeneration, ev.PolicyGeneration)
		}
		_, err := conn.exec.ExecContext(ctx, sqlutil.BuildRevocationEventsInsert(len(chunk), false), args...)
		return conn.queryError(err)
	})
}

func newRevocationEventStore(conn *mysqlConn) *revocationEventStore {
	return &revocationEventStore{
		conn: conn,
		RevocationCore: store.NewRevocationCore(conn, store.RevocationCoreOps[*mysqlConn]{
			InTransaction: conn.withTransaction,
			HasPending: func(ctx context.Context, conn *mysqlConn) (bool, error) {
				hasPending, err := conn.q.HasPendingRevocationEvents(ctx)
				return hasPending, conn.queryError(err)
			},
			LockSequence: func(ctx context.Context, conn *mysqlConn) (int64, error) {
				seq, err := conn.q.LockRevocationEventSequence(ctx)
				return seq, conn.queryError(err)
			},
			PublishRows: func(ctx context.Context, conn *mysqlConn, limit int32, lastSeq int64) (int64, error) {
				return conn.rowsAffected(conn.exec.ExecContext(ctx, publishPendingRevocationEventsQuery, limit, lastSeq, sqltime.MySQLNullTimeOf(time.Now().UTC())))
			},
			SetSequence: func(ctx context.Context, conn *mysqlConn, sequence int64) error {
				return conn.queryError(conn.q.SetRevocationEventSequence(ctx, sequence))
			},
			DeleteExpiredLease: func(ctx context.Context, conn *mysqlConn) error {
				_, err := conn.q.DeleteExpiredHubRuntimeLease(ctx)
				return conn.queryError(err)
			},
			CompactPublished: func(ctx context.Context, conn *mysqlConn, cutoff time.Time) (int64, error) {
				return conn.rowsAffected(conn.q.DeleteCompactablePublishedRevocationEvents(ctx, sqltime.MySQLNullTimeOf(cutoff)))
			},
			InsertLease: func(ctx context.Context, conn *mysqlConn, lease store.RevocationLease) error {
				return conn.queryError(conn.q.InsertHubRuntimeLease(ctx, gendb.InsertHubRuntimeLeaseParams{
					HolderID: lease.HolderID, CursorSeq: lease.CursorSeq, LeaseMillis: lease.LeaseMillis,
				}))
			},
			RenewLease: func(ctx context.Context, conn *mysqlConn, lease store.RevocationLease) (int64, error) {
				return conn.rowsAffected(conn.q.RenewHubRuntimeLease(ctx, gendb.RenewHubRuntimeLeaseParams{
					HolderID: lease.HolderID, CursorSeq: lease.CursorSeq, LeaseMillis: lease.LeaseMillis,
				}))
			},
			ReleaseLease: func(ctx context.Context, conn *mysqlConn, holderID string) (int64, error) {
				return conn.rowsAffected(conn.q.DeleteHubRuntimeLease(ctx, holderID))
			},
		}),
	}
}

func (s *revocationEventStore) ListPublishedAfter(
	ctx context.Context,
	afterSeq int64,
	limit int32,
) ([]store.PublishedRevocationEvent, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListPublishedRevocationEventsAfter(ctx, gendb.ListPublishedRevocationEventsAfterParams{
		Seq:   sql.NullInt64{Int64: afterSeq, Valid: true},
		Limit: limit,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := make([]store.PublishedRevocationEvent, len(rows))
	for i, row := range rows {
		seq, err := sqlutil.RequireInt64(row.Seq.Int64, row.Seq.Valid, "seq")
		if err != nil {
			return nil, err
		}
		publishedAt, err := sqlutil.RequireTime(row.PublishedAt.Time, row.PublishedAt.Valid, "published_at")
		if err != nil {
			return nil, err
		}
		out[i] = store.PublishedRevocationEvent{
			Seq: seq,
			Event: store.RevocationEvent{
				ID:                 row.ID,
				Kind:               row.Kind,
				SubjectID:          row.SubjectID,
				UserID:             row.UserID,
				UserAuthGeneration: row.UserAuthGeneration,
				PolicyGeneration:   row.PolicyGeneration,
				CreatedAt:          row.CreatedAt.UTC(),
			},
			PublishedAt: publishedAt,
		}
	}
	return out, nil
}

func (s *revocationEventStore) MaxPublishedSeq(ctx context.Context) (int64, error) {
	seq, err := s.conn.q.MaxPublishedRevocationEventSeq(ctx)
	return seq, s.conn.queryError(err)
}

// SessionWasRevoked implements store.RevocationEventStore.
func (s *revocationEventStore) SessionWasRevoked(ctx context.Context, sessionID string) (bool, error) {
	revoked, err := s.conn.q.SessionRevokedEventExists(ctx, sessionID)
	return revoked, s.conn.queryError(err)
}
