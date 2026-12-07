package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *Suite) testArtifactViewerLifetimes(t *testing.T) {
	placementDenied := errors.New("a viewer workspace was deleted")
	for _, scenario := range []struct {
		label          string
		publish        bool
		deletingTarget bool
	}{
		{label: "publication", publish: true},
		{label: "move out of the workspace"},
		{label: "move into the workspace", deletingTarget: true},
	} {
		t.Run(scenario.label, func(t *testing.T) {
			for _, deletionFirst := range []bool{false, true} {
				label := "placement commits before deletion"
				if deletionFirst {
					label = "deletion commits before placement"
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
					deleted := source
					if scenario.deletingTarget {
						deleted = target
					}

					publish := func(tx store.Store) error {
						workspaces, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{source})
						if err != nil {
							return err
						}
						if workspaces[source].DeletedAt != nil {
							return placementDenied
						}
						return tx.ArtifactViewerLifetimes().Create(ctx, owner, viewer)
					}
					_, err := st.Workspaces().LockForArtifactViewer(ctx, source)
					require.ErrorIs(t, err, store.ErrLockingReadOutsideTransaction)

					place := publish
					if !scenario.publish {
						require.NoError(t, st.RunInTransaction(ctx, publish))
						place = func(tx store.Store) error {
							workspaces, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{target, source})
							if err != nil {
								return err
							}
							prior, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, viewer.TabID)
							if err != nil {
								return err
							}
							if prior.Revoked || workspaces[source].DeletedAt != nil || workspaces[target].DeletedAt != nil {
								return placementDenied
							}
							return tx.ArtifactViewerLifetimes().Move(ctx, owner, viewer.TabID, target)
						}
					}
					deleteWorkspace := func(tx store.Store) error {
						if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{deleted}); err != nil {
							return err
						}
						if _, err := tx.ArtifactViewerLifetimes().RevokeWorkspace(ctx, owner, deleted); err != nil {
							return err
						}
						_, err := tx.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: deleted, OwnerUserID: owner})
						return err
					}

					first, second := place, deleteWorkspace
					if deletionFirst {
						first, second = deleteWorkspace, place
					}
					var secondErr error
					if s.ConcurrentWriteTransactions {
						// Establish a consistent-read snapshot before the
						// other transaction commits. Locking reads must still
						// see the current deleted workspace and viewer rows.
						// Run the pre-commit probe on the first attempt only:
						// CockroachDB retries the transaction callback on
						// SQLSTATE 40001 after `first` has committed, at which
						// point GetByID would fail with ErrNotFound on the
						// soft-deleted workspace before `second` runs.
						var firstAttempt sync.Once
						read, committed := make(chan struct{}), make(chan struct{})
						result := make(chan error, 1)
						go func() {
							result <- st.RunInTransaction(ctx, func(tx store.Store) error {
								waitForCommit := false
								firstAttempt.Do(func() { waitForCommit = true })
								if waitForCommit {
									_, err := tx.Workspaces().GetByID(ctx, deleted)
									close(read)
									if err != nil {
										return err
									}
									select {
									case <-committed:
									case <-ctx.Done():
										return ctx.Err()
									}
								}
								return second(tx)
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

					if deletionFirst {
						require.ErrorIs(t, secondErr, placementDenied)
					} else {
						require.NoError(t, secondErr)
					}
					got, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewer.TabID)
					proofs, proofErr := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{viewer.TabID})
					require.NoError(t, proofErr)
					if scenario.publish && deletionFirst {
						require.ErrorIs(t, err, store.ErrNotFound)
						require.Empty(t, proofs)
						return
					}
					require.NoError(t, err)
					wantWorkspace := source
					if !scenario.publish && !deletionFirst {
						wantWorkspace = target
					}
					require.Equal(t, wantWorkspace, got.WorkspaceID)
					require.Equal(t, wantWorkspace == deleted, got.Revoked)
					if wantWorkspace == deleted {
						require.Equal(t, []string{viewer.TabID}, proofs)
					} else {
						require.Empty(t, proofs)
					}
				})
			}
		})
	}
}

// testArtifactViewerLifetimesRefuseZeroOwner pins the owner guard of every
// lifetime read and write. A zero owner unwraps to "", and "" MATCHES every
// blank-owner row instead of none, so each method must refuse it before it
// binds the owner column.
func (s *Suite) testArtifactViewerLifetimesRefuseZeroOwner(t *testing.T) {
	st := s.NewStore(t)
	owner := userid.MustNew(SeedUser(t, st, "zero-viewer-owner").ID)
	stranger := userid.MustNew(SeedUser(t, st, "zero-viewer-stranger").ID)
	worker := SeedWorker(t, st, owner.String())
	workspace := SeedWorkspace(t, st, owner.String(), "Viewers")
	viewer := store.ArtifactViewerLifetime{TabID: "zero-owner-viewer", WorkerID: worker.ID, WorkspaceID: workspace}
	zero := userid.UserID{}

	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		lifetimes := tx.ArtifactViewerLifetimes()
		_, err := lifetimes.Get(ctx, zero, viewer.TabID)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		_, err = lifetimes.Lock(ctx, zero, viewer.TabID)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		require.ErrorIs(t, lifetimes.Create(ctx, zero, viewer), store.ErrInvalidArgument)
		require.ErrorIs(t, lifetimes.Move(ctx, zero, viewer.TabID, workspace), store.ErrInvalidArgument)
		require.ErrorIs(t, lifetimes.Revoke(ctx, zero, viewer.TabID), store.ErrInvalidArgument)
		_, err = lifetimes.RevokeWorkspace(ctx, zero, workspace)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		_, err = lifetimes.ListRevoked(ctx, zero, worker.ID, []string{viewer.TabID})
		require.ErrorIs(t, err, store.ErrInvalidArgument)

		// Control: the real owner reaches every query, so the refusals above
		// are about the id rather than a broken method.
		require.NoError(t, lifetimes.Create(ctx, owner, viewer))
		_, err = lifetimes.Lock(ctx, owner, viewer.TabID)
		require.NoError(t, err)
		require.NoError(t, lifetimes.Revoke(ctx, owner, viewer.TabID))
		return nil
	}))

	got, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewer.TabID)
	require.NoError(t, err)
	require.True(t, got.Revoked)
	proofs, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{viewer.TabID})
	require.NoError(t, err)
	require.Equal(t, []string{viewer.TabID}, proofs)

	// Another user's id reads none of the owner's rows.
	_, err = st.ArtifactViewerLifetimes().Get(ctx, stranger, viewer.TabID)
	require.ErrorIs(t, err, store.ErrNotFound)
	proofs, err = st.ArtifactViewerLifetimes().ListRevoked(ctx, stranger, worker.ID, []string{viewer.TabID})
	require.NoError(t, err)
	require.Empty(t, proofs)
}
