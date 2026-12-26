package sqlite

import (
	"context"
	"database/sql"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// workerStore implements store.WorkerStore backed by SQLite.
type workerStore struct{ conn *sqliteConn }

var _ store.WorkerStore = (*workerStore)(nil)

func (s *workerStore) Create(ctx context.Context, p store.CreateWorkerParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return s.conn.withTransaction(ctx, func(conn *sqliteConn) error {
		if err := conn.q.CreateWorker(ctx, gendb.CreateWorkerParams{
			ID:                    p.ID,
			AuthTokenHash:         p.AuthTokenHash,
			RegisteredBy:          p.RegisteredBy.String(),
			AutoRegistered:        ptrconv.BoolToInt64(p.AutoRegistered),
			P521PublicKey:         p.PublicKeys.P521,
			MlkemPublicKey:        p.PublicKeys.Mlkem,
			SlhdsaPublicKey:       p.PublicKeys.Slhdsa,
			RegistrationAttemptID: stringToNull(p.RegistrationAttemptID),
			RegistrationKeyHash:   p.RegistrationKeyHashOrNil(),
		}); err != nil {
			return conn.queryError(err)
		}
		return conn.queryError(conn.q.AdvanceWorkerEnrollment(ctx, p.RegisteredBy.String()))
	})
}

func (s *workerStore) GetByID(ctx context.Context, id string) (*store.Worker, error) {
	row, err := s.conn.q.GetWorkerByID(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return fromDBWorker(row), nil
}

func (s *workerStore) GetByIDIncludeDeleted(ctx context.Context, id string) (*store.Worker, error) {
	row, err := s.conn.q.GetWorkerByIDIncludeDeleted(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return fromDBWorker(row), nil
}

func (s *workerStore) GetAdmin(ctx context.Context, id string) (*store.WorkerWithOwner, error) {
	row, err := s.conn.q.GetWorkerAdmin(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := workerWithOwner(row.Worker, row.OwnerUsername, row.OwnerDeleted)
	return &out, nil
}

func (s *workerStore) GetByAuthTokenHashIncludeDeleted(ctx context.Context, hash []byte) (*store.Worker, error) {
	row, err := s.conn.q.GetWorkerByAuthTokenHashIncludeDeleted(ctx, hash)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return fromDBWorker(row), nil
}

func (s *workerStore) RotateAuthToken(ctx context.Context, p store.RotateWorkerAuthTokenParams) (int64, error) {
	if err := p.Validate(); err != nil {
		return 0, err
	}
	n, err := s.conn.q.RotateWorkerAuthToken(ctx, gendb.RotateWorkerAuthTokenParams{ID: p.ID, AuthTokenHash: p.AuthTokenHash, ExpectedAuthTokenHash: p.ExpectedAuthTokenHash})
	return n, s.conn.queryError(err)
}

func (s *workerStore) GetByRegistrationAttemptID(ctx context.Context, attemptID string) (*store.Worker, error) {
	row, err := s.conn.q.GetWorkerByRegistrationAttemptID(ctx, stringToNull(attemptID))
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return fromDBWorker(row), nil
}

func (s *workerStore) GetOwned(ctx context.Context, p store.GetOwnedWorkerParams) (*store.Worker, error) {
	return store.GetOwnedWorker(ctx, p, s.GetByID)
}

func (s *workerStore) ListByUserID(ctx context.Context, p store.ListWorkersByUserIDParams) (store.Page[store.Worker], error) {
	owner, ok := userid.OwnerFilter(p.RegisteredBy)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return store.Page[store.Worker]{}, nil
	}
	filter, idGt, fetchLimit, active, empty, err := parseIDPrefixPage(p.IDPrefix, p.Cursor, p.Limit)
	if err != nil {
		return store.Page[store.Worker]{}, err
	}
	if active {
		if empty {
			return store.Page[store.Worker]{}, nil
		}
		if filter.Exact {
			return store.QueryPage(ctx, p.Limit,
				func() (gendb.ListWorkersByUserIDExactParams, error) {
					return gendb.ListWorkersByUserIDExactParams{
						ID:           filter.Lower,
						RegisteredBy: owner,
					}, nil
				},
				s.conn.q.ListWorkersByUserIDExact,
				func(r gendb.Worker) store.Worker { return *fromDBWorker(r) }, s.conn.queryError)
		}
		return store.QueryPage(ctx, p.Limit,
			func() (gendb.ListWorkersByUserIDPrefixParams, error) {
				return gendb.ListWorkersByUserIDPrefixParams{
					IDLo:         filter.Lower,
					IDHi:         filter.Upper,
					IDGt:         idGt,
					RegisteredBy: owner,
					Limit:        fetchLimit,
				}, nil
			},
			s.conn.q.ListWorkersByUserIDPrefix,
			func(r gendb.Worker) store.Worker { return *fromDBWorker(r) }, s.conn.queryError)
	}
	return store.QueryPage(ctx, p.Limit,
		func() (gendb.ListWorkersByUserIDParams, error) {
			return listWorkersByUserIDParams(owner, p.Cursor, p.Limit)
		},
		s.conn.q.ListWorkersByUserID,
		func(r gendb.Worker) store.Worker { return *fromDBWorker(r) }, s.conn.queryError)
}

func (s *workerStore) InventorySnapshot(ctx context.Context, owner userid.UserID) (store.WorkerInventorySnapshot, error) {
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return store.WorkerInventorySnapshot{}, store.ErrNotFound
	}
	rows, err := s.conn.q.GetWorkerInventorySnapshot(ctx, userID)
	if err != nil {
		return store.WorkerInventorySnapshot{}, s.conn.queryError(err)
	}
	return store.AssembleWorkerInventorySnapshot(rows, func(r gendb.GetWorkerInventorySnapshotRow) (int64, string) {
		return r.Revision, r.WorkerID
	}), nil
}

func workerAdminStatusFilterCode(status leapmuxv1.WorkerStatus) (int64, error) {
	switch status {
	case leapmuxv1.WorkerStatus_WORKER_STATUS_UNSPECIFIED:
		return 0, nil
	case leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE:
		return 1, nil
	case leapmuxv1.WorkerStatus_WORKER_STATUS_DELETED:
		return 2, nil
	default:
		return 0, store.ErrInvalidArgument
	}
}

func (s *workerStore) ListAdmin(ctx context.Context, p store.ListWorkersAdminParams) (store.Page[store.WorkerWithOwner], error) {
	status, err := store.WorkerAdminListStatusOf(p.Status)
	if err != nil {
		return store.Page[store.WorkerWithOwner]{}, err
	}
	filter, idGt, fetchLimit, active, empty, err := parseIDPrefixPage(p.IDPrefix, p.Cursor, p.Limit)
	if err != nil {
		return store.Page[store.WorkerWithOwner]{}, err
	}
	if active {
		statusFilter, err := workerAdminStatusFilterCode(status)
		if err != nil {
			return store.Page[store.WorkerWithOwner]{}, err
		}
		userID, emptyUser := optionalUserIDFilter(p.UserID)
		if empty || emptyUser {
			return store.Page[store.WorkerWithOwner]{}, nil
		}
		if filter.Exact {
			return store.QueryPage(ctx, p.Limit,
				func() (gendb.ListWorkersAdminByIDExactParams, error) {
					return gendb.ListWorkersAdminByIDExactParams{
						ID:           filter.Lower,
						UserID:       userID,
						StatusFilter: statusFilter,
					}, nil
				},
				s.conn.q.ListWorkersAdminByIDExact,
				func(r gendb.ListWorkersAdminByIDExactRow) store.WorkerWithOwner {
					return workerWithOwner(r.Worker, r.OwnerUsername, r.OwnerDeleted)
				}, s.conn.queryError)
		}
		return store.QueryPage(ctx, p.Limit,
			func() (gendb.ListWorkersAdminByIDPrefixParams, error) {
				return gendb.ListWorkersAdminByIDPrefixParams{
					IDLo:         filter.Lower,
					IDHi:         filter.Upper,
					IDGt:         idGt,
					UserID:       userID,
					StatusFilter: statusFilter,
					Limit:        fetchLimit,
				}, nil
			},
			s.conn.q.ListWorkersAdminByIDPrefix,
			func(r gendb.ListWorkersAdminByIDPrefixRow) store.WorkerWithOwner {
				return workerWithOwner(r.Worker, r.OwnerUsername, r.OwnerDeleted)
			}, s.conn.queryError)
	}
	switch status {
	case leapmuxv1.WorkerStatus_WORKER_STATUS_UNSPECIFIED, leapmuxv1.WorkerStatus_WORKER_STATUS_ACTIVE:
		if p.UserID != nil {
			return store.QueryPage(ctx, p.Limit,
				func() (gendb.ListWorkersAdminLiveByUserParams, error) {
					return listWorkersAdminLiveByUserParams(*p.UserID, p.Cursor, p.Limit)
				},
				s.conn.q.ListWorkersAdminLiveByUser, fromDBListWorkersAdminLiveByUserRow, s.conn.queryError)
		}
		return store.QueryPage(ctx, p.Limit,
			func() (gendb.ListWorkersAdminLiveParams, error) { return listWorkersAdminLiveParams(p.Cursor, p.Limit) },
			s.conn.q.ListWorkersAdminLive, fromDBListWorkersAdminLiveRow, s.conn.queryError)
	case leapmuxv1.WorkerStatus_WORKER_STATUS_DELETED:
		if p.UserID != nil {
			return store.QueryPage(ctx, p.Limit,
				func() (gendb.ListWorkersAdminDeletedByUserParams, error) {
					return listWorkersAdminDeletedByUserParams(*p.UserID, p.Cursor, p.Limit)
				},
				s.conn.q.ListWorkersAdminDeletedByUser, fromDBListWorkersAdminDeletedByUserRow, s.conn.queryError)
		}
		return store.QueryPage(ctx, p.Limit,
			func() (gendb.ListWorkersAdminDeletedParams, error) {
				return listWorkersAdminDeletedParams(p.Cursor, p.Limit)
			},
			s.conn.q.ListWorkersAdminDeleted, fromDBListWorkersAdminDeletedRow, s.conn.queryError)
	default:
		return store.Page[store.WorkerWithOwner]{}, store.ErrInvalidArgument
	}
}

func (s *workerStore) UpdateLastSeen(ctx context.Context, id string) error {
	return s.conn.queryError(s.conn.q.UpdateWorkerLastSeen(ctx, id))
}

func (s *workerStore) Deregister(ctx context.Context, p store.DeregisterWorkerParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.RegisteredBy)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, nil
	}
	return s.remove(ctx, p.ID, func(q *gendb.Queries) (sql.Result, error) {
		return q.DeregisterWorker(ctx, gendb.DeregisterWorkerParams{
			Now:          sqltime.SQLiteNullTimeOf(time.Now().UTC()),
			ID:           p.ID,
			RegisteredBy: owner,
		})
	})
}

func (s *workerStore) ForceDeregister(ctx context.Context, id string) (int64, error) {
	return s.remove(ctx, id, func(q *gendb.Queries) (sql.Result, error) {
		return q.ForceDeregisterWorker(ctx, gendb.ForceDeregisterWorkerParams{
			Now: sqltime.SQLiteNullTimeOf(time.Now().UTC()),
			ID:  id,
		})
	})
}

func (s *workerStore) MarkDeleted(ctx context.Context, id string) error {
	_, err := s.remove(ctx, id, func(q *gendb.Queries) (sql.Result, error) {
		return q.MarkWorkerDeleted(ctx, gendb.MarkWorkerDeletedParams{
			Now: sqltime.SQLiteNullTimeOf(time.Now().UTC()),
			ID:  id,
		})
	})
	return err
}

// remove runs one statement that soft-deletes the worker id. When the statement
// changed the row, the same transaction deletes what the account store holds for the
// worker; see store.WorkerStore.Deregister.
func (s *workerStore) remove(ctx context.Context, id string, softDelete func(q *gendb.Queries) (sql.Result, error)) (int64, error) {
	var removed int64
	err := (&sqliteStore{conn: s.conn}).RunInTransaction(ctx, func(tx store.Store) error {
		conn := tx.(*sqliteStore).conn
		n, err := conn.rowsAffected(softDelete(conn.q))
		removed = n
		if err != nil || n == 0 {
			return err
		}
		worker, err := tx.Workers().GetByIDIncludeDeleted(ctx, id)
		if err != nil {
			return err
		}
		owner, ok := userid.New(worker.RegisteredBy)
		if !ok {
			return nil // No account store belongs to a Worker without an owner.
		}
		return store.ForgetAccountStoreWorker(ctx, tx, owner, id, time.Now())
	})
	return removed, err
}

func (s *workerStore) MarkAllDeletedByUser(ctx context.Context, registeredBy userid.UserID) error {
	owner, ok := userid.OwnerFilter(registeredBy)
	if !ok {
		// Binding "" here would address every blank-registrant row for
		// deletion; reporting success having deleted nothing is no better.
		return store.ErrInvalidArgument
	}
	return (&sqliteStore{conn: s.conn}).RunInTransaction(ctx, func(tx store.Store) error {
		conn := tx.(*sqliteStore).conn
		if err := conn.queryError(conn.q.MarkAllWorkersDeletedByUser(ctx, gendb.MarkAllWorkersDeletedByUserParams{
			Now:          sqltime.SQLiteNullTimeOf(time.Now().UTC()),
			RegisteredBy: owner,
		})); err != nil {
			return err
		}
		return store.DeleteAccountStore(ctx, tx, registeredBy)
	})
}

func fromDBWorker(w gendb.Worker) *store.Worker {
	return &store.Worker{
		ID:            w.ID,
		AuthTokenHash: w.AuthTokenHash,
		RegisteredBy:  w.RegisteredBy,
		PublicKeys: store.WorkerPublicKeys{
			P521:   w.P521PublicKey,
			Mlkem:  w.MlkemPublicKey,
			Slhdsa: w.SlhdsaPublicKey,
		},
		Status:         store.WorkerStatusOf(w.DeletedAt.Ptr()),
		CreatedAt:      w.CreatedAt.Time,
		LastSeenAt:     w.LastSeenAt.Ptr(),
		AutoRegistered: ptrconv.Int64ToBool(w.AutoRegistered),
		DeletedAt:      w.DeletedAt.Ptr(),

		RegistrationAttemptID: w.RegistrationAttemptID.String,
		RegistrationKeyHash:   w.RegistrationKeyHash,
	}
}

// stringToNull binds an empty attempt identity as SQL NULL, the shape
// the schema CHECKs pair with a NULL digest.
func stringToNull(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

// workerWithOwner is the shared body of the four admin-worker Row mappers. The
// queries select sqlc.embed(w) so every admin Row is {Worker, OwnerUsername};
// this helper keeps the gendb.Worker -> store.Worker mapping in one site, so a
// new workers column edits one place, not four.
func workerWithOwner(w gendb.Worker, ownerUsername string, ownerDeleted bool) store.WorkerWithOwner {
	return store.WorkerWithOwner{Worker: *fromDBWorker(w), OwnerUsername: ownerUsername, OwnerDeleted: ownerDeleted}
}

func fromDBListWorkersAdminLiveRow(r gendb.ListWorkersAdminLiveRow) store.WorkerWithOwner {
	return workerWithOwner(r.Worker, r.OwnerUsername, r.OwnerDeleted)
}

func fromDBListWorkersAdminLiveByUserRow(r gendb.ListWorkersAdminLiveByUserRow) store.WorkerWithOwner {
	return workerWithOwner(r.Worker, r.OwnerUsername, r.OwnerDeleted)
}

func fromDBListWorkersAdminDeletedRow(r gendb.ListWorkersAdminDeletedRow) store.WorkerWithOwner {
	return workerWithOwner(r.Worker, r.OwnerUsername, r.OwnerDeleted)
}

func fromDBListWorkersAdminDeletedByUserRow(r gendb.ListWorkersAdminDeletedByUserRow) store.WorkerWithOwner {
	return workerWithOwner(r.Worker, r.OwnerUsername, r.OwnerDeleted)
}
