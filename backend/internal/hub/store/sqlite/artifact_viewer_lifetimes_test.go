package sqlite

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// LockArtifactViewerWorkspaces is the ownership check of every viewer
// placement, move and workspace deletion. A zero owner must lock nothing, and
// another user's workspace must read as absent rather than as locked.
func TestLockArtifactViewerWorkspacesRefusesZeroAndForeignOwners(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := OpenTestable(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))
	owner := userid.MustNew(storetest.SeedUser(t, st, "viewer-lock-owner").ID)
	stranger := userid.MustNew(storetest.SeedUser(t, st, "viewer-lock-stranger").ID)
	workspace := storetest.SeedWorkspace(t, st, owner.String(), "Owned")

	lock := func(caller userid.UserID) (map[string]*store.Workspace, error) {
		var locked map[string]*store.Workspace
		err := st.RunInTransaction(ctx, func(tx store.Store) error {
			var err error
			locked, err = store.LockArtifactViewerWorkspaces(ctx, tx, caller, []string{workspace})
			return err
		})
		return locked, err
	}

	_, err = lock(userid.UserID{})
	require.ErrorIs(t, err, store.ErrInvalidArgument, "a zero caller owns nothing")
	_, err = lock(stranger)
	require.ErrorIs(t, err, store.ErrNotFound, "another user's workspace must not lock")

	// Control: the owner locks the workspace, so the refusals above are about
	// the caller rather than a broken lock.
	locked, err := lock(owner)
	require.NoError(t, err)
	require.Contains(t, locked, workspace)
}
