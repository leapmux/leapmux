package service

import (
	"context"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// layoutAuthChecker implements layout.AuthChecker against the Hub store.
// Workspace access is owner-only; worker usage requires ownership and ACTIVE
// status so missing, deleted, foreign, and DEREGISTERING Workers fail closed.
type layoutAuthChecker struct {
	store store.Store
}

// NewLayoutAuthChecker returns the AuthChecker backing layout.Engine.
func NewLayoutAuthChecker(st store.Store) layout.AuthChecker {
	return &layoutAuthChecker{store: st}
}

func (a *layoutAuthChecker) CanAccessWorkspace(ctx context.Context, tx store.Store, workspaceID, principalID string) (bool, error) {
	uid, ok := userid.New(principalID)
	if !ok {
		return false, nil
	}
	st := tx
	if st == nil {
		st = a.store
	}
	return auth.WorkspaceCanAccess(ctx, st, workspaceID, uid)
}

func (a *layoutAuthChecker) CanUseWorker(ctx context.Context, tx store.Store, workerID, principalID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	uid, ok := userid.New(principalID)
	if !ok {
		return false, nil
	}
	st := tx
	if st == nil {
		st = a.store
	}
	w, ok, err := auth.WorkerCanUse(ctx, st, workerID, uid)
	if err != nil {
		return false, err
	}
	if !ok || w == nil {
		return false, nil
	}
	return auth.WorkerUsableNow(w), nil
}
