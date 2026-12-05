package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// ArtifactViewerLifetime reserves one viewer ID for its original Worker.
// The Hub never receives the artifact or revision ID.
type ArtifactViewerLifetime struct {
	TabID       string
	WorkerID    string
	WorkspaceID string
	Revoked     bool
}

type ArtifactViewerLifetimeStore interface {
	Get(ctx context.Context, owner userid.UserID, tabID string) (ArtifactViewerLifetime, error)
	// Lock and the mutation methods require a transaction. Lock the workspace
	// rows first, then lock the viewer rows in sorted tab-ID order.
	Lock(ctx context.Context, owner userid.UserID, tabID string) (ArtifactViewerLifetime, error)
	Create(ctx context.Context, owner userid.UserID, viewer ArtifactViewerLifetime) error
	Move(ctx context.Context, owner userid.UserID, tabID, workspaceID string) error
	Revoke(ctx context.Context, owner userid.UserID, tabID string) error
	// RevokeWorkspace returns the viewers that this call revoked.
	RevokeWorkspace(ctx context.Context, owner userid.UserID, workspaceID string) ([]ArtifactViewerLifetime, error)
	ListRevoked(ctx context.Context, owner userid.UserID, workerID string, tabIDs []string) ([]string, error)
}

// RevokeLockedArtifactViewers returns the active viewers that the write revokes.
// The caller must lock the supplied rows and revoke them in the same transaction.
func RevokeLockedArtifactViewers[Row any](rows []Row, revoke func() error, lifetime func(Row) ArtifactViewerLifetime) ([]ArtifactViewerLifetime, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	if err := revoke(); err != nil {
		return nil, err
	}
	result := make([]ArtifactViewerLifetime, 0, len(rows))
	for _, row := range rows {
		viewer := lifetime(row)
		viewer.Revoked = true
		result = append(result, viewer)
	}
	return result, nil
}

// LockArtifactViewerWorkspaces acquires the workspace locks in one order across
// publication, moves, receipt-only closes and deletion. The caller must hold a
// store transaction and check whether each locked workspace is still live.
// Missing workspaces are absent from the returned map.
func LockArtifactViewerWorkspaces(ctx context.Context, tx Store, owner userid.UserID, ids []string) (map[string]*Workspace, error) {
	workspaces := make(map[string]*Workspace, len(ids))
	if owner.IsZero() {
		return nil, ErrInvalidArgument
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if id == "" {
			return nil, ErrInvalidArgument
		}
		workspace, err := tx.Workspaces().LockForArtifactViewer(ctx, id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("lock artifact viewer workspace: %w", err)
		}
		if !owner.Matches(workspace.OwnerUserID) {
			return nil, ErrNotFound
		}
		workspaces[id] = workspace
	}
	return workspaces, nil
}
