package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type sshHostStore struct {
	conn *sqliteConn
}

var _ store.SshHostStore = (*sshHostStore)(nil)

func (c *sqliteConn) fromDBSshHost(row gendb.SshHost) (store.SshHost, error) {
	cfg, err := sqlutil.OpenSshHostConfig(c.ks, row.ID, row.ConfigPayload)
	if err != nil {
		return store.SshHost{}, err
	}
	return store.SshHost{
		ID:              row.ID,
		OwnerUserID:     row.OwnerUserID,
		WorkerID:        row.WorkerID.String,
		Config:          cfg,
		BinarySource:    row.BinarySource,
		TransportMode:   row.TransportMode,
		AutoConnect:     row.AutoConnect != 0,
		CreatedAt:       row.CreatedAt.Time,
		UpdatedAt:       row.UpdatedAt.Time,
		LastConnectedAt: row.LastConnectedAt.Ptr(),
	}, nil
}

func (s *sshHostStore) Create(ctx context.Context, p store.CreateSshHostParams) error {
	target := p.CanonicalTarget
	if target == "" {
		target = p.Config.Target
	}
	if p.ID == "" || p.OwnerUserID.IsZero() || target == "" {
		return store.ErrInvalidArgument
	}
	payload, err := sqlutil.SealSshHostConfig(s.conn.ks, p.ID, p.Config)
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.CreateSshHost(ctx, gendb.CreateSshHostParams{
		ID:            p.ID,
		OwnerUserID:   p.OwnerUserID.String(),
		TargetHash:    store.SshTargetHash(p.OwnerUserID, target),
		ConfigPayload: payload,
		BinarySource:  p.BinarySource,
		TransportMode: p.TransportMode,
		AutoConnect:   ptrconv.BoolToInt64(p.AutoConnect),
	}))
}

func (s *sshHostStore) GetByID(ctx context.Context, id string) (*store.SshHost, error) {
	if id == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetSshHostByID(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBSshHost(row)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *sshHostStore) GetByOwnerAndTarget(ctx context.Context, ownerUserID userid.UserID, target string) (*store.SshHost, error) {
	owner, ok := userid.OwnerFilter(ownerUserID)
	if !ok || target == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetSshHostByOwnerAndTargetHash(ctx, gendb.GetSshHostByOwnerAndTargetHashParams{
		OwnerUserID: owner,
		TargetHash:  store.SshTargetHash(ownerUserID, target),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBSshHost(row)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *sshHostStore) GetByWorkerID(ctx context.Context, workerID string) (*store.SshHost, error) {
	if workerID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetSshHostByWorkerID(ctx, stringToNull(workerID))
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBSshHost(row)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *sshHostStore) ListByOwner(ctx context.Context, ownerUserID userid.UserID) ([]store.SshHost, error) {
	owner, ok := userid.OwnerFilter(ownerUserID)
	if !ok {
		return nil, nil
	}
	rows, err := s.conn.q.ListSshHostsByOwner(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSliceErr(rows, s.conn.fromDBSshHost)
}

func (s *sshHostStore) ListAutoConnect(ctx context.Context, adminOnly bool) ([]store.SshHost, error) {
	var (
		rows []gendb.SshHost
		err  error
	)
	if adminOnly {
		rows, err = s.conn.q.ListAutoConnectAdminSshHosts(ctx)
	} else {
		rows, err = s.conn.q.ListAutoConnectSshHosts(ctx)
	}
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSliceErr(rows, s.conn.fromDBSshHost)
}

func (s *sshHostStore) Update(ctx context.Context, p store.UpdateSshHostParams) error {
	target := p.CanonicalTarget
	if target == "" {
		target = p.Config.Target
	}
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if p.ID == "" || !ok || target == "" {
		return store.ErrInvalidArgument
	}
	payload, err := sqlutil.SealSshHostConfig(s.conn.ks, p.ID, p.Config)
	if err != nil {
		return err
	}
	n, err := s.conn.q.UpdateSshHost(ctx, gendb.UpdateSshHostParams{
		TargetHash:    store.SshTargetHash(p.OwnerUserID, target),
		ConfigPayload: payload,
		BinarySource:  p.BinarySource,
		TransportMode: p.TransportMode,
		AutoConnect:   ptrconv.BoolToInt64(p.AutoConnect),
		ID:            p.ID,
		OwnerUserID:   owner,
	})
	if err != nil {
		return s.conn.queryError(err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *sshHostStore) SetWorkerID(ctx context.Context, id string, workerID *string, connectedAt *time.Time) error {
	if id == "" {
		return store.ErrInvalidArgument
	}
	var nullWorker sql.NullString
	if workerID != nil && *workerID != "" {
		nullWorker = sql.NullString{String: *workerID, Valid: true}
	}
	n, err := s.conn.q.SetSshHostWorkerID(ctx, gendb.SetSshHostWorkerIDParams{
		WorkerID:        nullWorker,
		LastConnectedAt: sqltime.NewSQLiteNullTime(connectedAt),
		ID:              id,
	})
	if err != nil {
		return s.conn.queryError(err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *sshHostStore) ClearWorkerID(ctx context.Context, workerID string) (*store.SshHost, error) {
	if workerID == "" {
		return nil, nil
	}
	var cleared *store.SshHost
	err := s.conn.withTransaction(ctx, func(conn *sqliteConn) error {
		row, err := conn.q.GetSshHostByWorkerID(ctx, stringToNull(workerID))
		if err != nil {
			mapped := conn.queryError(err)
			if errors.Is(mapped, store.ErrNotFound) {
				cleared = nil
				return nil
			}
			return mapped
		}
		if _, err := conn.q.ClearSshHostWorkerID(ctx, stringToNull(workerID)); err != nil {
			return conn.queryError(err)
		}
		host, err := conn.fromDBSshHost(row)
		if err != nil {
			return err
		}
		host.WorkerID = ""
		cleared = &host
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cleared, nil
}

func (s *sshHostStore) Delete(ctx context.Context, id string) error {
	if id == "" {
		return store.ErrInvalidArgument
	}
	n, err := s.conn.q.DeleteSshHost(ctx, id)
	if err != nil {
		return s.conn.queryError(err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *sshHostStore) DeleteByOwner(ctx context.Context, ownerUserID userid.UserID) error {
	owner, ok := userid.OwnerFilter(ownerUserID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteSshHostsByOwner(ctx, owner))
}
