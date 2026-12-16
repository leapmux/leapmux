package service_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// TestLayoutAuthChecker_CanUseWorker_RequiresActive pins that the layout
// engine's worker gate rejects a worker that is registered to the caller but is
// no longer ACTIVE -- matching service.WorkerReachAuthorizer.
func TestLayoutAuthChecker_CanUseWorker_RequiresActive(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "owner")
	worker := storetest.SeedWorker(t, st, owner.ID)
	checker := service.NewLayoutAuthChecker(st)
	ctx := context.Background()

	// ACTIVE worker owned by the caller: allowed.
	ok, err := checker.CanUseWorker(ctx, st, worker.ID, owner.ID)
	require.NoError(t, err)
	assert.True(t, ok, "owner may bind a tab to their ACTIVE worker")

	// Deregister transitions the worker to DEREGISTERING while leaving
	// deleted_at NULL; CanUseWorker must deny it.
	n, err := st.Workers().Deregister(ctx, store.DeregisterWorkerParams{
		ID:           worker.ID,
		RegisteredBy: userid.MustNew(owner.ID),
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	ok, err = checker.CanUseWorker(ctx, st, worker.ID, owner.ID)
	require.NoError(t, err)
	assert.False(t, ok, "a deregistering worker must be refused, matching the channel path")
}

// TestLayoutAuthChecker_CanUseWorker_EmptyWorkerIDDenied confirms an empty
// worker ID fails closed.
func TestLayoutAuthChecker_CanUseWorker_EmptyWorkerIDDenied(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "owner")
	checker := service.NewLayoutAuthChecker(st)

	ok, err := checker.CanUseWorker(context.Background(), st, "", owner.ID)
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestLayoutAuthChecker_CanUseWorker_NonOwner confirms a worker registered to a
// different user is refused.
func TestLayoutAuthChecker_CanUseWorker_NonOwner(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "owner")
	other := storetest.SeedUser(t, st, "other")
	worker := storetest.SeedWorker(t, st, owner.ID)
	checker := service.NewLayoutAuthChecker(st)

	ok, err := checker.CanUseWorker(context.Background(), st, worker.ID, other.ID)
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestLayoutAuthChecker_EmptyPrincipalDenies pins that a blank principal denies
// every authorization check rather than minting a zero user ID.
func TestLayoutAuthChecker_EmptyPrincipalDenies(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	owner := storetest.SeedUser(t, st, "owner")
	workspaceID := storetest.SeedWorkspace(t, st, owner.ID, "ws")
	worker := storetest.SeedWorker(t, st, owner.ID)
	checker := service.NewLayoutAuthChecker(st)

	access, err := checker.CanAccessWorkspace(ctx, st, workspaceID, owner.ID)
	require.NoError(t, err)
	require.True(t, access, "the owner must be allowed, or the denials below prove nothing")

	access, err = checker.CanAccessWorkspace(ctx, st, workspaceID, "")
	require.NoError(t, err)
	assert.False(t, access, "a blank principal must not read a workspace")

	ok, err := checker.CanUseWorker(ctx, st, worker.ID, "")
	require.NoError(t, err)
	assert.False(t, ok, "a blank principal must not bind a tab to a worker")
}
