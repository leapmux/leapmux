package service_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestArtifactViewerCloseProofSurvivesInventoryAndCompaction(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{
		"live", "omitted raw viewer", "inventory omitted", "compacted",
		"move before source deletion", "source deletion before move",
		"move before target deletion", "target deletion before move",
		"publish before deletion", "deletion before publish",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			publishing := mode == "publish before deletion" || mode == "deletion before publish"
			deletingTarget := mode == "move before target deletion" || mode == "target deletion before move"
			deletionFirst := mode == "source deletion before move" || mode == "target deletion before move" || mode == "deletion before publish"
			racing := publishing || deletingTarget || mode == "move before source deletion" || mode == "source deletion before move"
			var st store.Store
			if racing {
				// Use the real write transaction and independent read connections.
				database, err := sqlite.OpenTestable(filepath.Join(t.TempDir(), "hub.db"))
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, database.Close()) })
				st = database
			} else {
				st = hubtestutil.OpenTestStore(t)
			}
			user := storetest.SeedUser(t, st, "viewer-owner")
			owner := userid.MustNew(user.ID)
			worker, workerToken := hubtestutil.CreateTestWorker(t, st, user.ID)
			otherWorker, otherWorkerToken := hubtestutil.CreateTestWorker(t, st, user.ID)
			workspaces := []string{
				storetest.SeedWorkspace(t, st, user.ID, "Original"),
				storetest.SeedWorkspace(t, st, user.ID, "Moved"),
			}
			journalStore := &artifactViewerTransactionBarrier{Store: st}
			journal := service.NewCRDTJournal(journalStore)
			registry := crdt.NewRegistry(func(ctx context.Context, owner userid.UserID) (*crdt.Manager, error) {
				manager := crdt.NewManager(owner, journal, service.NewCRDTAuthChecker(st), nil, time.Now)
				return manager, manager.Bootstrap(ctx)
			}, nil, crdt.WithManagerIdleTTL(0))
			t.Cleanup(func() { registry.Shutdown(30 * time.Second) })
			manager, err := registry.Get(ctx, owner.String())
			require.NoError(t, err)

			const original, moved, viewerID, fileID = "original", "moved", "viewer", "file"
			const missingTile = "missing-tile"
			for i, tileID := range []string{original, moved} {
				result, err := manager.SubmitInternal(ctx, crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{{
					BatchId: "seed-" + tileID, Ops: []*leapmuxv1.CrdtOp{
						{OpId: "node-" + tileID, Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: &leapmuxv1.SetNodeRegisterOp{NodeId: tileID, Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}}}},
						{OpId: "workspace-" + tileID, Body: &leapmuxv1.CrdtOp_CreateWorkspace{CreateWorkspace: &leapmuxv1.CreateWorkspaceOp{WorkspaceId: workspaces[i], RootNodeId: tileID}}},
					},
				}}})
				require.NoError(t, err)
				require.NotNil(t, result[0].GetCommitted())
			}
			publishRequest := func(tabID string, kind leapmuxv1.TabType) *leapmuxv1.TabPublication {
				return &leapmuxv1.TabPublication{TabType: kind, Creation: &leapmuxv1.TabCreation{
					TabId: tabID, Placement: &leapmuxv1.TabPlacement{
						WorkspaceId: workspaces[0], Destination: &leapmuxv1.TabPlacement_TileId{TileId: original},
						Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
					},
				}}
			}
			publish := func(workerID, tabID string, kind leapmuxv1.TabType) *leapmuxv1.PublishTabResponse {
				t.Helper()
				result, err := manager.PublishTab(ctx, workerID, publishRequest(tabID, kind), nil)
				require.NoError(t, err)
				return result
			}
			const artifactKind = leapmuxv1.TabType_TAB_TYPE_ARTIFACT
			const fileKind = leapmuxv1.TabType_TAB_TYPE_FILE
			if !publishing {
				require.NotNil(t, publish(worker.ID, viewerID, artifactKind).GetPublished())
			}
			require.NotNil(t, publish(worker.ID, fileID, fileKind).GetPublished())
			viewer := &leapmuxv1.TabIdent{TabType: artifactKind, TabId: viewerID}
			file := &leapmuxv1.TabIdent{TabType: fileKind, TabId: fileID}
			svc := service.NewCRDTService(st, registry, nil, nil)
			direct := auth.WithUser(ctx, sessionCaller(user.ID))
			workspaceOnly, ok := authscope.ScopesFromWire([]leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE})
			require.True(t, ok)
			restricted := auth.WithUser(ctx, &auth.UserInfo{ID: owner, Scopes: workspaceOnly})
			agentOnlyScopes, ok := authscope.ScopesFromWire([]leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_AGENT_WRITE})
			require.True(t, ok)
			agentOnly := auth.WithUser(ctx, &auth.UserInfo{ID: owner, Scopes: agentOnlyScopes})
			closeRequest := &leapmuxv1.CloseArtifactViewerRequest{WorkerId: worker.ID, TabId: viewerID}
			delegated := sessionCaller(user.ID)
			delegated.Credential = auth.DelegationCredential("delegated-token", worker.ID)
			_, err = svc.CloseArtifactViewer(auth.WithUser(ctx, delegated), closeRequest)
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(restricted, closeRequest)
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(agentOnly, closeRequest)
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(direct, &leapmuxv1.CloseArtifactViewerRequest{WorkerId: otherWorker.ID, TabId: viewerID})
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(direct, &leapmuxv1.CloseArtifactViewerRequest{WorkerId: worker.ID, TabId: fileID})
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

			submit := func(caller context.Context, batchID string, ops ...*leapmuxv1.CrdtOp) *leapmuxv1.BatchResult {
				t.Helper()
				result, err := svc.SubmitOps(caller, &leapmuxv1.SubmitOpsRequest{Batches: []*leapmuxv1.OpBatch{
					{BatchId: batchID, Epoch: manager.State().GetCurrentEpoch(), Ops: ops},
				}})
				require.NoError(t, err)
				require.Len(t, result.GetResults(), 1)
				return result.GetResults()[0]
			}
			tombstone := func(op string, tab *leapmuxv1.TabIdent) *leapmuxv1.CrdtOp {
				return &leapmuxv1.CrdtOp{OpId: op, Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: tab}}}
			}
			setTile := func(op string, tab *leapmuxv1.TabIdent, tile string) *leapmuxv1.CrdtOp {
				return &leapmuxv1.CrdtOp{OpId: op, Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
					Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_TileId{TileId: tile},
				}}}
			}
			if racing {
				workspaceStore := &artifactViewerTransactionBarrier{Store: st}
				workspace := service.NewWorkspaceService(workspaceStore, nil, nil)
				first := &artifactViewerTransaction{started: make(chan struct{}), wrote: make(chan struct{}), release: make(chan struct{})}
				second := &artifactViewerTransaction{started: make(chan struct{})}
				placementBarrier, deleteBarrier := first, second
				if deletionFirst {
					placementBarrier, deleteBarrier = second, first
				}
				journalStore.next.Store(placementBarrier)
				workspaceStore.next.Store(deleteBarrier)
				deleted := workspaces[0]
				if deletingTarget {
					deleted = workspaces[1]
				}
				type placementResult struct {
					accepted bool
					err      error
				}
				placed, deletedWorkspace := make(chan placementResult, 1), make(chan error, 1)
				placeViewer := func() {
					if publishing {
						response, err := manager.PublishTab(ctx, worker.ID, publishRequest(viewerID, artifactKind), nil)
						placed <- placementResult{accepted: response.GetPublished() != nil, err: err}
						return
					}
					response, err := svc.SubmitOps(direct, &leapmuxv1.SubmitOpsRequest{Batches: []*leapmuxv1.OpBatch{{
						BatchId: "racing-move", Epoch: manager.State().GetCurrentEpoch(),
						Ops: []*leapmuxv1.CrdtOp{setTile("racing-move-op", viewer, moved)},
					}}})
					placed <- placementResult{accepted: len(response.GetResults()) == 1 && response.GetResults()[0].GetCommitted() != nil, err: err}
				}
				deleteWorkspace := func() {
					_, err := workspace.DeleteWorkspace(direct, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: deleted})
					deletedWorkspace <- err
				}
				firstOperation, secondOperation := placeViewer, deleteWorkspace
				if deletionFirst {
					firstOperation, secondOperation = deleteWorkspace, placeViewer
				}
				go firstOperation()
				select {
				case <-first.wrote:
				case <-ctx.Done():
					t.Fatal("the first transaction did not reach its commit barrier")
				}
				go secondOperation()
				select {
				case <-second.started:
				case <-ctx.Done():
					t.Fatal("the second transaction did not start")
				}
				close(first.release)
				require.NoError(t, <-deletedWorkspace)
				result := <-placed
				require.NoError(t, result.err)
				require.Equal(t, !deletionFirst, result.accepted)

				lifetime, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
				proofs, proofErr := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{viewerID})
				require.NoError(t, proofErr)
				tab := manager.State().GetTabs()[viewerID]
				if publishing && deletionFirst {
					require.ErrorIs(t, err, store.ErrNotFound)
					require.Nil(t, tab)
					require.Empty(t, proofs)
					return
				}
				require.NoError(t, err)
				wantWorkspace, wantTile := workspaces[0], original
				if !publishing && !deletionFirst {
					wantWorkspace, wantTile = workspaces[1], moved
				}
				require.Equal(t, wantWorkspace, lifetime.WorkspaceID)
				require.Equal(t, wantTile, tab.GetTileId().GetValue())
				require.Equal(t, wantWorkspace == deleted, lifetime.Revoked)
				if wantWorkspace == deleted {
					require.Equal(t, []string{viewerID}, proofs)
				} else {
					require.Empty(t, proofs)
				}
				return
			}
			refused := submit(restricted, "mixed-denied", tombstone("file-denied", file), tombstone("viewer-denied", viewer))
			require.NotNil(t, refused.GetRejected())
			require.True(t, crdt.HLCIsZero(manager.State().GetTabs()[fileID].GetTombstoneAt()))
			require.True(t, crdt.HLCIsZero(manager.State().GetTabs()[viewerID].GetTombstoneAt()))
			lifetime, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
			require.NoError(t, err)
			require.False(t, lifetime.Revoked)
			for _, replacement := range []string{"", otherWorker.ID} {
				require.NotNil(t, submit(direct, "replace-"+replacement, &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_SetTabRegister{
					SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: viewer, Field: &leapmuxv1.SetTabRegisterOp_WorkerId{WorkerId: replacement}},
				}}).GetRejected())
			}
			require.NotNil(t, submit(direct, "fake", setTile("fake-tab", &leapmuxv1.TabIdent{TabId: "fake", TabType: artifactKind}, original)).GetRejected())
			require.NotNil(t, submit(direct, "move", setTile("move-op", viewer, moved)).GetCommitted())
			lifetime, err = st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
			require.NoError(t, err)
			require.Equal(t, workspaces[1], lifetime.WorkspaceID)

			switch mode {
			case "live":
				batch := submit(direct, "close-and-revive", tombstone("tombstone-for-revive", viewer),
					&leapmuxv1.CrdtOp{OpId: "restore-in-closed-batch", Body: &leapmuxv1.CrdtOp_ReviveTab{
						ReviveTab: &leapmuxv1.ReviveTabOp{Tab: viewer},
					}},
					setTile("restored-tile", viewer, moved),
					&leapmuxv1.CrdtOp{OpId: "restored-worker", Body: &leapmuxv1.CrdtOp_SetTabRegister{
						SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: viewer, Field: &leapmuxv1.SetTabRegisterOp_WorkerId{WorkerId: worker.ID}},
					}},
					&leapmuxv1.CrdtOp{OpId: "restored-position", Body: &leapmuxv1.CrdtOp_SetTabRegister{
						SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: viewer, Field: &leapmuxv1.SetTabRegisterOp_Position{Position: "m"}},
					}})
				require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_FORBIDDEN_WORKSPACE, batch.GetRejected().GetReason())
				require.Equal(t, "restore-in-closed-batch", batch.GetRejected().GetOffendingOpId())
				proofs, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{viewerID})
				require.NoError(t, err)
				require.Empty(t, proofs)
				require.Equal(t, moved, manager.Materialized(crdt.SubscriberFilter{}).GetTabs()[viewerID].GetTileId().GetValue())
				closed := submit(direct, "confirmed", tombstone("file-closed", file), tombstone("viewer-closed", viewer))
				placement := closed.GetCommitted().GetClosedArtifactPlacements()[viewerID]
				require.Equal(t, moved, placement.GetTileId())
				require.Equal(t, workspaces[1], placement.GetWorkspaceId())
				// Retry the same request after the original acknowledgement was lost.
				manager.TickHousekeeping(ctx)
				require.NotContains(t, manager.State().GetTabs(), viewerID)
				replay := submit(direct, "confirmed", tombstone("file-closed", file), tombstone("viewer-closed", viewer))
				replayed := replay.GetCommitted().GetClosedArtifactPlacements()[viewerID]
				require.Equal(t, moved, replayed.GetTileId())
				require.Equal(t, workspaces[1], replayed.GetWorkspaceId())
				require.Equal(t, worker.ID, replayed.GetWorkerId())
				require.Equal(t, closed.GetCommitted().GetCommitted(), replay.GetCommitted().GetCommitted())

				// The same principal can replay using a narrower scope, but
				// that scope cannot read the placement of an artifact close.
				narrow := submit(restricted, "confirmed", tombstone("file-closed", file), tombstone("viewer-closed", viewer))
				require.NotNil(t, narrow.GetCommitted())
				require.Empty(t, narrow.GetCommitted().GetClosedArtifactPlacements())
			case "omitted raw viewer":
				// Simulate a live raw record whose tile no longer resolves.
				manager.SeedStateForTest(func(state *leapmuxv1.UserCrdtState) {
					state.Tabs[viewerID].TileId.Value = missingTile
				})
				require.NotContains(t, manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), viewerID)
				require.True(t, crdt.HLCIsZero(manager.State().GetTabs()[viewerID].GetTombstoneAt()))
			default:
				inventory, err := manager.BeginWorkerTabInventory(ctx, worker.ID)
				require.NoError(t, err)
				inventory.RecordHostedTabs([]*leapmuxv1.TabIdent{file})
				require.NoError(t, manager.FinishWorkerTabInventory(ctx, inventory))
				lifetime, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
				require.NoError(t, err)
				require.False(t, lifetime.Revoked, "inventory absence cannot retire a viewer")
				if mode == "compacted" {
					manager.TickHousekeeping(ctx)
					require.NotContains(t, manager.State().GetTabs(), viewerID)
				}
			}
			for range 2 {
				_, err = svc.CloseArtifactViewer(direct, closeRequest)
				require.NoError(t, err)
			}
			if mode == "omitted raw viewer" {
				require.False(t, crdt.HLCIsZero(manager.State().GetTabs()[viewerID].GetTombstoneAt()))
				setNode := func(opID string, register *leapmuxv1.SetNodeRegisterOp) *leapmuxv1.CrdtOp {
					return &leapmuxv1.CrdtOp{OpId: opID, Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: register}}
				}
				repair := submit(direct, "repair",
					setNode("root-kind", &leapmuxv1.SetNodeRegisterOp{NodeId: moved, Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT}}),
					setNode("root-direction", &leapmuxv1.SetNodeRegisterOp{NodeId: moved, Field: &leapmuxv1.SetNodeRegisterOp_Direction{Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL}}),
					setNode("root-ratios", &leapmuxv1.SetNodeRegisterOp{NodeId: moved, Field: &leapmuxv1.SetNodeRegisterOp_Ratios{Ratios: &leapmuxv1.DoubleList{Values: []float64{1}}}}),
					setNode("tile-kind", &leapmuxv1.SetNodeRegisterOp{NodeId: missingTile, Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}}),
					setNode("tile-parent", &leapmuxv1.SetNodeRegisterOp{NodeId: missingTile, Field: &leapmuxv1.SetNodeRegisterOp_ParentId{ParentId: moved}}),
					setNode("tile-position", &leapmuxv1.SetNodeRegisterOp{NodeId: missingTile, Field: &leapmuxv1.SetNodeRegisterOp_Position{Position: "m"}}))
				require.NotNil(t, repair.GetCommitted(), "%v", repair.GetRejected())
				materialized := manager.Materialized(crdt.SubscriberFilter{})
				require.Contains(t, materialized.GetNodes(), missingTile)
				require.NotContains(t, materialized.GetTabs(), viewerID)
				require.False(t, crdt.HLCIsZero(manager.State().GetTabs()[viewerID].GetTombstoneAt()))
			}
			proven, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{fileID, viewerID})
			require.NoError(t, err)
			require.Equal(t, []string{viewerID}, proven)
			foreignUser := storetest.SeedUser(t, st, "other-viewer-owner")
			foreignOwner := userid.MustNew(foreignUser.ID)
			foreignWorker, foreignToken := hubtestutil.CreateTestWorker(t, st, foreignUser.ID)
			foreignWorkspace := storetest.SeedWorkspace(t, st, foreignUser.ID, "Foreign")
			require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
				if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, foreignOwner, []string{foreignWorkspace}); err != nil {
					return err
				}
				return tx.ArtifactViewerLifetimes().Create(ctx, foreignOwner, store.ArtifactViewerLifetime{
					TabID: viewerID, WorkerID: foreignWorker.ID, WorkspaceID: foreignWorkspace,
				})
			}))
			proofRequest := &leapmuxv1.CheckArtifactViewerRevocationsRequest{TabIds: []string{fileID, viewerID}}
			for _, credential := range []struct {
				token, workerID, ownerID string
				want                     []string
			}{
				{token: workerToken, workerID: worker.ID, ownerID: owner.String(), want: []string{viewerID}},
				{token: otherWorkerToken, workerID: otherWorker.ID, ownerID: owner.String()},
				{token: foreignToken, workerID: foreignWorker.ID, ownerID: foreignOwner.String()},
			} {
				_, err := callUnderServerInfo(ctx, func(callCtx context.Context) error {
					info, _ := connect.CallInfoForServerContext(callCtx)
					info.RequestHeader().Set("Authorization", "Bearer "+credential.token)
					proof, err := newOwnedTabsService(st).CheckArtifactViewerRevocations(callCtx, proofRequest)
					if err != nil {
						return err
					}
					require.Equal(t, credential.ownerID, proof.GetOwnerUserId())
					require.Equal(t, credential.workerID, proof.GetWorkerId())
					require.ElementsMatch(t, credential.want, proof.GetConfirmedTabIds())
					return nil
				})
				require.NoError(t, err)
			}
			manager.TickHousekeeping(ctx)
			require.NotContains(t, manager.State().GetTabs(), viewerID)
			require.NoError(t, st.Workers().MarkDeleted(ctx, worker.ID))
			removed, err := st.Cleanup().HardDeleteWorkersBefore(ctx, time.Now().Add(time.Hour))
			require.NoError(t, err)
			require.EqualValues(t, 1, removed)
			_, err = st.Workers().GetByID(ctx, worker.ID)
			require.ErrorIs(t, err, store.ErrNotFound)
			require.NotNil(t, publish(otherWorker.ID, viewerID, fileKind).GetRejected())
			require.NotNil(t, submit(direct, "revive", &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_ReviveTab{
				ReviveTab: &leapmuxv1.ReviveTabOp{Tab: viewer},
			}}).GetRejected())
		})
	}
}

type artifactViewerTransactionBarrier struct {
	store.Store
	next atomic.Pointer[artifactViewerTransaction]
}

type artifactViewerTransaction struct {
	started chan struct{}
	wrote   chan struct{}
	release chan struct{}
}

func (s *artifactViewerTransactionBarrier) RunInTransaction(ctx context.Context, write func(store.Store) error) error {
	control := s.next.Swap(nil)
	if control == nil {
		return s.Store.RunInTransaction(ctx, write)
	}
	close(control.started)
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		err := write(tx)
		if control.release == nil {
			return err
		}
		close(control.wrote)
		select {
		case <-control.release:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

type artifactViewerHintBarrier struct {
	store.Store
	arrived chan struct{}
	release chan struct{}
	reads   atomic.Int32
}

type artifactViewerHintReader struct {
	store.ArtifactViewerLifetimeStore
	barrier *artifactViewerHintBarrier
}

func (s *artifactViewerHintBarrier) ArtifactViewerLifetimes() store.ArtifactViewerLifetimeStore {
	return artifactViewerHintReader{ArtifactViewerLifetimeStore: s.Store.ArtifactViewerLifetimes(), barrier: s}
}

func (r artifactViewerHintReader) Get(ctx context.Context, owner userid.UserID, tabID string) (store.ArtifactViewerLifetime, error) {
	value, err := r.ArtifactViewerLifetimeStore.Get(ctx, owner, tabID)
	if r.barrier.reads.Add(1) == 1 {
		close(r.barrier.arrived)
		select {
		case <-r.barrier.release:
		case <-ctx.Done():
			return store.ArtifactViewerLifetime{}, ctx.Err()
		}
	}
	return value, err
}

func TestArtifactViewerReceiptCloseRetriesAfterACommittedPlacementChange(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "viewer-owner")
	owner := userid.MustNew(user.ID)
	worker := storetest.SeedWorker(t, st, user.ID)
	source := storetest.SeedWorkspace(t, st, user.ID, "Source")
	target := storetest.SeedWorkspace(t, st, user.ID, "Target")
	const id = "viewer"
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{source}); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
			TabID: id, WorkerID: worker.ID, WorkspaceID: source,
		})
	}))
	barrier := &artifactViewerHintBarrier{Store: st, arrived: make(chan struct{}), release: make(chan struct{})}
	journal := service.NewCRDTJournal(barrier)
	closed := make(chan error, 1)
	go func() { closed <- journal.ConfirmArtifactViewerClose(ctx, owner.String(), worker.ID, id) }()
	select {
	case <-barrier.arrived:
	case <-ctx.Done():
		t.Fatal("the receipt-only close did not read its hint")
	}
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{target, source}); err != nil {
			return err
		}
		if _, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, id); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Move(ctx, owner, id, target)
	}))
	workspace := service.NewWorkspaceService(st, nil, nil)
	caller := auth.WithUser(ctx, sessionCaller(user.ID))
	_, err := workspace.DeleteWorkspace(caller, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: source})
	require.NoError(t, err)
	close(barrier.release)
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the receipt-only close did not retry")
	}
	require.EqualValues(t, 2, barrier.reads.Load())
	viewer, err := st.ArtifactViewerLifetimes().Get(ctx, owner, id)
	require.NoError(t, err)
	require.True(t, viewer.Revoked)
	require.Equal(t, target, viewer.WorkspaceID)
	_, err = workspace.DeleteWorkspace(caller, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: target})
	require.NoError(t, err)
	require.NoError(t, journal.ConfirmArtifactViewerClose(ctx, owner.String(), worker.ID, id))
}
