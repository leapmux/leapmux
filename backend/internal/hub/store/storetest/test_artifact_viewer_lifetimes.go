package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testArtifactViewerLifetimes(t *testing.T) {
	moveDenied := errors.New("the source workspace was deleted")
	for _, deletionFirst := range []bool{false, true} {
		label := "move commits before source deletion"
		if deletionFirst {
			label = "source deletion commits before move"
		}
		t.Run(label, func(t *testing.T) {
			st := s.NewStore(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			owner := userid.MustNew(SeedUser(t, st, "viewer-owner").ID)
			worker := SeedWorker(t, st, owner.String())
			source := SeedWorkspace(t, st, owner.String(), "Source")
			target := SeedWorkspace(t, st, owner.String(), "Target")
			viewer := store.ArtifactViewerLifetime{TabID: "viewer", WorkerID: worker.ID, WorkspaceID: source}

			_, err := st.Workspaces().LockForArtifactViewer(ctx, source)
			require.ErrorIs(t, err, store.ErrLockingReadOutsideTransaction)
			require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
				if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{source}); err != nil {
					return err
				}
				return tx.ArtifactViewerLifetimes().Create(ctx, owner, viewer)
			}))

			move := func(tx store.Store) error {
				workspaces, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{target, source})
				if err != nil {
					return err
				}
				prior, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, viewer.TabID)
				if err != nil {
					return err
				}
				if prior.Revoked || workspaces[source].DeletedAt != nil {
					return moveDenied
				}
				return tx.ArtifactViewerLifetimes().Move(ctx, owner, viewer.TabID, target)
			}
			deleteSource := func(tx store.Store) error {
				if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{source}); err != nil {
					return err
				}
				if _, err := tx.ArtifactViewerLifetimes().RevokeWorkspace(ctx, owner, source); err != nil {
					return err
				}
				_, err := tx.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: source, OwnerUserID: owner})
				return err
			}

			first, second := move, deleteSource
			if deletionFirst {
				first, second = deleteSource, move
			}
			var secondErr error
			if s.ConcurrentWriteTransactions {
				// Establish an older consistent-read snapshot before the
				// first transaction commits. The second operation must read
				// current workspace and viewer rows under its locks.
				var once sync.Once
				read, committed := make(chan struct{}), make(chan struct{})
				result := make(chan error, 1)
				go func() {
					result <- st.RunInTransaction(ctx, func(tx store.Store) error {
						_, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, viewer.TabID)
						once.Do(func() { close(read) })
						if err != nil {
							return err
						}
						select {
						case <-committed:
							return second(tx)
						case <-ctx.Done():
							return ctx.Err()
						}
					})
				}()
				select {
				case <-read:
				case err := <-result:
					t.Fatalf("second transaction exited before its first read: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				err := st.RunInTransaction(ctx, first)
				close(committed)
				secondErr = <-result
				require.NoError(t, err)
			} else {
				require.NoError(t, st.RunInTransaction(ctx, first))
				secondErr = st.RunInTransaction(ctx, second)
			}
			got, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewer.TabID)
			require.NoError(t, err)
			proofs, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{viewer.TabID})
			require.NoError(t, err)
			if deletionFirst {
				require.ErrorIs(t, secondErr, moveDenied)
				require.True(t, got.Revoked)
				require.Equal(t, source, got.WorkspaceID)
				require.Equal(t, []string{viewer.TabID}, proofs)
			} else {
				require.NoError(t, secondErr)
				require.False(t, got.Revoked)
				require.Equal(t, target, got.WorkspaceID)
				require.Empty(t, proofs)
			}
		})
	}
}
