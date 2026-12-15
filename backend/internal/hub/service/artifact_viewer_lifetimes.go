package service

import (
	"context"
	"errors"

	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// serviceArtifactViewerAdapter implements layout.ArtifactViewerAdapter directly
// against the active SQL transaction's ArtifactViewerLifetimes store.
type serviceArtifactViewerAdapter struct {
	canClose bool
}

func newServiceArtifactViewerAdapter(canClose bool) layout.ArtifactViewerAdapter {
	return serviceArtifactViewerAdapter{canClose: canClose}
}

func (a serviceArtifactViewerAdapter) Get(ctx context.Context, tx store.Store, owner userid.UserID, tabID string) (store.ArtifactViewerLifetime, error) {
	return tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID)
}

func (a serviceArtifactViewerAdapter) Move(ctx context.Context, tx store.Store, owner userid.UserID, tabID, workspaceID string) error {
	viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return layout.ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.Revoked {
		return layout.ErrArtifactViewerDenied
	}
	if viewer.WorkspaceID == workspaceID {
		return nil
	}
	return tx.ArtifactViewerLifetimes().Move(ctx, owner, tabID, workspaceID)
}

func (a serviceArtifactViewerAdapter) CanCloseArtifactViewers() bool {
	return a.canClose
}

func (a serviceArtifactViewerAdapter) RevokeForClose(ctx context.Context, tx store.Store, owner userid.UserID, tabID, workerID string) error {
	if !a.canClose {
		return layout.ErrArtifactViewerDenied
	}
	viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return layout.ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.WorkerID != workerID {
		return layout.ErrArtifactViewerDenied
	}
	if viewer.Revoked {
		return nil
	}
	return tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID)
}
