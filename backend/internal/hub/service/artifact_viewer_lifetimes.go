package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

var errArtifactViewerPlacementChanged = errors.New("artifact viewer changed workspace while acquiring its lock")

type artifactViewerWrites struct {
	places       map[string]crdt.TabIndexRow
	closes       map[string]string
	publication  *leapmuxv1.PublishedTab
	ids          []string
	workspaceIDs []string
	hints        map[string]store.ArtifactViewerLifetime
	newTabIDs    []string
}

// prepareArtifactViewerWrites reads workspace hints outside the write
// transaction. It never makes a mutation decision using these reads.
func (j *crdtJournal) prepareArtifactViewerWrites(ctx context.Context, owner userid.UserID, commit crdt.CommitBatch) (artifactViewerWrites, error) {
	writes := artifactViewerWrites{
		closes: commit.ArtifactCloses, places: make(map[string]crdt.TabIndexRow),
		hints:     make(map[string]store.ArtifactViewerLifetime),
		newTabIDs: commit.NewTabIDs,
	}
	if commit.Publication != nil {
		published := commit.Publication.Response.GetPublished()
		if published.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			writes.publication = published
		}
	}
	for _, row := range commit.IndexDiff.Upserts {
		if row.TabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			writes.places[row.TabID] = row
			writes.workspaceIDs = append(writes.workspaceIDs, row.WorkspaceID)
			writes.ids = append(writes.ids, row.TabID)
		}
	}
	for tabID := range writes.closes {
		writes.ids = append(writes.ids, tabID)
	}
	if writes.publication != nil {
		placement, exists := writes.places[writes.publication.GetTab().GetTabId()]
		if !exists || placement.WorkerID != commit.Publication.WorkerID || placement.WorkspaceID != writes.publication.GetWorkspaceId() {
			return artifactViewerWrites{}, crdt.ErrArtifactViewerDenied
		}
	}

	slices.Sort(writes.ids)
	writes.ids = slices.Compact(writes.ids)
	for _, tabID := range writes.ids {
		hint, err := j.store.ArtifactViewerLifetimes().Get(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return artifactViewerWrites{}, err
		}
		writes.hints[tabID] = hint
		writes.workspaceIDs = append(writes.workspaceIDs, hint.WorkspaceID)
	}
	return writes, nil
}

func (w artifactViewerWrites) apply(ctx context.Context, tx store.Store, owner userid.UserID) error {
	if len(w.ids) == 0 && len(w.newTabIDs) == 0 {
		return nil
	}
	workspaces, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, w.workspaceIDs)
	if errors.Is(err, store.ErrNotFound) {
		return crdt.ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	viewers := tx.ArtifactViewerLifetimes()
	for _, tabID := range w.newTabIDs {
		if _, managed := w.places[tabID]; managed {
			continue
		}
		// A compacted tab has no CRDT record to enforce the reservation.
		// Look it up even when this request describes a different kind.
		_, err := viewers.Get(ctx, owner, tabID)
		if err == nil {
			return crdt.ErrArtifactViewerDenied
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	for _, tabID := range w.ids {
		viewer, err := viewers.Lock(ctx, owner, tabID)
		if w.publication.GetTab().GetTabId() == tabID {
			if err == nil {
				return crdt.ErrArtifactViewerDenied
			}
			if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			placement := w.places[tabID]
			if !liveArtifactWorkspace(workspaces[placement.WorkspaceID]) {
				return crdt.ErrArtifactViewerDenied
			}
			if err := viewers.Create(ctx, owner, store.ArtifactViewerLifetime{
				TabID: tabID, WorkerID: placement.WorkerID, WorkspaceID: placement.WorkspaceID,
			}); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, store.ErrNotFound) {
			return crdt.ErrArtifactViewerDenied
		}
		if err != nil {
			return err
		}
		if viewer.WorkspaceID != w.hints[tabID].WorkspaceID {
			return errArtifactViewerPlacementChanged
		}
		if worker, closing := w.closes[tabID]; closing {
			if _, placing := w.places[tabID]; placing || worker == "" || viewer.WorkerID != worker {
				return crdt.ErrArtifactViewerDenied
			}
			if !viewer.Revoked {
				if !liveArtifactWorkspace(workspaces[viewer.WorkspaceID]) {
					return crdt.ErrArtifactViewerDenied
				}
				if err := viewers.Revoke(ctx, owner, tabID); err != nil {
					return err
				}
			}
			continue
		}
		placement := w.places[tabID]
		if viewer.Revoked || viewer.WorkerID != placement.WorkerID ||
			!liveArtifactWorkspace(workspaces[viewer.WorkspaceID]) || !liveArtifactWorkspace(workspaces[placement.WorkspaceID]) {
			return crdt.ErrArtifactViewerDenied
		}
		if viewer.WorkspaceID != placement.WorkspaceID {
			if err := viewers.Move(ctx, owner, tabID, placement.WorkspaceID); err != nil {
				return err
			}
		}
	}
	return nil
}

func liveArtifactWorkspace(workspace *store.Workspace) bool {
	return workspace != nil && workspace.DeletedAt == nil
}

// ConfirmArtifactViewerClose records a receipt-only close after the canonical
// writer has established that there is no live CRDT record to tombstone.
func (j *crdtJournal) ConfirmArtifactViewerClose(ctx context.Context, userID, workerID, tabID string) error {
	owner, err := mintTenant(userID)
	if err != nil {
		return err
	}
	for range 4 {
		hint, err := j.store.ArtifactViewerLifetimes().Get(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			return crdt.ErrArtifactViewerDenied
		}
		if err != nil {
			return err
		}
		if hint.WorkerID != workerID {
			return crdt.ErrArtifactViewerDenied
		}
		err = j.store.RunInTransaction(ctx, func(tx store.Store) error {
			workspaces, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{hint.WorkspaceID})
			if errors.Is(err, store.ErrNotFound) {
				return crdt.ErrArtifactViewerDenied
			}
			if err != nil {
				return err
			}
			viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
			if errors.Is(err, store.ErrNotFound) {
				return crdt.ErrArtifactViewerDenied
			}
			if err != nil {
				return err
			}
			if viewer.WorkerID != workerID {
				return crdt.ErrArtifactViewerDenied
			}
			if viewer.WorkspaceID != hint.WorkspaceID {
				return errArtifactViewerPlacementChanged
			}
			if viewer.Revoked {
				return nil
			}
			if !liveArtifactWorkspace(workspaces[viewer.WorkspaceID]) {
				return crdt.ErrArtifactViewerDenied
			}
			return tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID)
		})
		if !errors.Is(err, errArtifactViewerPlacementChanged) {
			return err
		}
	}
	return fmt.Errorf("confirm artifact viewer close: %w", errArtifactViewerPlacementChanged)
}
