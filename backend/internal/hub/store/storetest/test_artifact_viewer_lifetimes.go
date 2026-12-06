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
