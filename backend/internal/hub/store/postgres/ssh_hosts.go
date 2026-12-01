package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/postgres/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime/pgtime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type sshHostStore struct {
	conn *pgConn
}

var _ store.SshHostStore = (*sshHostStore)(nil)

func (c *pgConn) fromDBSshHost(row gendb.SshHost) (store.SshHost, error) {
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
		AutoConnect:     row.AutoConnect,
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
	return mapErr(s.conn.q.CreateSshHost(ctx, gendb.CreateSshHostParams{
		ID:            p.ID,
		OwnerUserID:   p.OwnerUserID.String(),
		TargetHash:    store.SshTargetHash(p.OwnerUserID, target),
		ConfigPayload: payload,
		BinarySource:  p.BinarySource,
		TransportMode: p.TransportMode,
		AutoConnect:   p.AutoConnect,
	}))
}

func (s *sshHostStore) GetByID(ctx context.Context, id string) (*store.SshHost, error) {
	if id == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetSshHostByID(ctx, id)
	if err != nil {
		return nil, mapErr(err)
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
		return nil, mapErr(err)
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
	row, err := s.conn.q.GetSshHostByWorkerID(ctx, stringToText(workerID))
	if err != nil {
		return nil, mapErr(err)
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
		return nil, mapErr(err)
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
		return nil, mapErr(err)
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
		AutoConnect:   p.AutoConnect,
		ID:            p.ID,
		OwnerUserID:   owner,
	})
	if err != nil {
		return mapErr(err)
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
	var textWorker pgtype.Text
	if workerID != nil && *workerID != "" {
		textWorker = pgtype.Text{String: *workerID, Valid: true}
	}
	n, err := s.conn.q.SetSshHostWorkerID(ctx, gendb.SetSshHostWorkerIDParams{
		WorkerID:        textWorker,
		LastConnectedAt: pgtime.NewNull(connectedAt),
		ID:              id,
	})
	if err != nil {
		return mapErr(err)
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
	err := s.conn.withTransaction(ctx, func(conn *pgConn) error {
		row, err := conn.q.GetSshHostByWorkerID(ctx, stringToText(workerID))
		if err != nil {
			mapped := mapErr(err)
			if errors.Is(mapped, store.ErrNotFound) {
				cleared = nil
				return nil
			}
			return mapped
		}
		if _, err := conn.q.ClearSshHostWorkerID(ctx, stringToText(workerID)); err != nil {
			return mapErr(err)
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
		return mapErr(err)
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
	return mapErr(s.conn.q.DeleteSshHostsByOwner(ctx, owner))
}
