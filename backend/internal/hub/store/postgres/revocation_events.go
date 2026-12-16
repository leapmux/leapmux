package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/postgres/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime/pgtime"
)

// revocationEventStore embeds the shared RevocationCore, which promotes
// PublishPending, the Acquire/Renew/Release lease methods, and CompactPublished
// directly onto the store -- so those coordination methods are defined once in
// store.RevocationCore instead of forwarded by hand in each dialect. Only the
// genuinely dialect-specific reads (ListPublishedAfter, MaxPublishedSeq) and the
// row-conversion stay here.
type revocationEventStore struct {
	conn *pgConn
	store.RevocationCore[*pgConn]
}

var _ store.RevocationEventStore = (*revocationEventStore)(nil)

// sqlc cannot resolve the pending alias in this valid UPDATE ... FROM query.
const publishPendingRevocationEventsQuery = `
WITH pending AS MATERIALIZED (
    SELECT id, ROW_NUMBER() OVER (ORDER BY created_at ASC, id ASC) AS seq_offset
    FROM revocation_events
    WHERE seq IS NULL
    ORDER BY created_at ASC, id ASC
    LIMIT $2
)
UPDATE revocation_events AS event
SET seq = $1 + pending.seq_offset,
    published_at = $3
FROM pending
WHERE event.id = pending.id
`

func insertRevocationEvent(
	ctx context.Context,
	conn *pgConn,
	kind leapmuxv1.RevocationEventKind,
	subjectID string,
	userID string,
	userAuthGeneration int64,
	policyGeneration int64,
) error {
	return mapErr(conn.q.InsertRevocationEvent(ctx, gendb.InsertRevocationEventParams{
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
func emitCredentialEvent(ctx context.Context, conn *pgConn, event store.CredentialEvent) error {
	return insertRevocationEvent(ctx, conn, event.Kind, event.SubjectID, event.UserID, event.UserAuthGeneration, event.PolicyGeneration)
}

// emitCredentialEvents inserts a batch of durable revocation events in bounded
// multi-row INSERT chunks so app-wide revocations and policy updates avoid N
// round-trips inside a single open transaction.
func emitCredentialEvents(ctx context.Context, conn *pgConn, events []store.CredentialEvent) error {
	if len(events) == 1 {
		return emitCredentialEvent(ctx, conn, events[0])
	}
	return sqlutil.ChunkRange(len(events), sqlutil.RevocationEventsInsertChunkSize, func(start, end int) error {
		chunk := events[start:end]
		args := make([]any, 0, len(chunk)*6)
		for _, ev := range chunk {
			args = append(args, id.Generate(), ev.Kind, ev.SubjectID, ev.UserID, ev.UserAuthGeneration, ev.PolicyGeneration)
		}
		_, err := conn.exec.Exec(ctx, sqlutil.BuildRevocationEventsInsert(len(chunk), true), args...)
		return mapErr(err)
	})
}

// revokedCredentialEvent maps a single-token revoke query result into the
// CredentialEvent that RunCredentialMutation emits. A no-row result -- the
// token was already gone, surfaced by pgx as store.ErrNotFound -- yields a nil
// event so the mutation commits zero rows without publishing a spurious
// revocation. Shared by api_tokens and delegation_tokens, whose Revoke bodies
// are otherwise identical.
func revokedCredentialEvent(
	subjectID, userID string,
	kind leapmuxv1.RevocationEventKind,
	err error,
) (*store.CredentialEvent, error) {
	if err != nil {
		mapped := mapErr(err)
		if errors.Is(mapped, store.ErrNotFound) {
			return nil, nil
		}
		return nil, mapped
	}
	return &store.CredentialEvent{Kind: kind, SubjectID: subjectID, UserID: userID}, nil
}

func newRevocationEventStore(conn *pgConn) *revocationEventStore {
	return &revocationEventStore{
		conn: conn,
		RevocationCore: store.NewRevocationCore(conn, store.RevocationCoreOps[*pgConn]{
			InTransaction: conn.withTransaction,
			HasPending: func(ctx context.Context, conn *pgConn) (bool, error) {
				hasPending, err := conn.q.HasPendingRevocationEvents(ctx)
				return hasPending, mapErr(err)
			},
			LockSequence: func(ctx context.Context, conn *pgConn) (int64, error) {
				seq, err := conn.q.LockRevocationEventSequence(ctx)
				return seq, mapErr(err)
			},
			PublishRows: func(ctx context.Context, conn *pgConn, limit int32, lastSeq int64) (int64, error) {
				return rowsAffected(conn.exec.Exec(ctx, publishPendingRevocationEventsQuery, lastSeq, limit, pgtime.NullOf(time.Now().UTC())))
			},
			SetSequence: func(ctx context.Context, conn *pgConn, sequence int64) error {
				return mapErr(conn.q.SetRevocationEventSequence(ctx, sequence))
			},
			DeleteExpiredLease: func(ctx context.Context, conn *pgConn) error {
				_, err := conn.q.DeleteExpiredHubRuntimeLease(ctx)
				return mapErr(err)
			},
			CompactPublished: func(ctx context.Context, conn *pgConn, cutoff time.Time) (int64, error) {
				deleted, err := conn.q.DeleteCompactablePublishedRevocationEvents(ctx, pgtime.NullOf(cutoff))
				return deleted, mapErr(err)
			},
			InsertLease: func(ctx context.Context, conn *pgConn, lease store.RevocationLease) error {
				return mapErr(conn.q.InsertHubRuntimeLease(ctx, gendb.InsertHubRuntimeLeaseParams{
					HolderID: lease.HolderID, CursorSeq: lease.CursorSeq, LeaseMillis: lease.LeaseMillis,
				}))
			},
			RenewLease: func(ctx context.Context, conn *pgConn, lease store.RevocationLease) (int64, error) {
				n, err := conn.q.RenewHubRuntimeLease(ctx, gendb.RenewHubRuntimeLeaseParams{
					HolderID: lease.HolderID, CursorSeq: lease.CursorSeq, LeaseMillis: lease.LeaseMillis,
				})
				return n, mapErr(err)
			},
			ReleaseLease: func(ctx context.Context, conn *pgConn, holderID string) (int64, error) {
				n, err := conn.q.DeleteHubRuntimeLease(ctx, holderID)
				return n, mapErr(err)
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
		Seq:   pgtype.Int8{Int64: afterSeq, Valid: true},
		Limit: limit,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]store.PublishedRevocationEvent, len(rows))
	for i, row := range rows {
		seq, err := sqlutil.RequireInt64(row.Seq.Int64, row.Seq.Valid, "seq")
		if err != nil {
			return nil, err
		}
		createdAt := row.CreatedAt.Time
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
				CreatedAt:          createdAt,
			},
			PublishedAt: publishedAt,
		}
	}
	return out, nil
}

func (s *revocationEventStore) MaxPublishedSeq(ctx context.Context) (int64, error) {
	seq, err := s.conn.q.MaxPublishedRevocationEventSeq(ctx)
	return seq, mapErr(err)
}

// SessionWasRevoked implements store.RevocationEventStore.
func (s *revocationEventStore) SessionWasRevoked(ctx context.Context, sessionID string) (bool, error) {
	revoked, err := s.conn.q.SessionRevokedEventExists(ctx, sessionID)
	return revoked, mapErr(err)
}
