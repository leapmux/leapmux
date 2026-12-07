package sqlite

import (
	"context"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type artifactViewerLifetimeStore struct {
	conn *sqliteConn
}

func artifactViewerLifetime(row gendb.ArtifactViewerLifetime) store.ArtifactViewerLifetime {
	return store.ArtifactViewerLifetime{
		TabID: row.TabID, WorkerID: row.WorkerID, WorkspaceID: row.WorkspaceID, Revoked: row.Revoked != 0,
	}
}

func (s *artifactViewerLifetimeStore) Get(ctx context.Context, owner userid.UserID, tabID string) (store.ArtifactViewerLifetime, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || tabID == "" {
		return store.ArtifactViewerLifetime{}, store.ErrInvalidArgument
	}
	row, err := s.conn.q.GetArtifactViewerLifetime(ctx, gendb.GetArtifactViewerLifetimeParams{UserID: ownerID, TabID: tabID})
	return artifactViewerLifetime(row), s.conn.queryError(err)
}

func (s *artifactViewerLifetimeStore) Lock(ctx context.Context, owner userid.UserID, tabID string) (store.ArtifactViewerLifetime, error) {
	if !s.conn.inTx() {
		return store.ArtifactViewerLifetime{}, store.ErrLockingReadOutsideTransaction
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || tabID == "" {
		return store.ArtifactViewerLifetime{}, store.ErrInvalidArgument
	}
	row, err := s.conn.q.LockArtifactViewerLifetime(ctx, gendb.LockArtifactViewerLifetimeParams{UserID: ownerID, TabID: tabID})
	return artifactViewerLifetime(row), s.conn.queryError(err)
}

func (s *artifactViewerLifetimeStore) Create(ctx context.Context, owner userid.UserID, viewer store.ArtifactViewerLifetime) error {
	if !s.conn.inTx() {
		return store.ErrLockingReadOutsideTransaction
	}
	if owner.IsZero() || viewer.TabID == "" || viewer.WorkerID == "" || viewer.WorkspaceID == "" || viewer.Revoked {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.CreateArtifactViewerLifetime(ctx, gendb.CreateArtifactViewerLifetimeParams{
		UserID: owner.String(), TabID: viewer.TabID, WorkerID: viewer.WorkerID, WorkspaceID: viewer.WorkspaceID,
	}))
}

func (s *artifactViewerLifetimeStore) Move(ctx context.Context, owner userid.UserID, tabID, workspaceID string) error {
	if !s.conn.inTx() {
		return store.ErrLockingReadOutsideTransaction
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || tabID == "" || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.MoveArtifactViewerLifetime(ctx, gendb.MoveArtifactViewerLifetimeParams{
		UserID: ownerID, TabID: tabID, WorkspaceID: workspaceID,
	}))
}

func (s *artifactViewerLifetimeStore) Revoke(ctx context.Context, owner userid.UserID, tabID string) error {
	if !s.conn.inTx() {
		return store.ErrLockingReadOutsideTransaction
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || tabID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.RevokeArtifactViewerLifetime(ctx, gendb.RevokeArtifactViewerLifetimeParams{
		UserID: ownerID, TabID: tabID,
	}))
}

func (s *artifactViewerLifetimeStore) RevokeWorkspace(ctx context.Context, owner userid.UserID, workspaceID string) ([]store.ArtifactViewerLifetime, error) {
	if !s.conn.inTx() {
		return nil, store.ErrLockingReadOutsideTransaction
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || workspaceID == "" {
		return nil, store.ErrInvalidArgument
	}
	rows, err := s.conn.q.LockActiveArtifactViewersInWorkspace(ctx, gendb.LockActiveArtifactViewersInWorkspaceParams{
		UserID: ownerID, WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	viewers, err := store.RevokeLockedArtifactViewers(rows, func() error {
		return s.conn.q.RevokeArtifactViewersInWorkspace(ctx, gendb.RevokeArtifactViewersInWorkspaceParams{
			UserID: ownerID, WorkspaceID: workspaceID,
		})
	}, artifactViewerLifetime)
	return viewers, s.conn.queryError(err)
}

func (s *artifactViewerLifetimeStore) ListRevoked(ctx context.Context, owner userid.UserID, workerID string, tabIDs []string) ([]string, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok || workerID == "" {
		return nil, store.ErrInvalidArgument
	}
	if len(tabIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListRevokedArtifactViewers(ctx, gendb.ListRevokedArtifactViewersParams{
		UserID: ownerID, WorkerID: workerID, TabIds: tabIDs,
	})
	return rows, s.conn.queryError(err)
}
