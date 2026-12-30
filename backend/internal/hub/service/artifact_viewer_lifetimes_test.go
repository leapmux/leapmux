package service_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestArtifactViewerCloseProofSurvivesInventoryAndRace(t *testing.T) {
	t.Parallel()
	for _, artifactKind := range artifactViewerKinds {
		t.Run(artifactKind.String(), func(t *testing.T) {
			t.Parallel()
			testArtifactViewerCloseProof(t, artifactKind)
		})
	}
}

// artifactViewerKinds are the tab types whose lifetime the Hub records.
var artifactViewerKinds = []leapmuxv1.TabType{
	leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
}

func testArtifactViewerCloseProof(t *testing.T, artifactKind leapmuxv1.TabType) {
	for _, mode := range []string{
		"live", "inventory omitted",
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
			wsSvc := service.NewWorkspaceService(st, nil)
			direct := auth.WithUser(ctx, sessionCaller(user.ID))

			createWS := func(title string) (string, string) {
				resp, err := wsSvc.CreateWorkspace(direct, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
				require.NoError(t, err)
				wsRow, err := st.Workspaces().GetByID(ctx, resp.GetWorkspace().GetId())
				require.NoError(t, err)
				return wsRow.ID, wsRow.RootNodeID
			}
			ws0, original := createWS("Original")
			ws1, moved := createWS("Moved")
			workspaces := []string{ws0, ws1}

			engineStore := &artifactViewerTransactionBarrier{Store: st}
			broadcaster := syncbus.NewMemoryBroadcaster()
			t.Cleanup(broadcaster.Close)
			engine := layout.NewEngine(engineStore, broadcaster, service.NewLayoutAuthChecker(st))
			t.Cleanup(engine.Close)

			const viewerID, fileID = "viewer", "file"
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
				result, err := engine.PublishTab(ctx, owner, workerID, publishRequest(tabID, kind), nil)
				require.NoError(t, err)
				return result
			}
			const fileKind = leapmuxv1.TabType_TAB_TYPE_FILE
			if !publishing {
				require.NotNil(t, publish(worker.ID, viewerID, artifactKind).GetPublished())
			}
			require.NotNil(t, publish(worker.ID, fileID, fileKind).GetPublished())
			viewer := &leapmuxv1.TabIdent{TabType: artifactKind, TabId: viewerID}
			file := &leapmuxv1.TabIdent{TabType: fileKind, TabId: fileID}
			svc := service.NewLayoutService(st, engine, nil, nil)

			workspaceOnly, ok := authscope.ScopesFromWire([]leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE})
			require.True(t, ok)
			restricted := auth.WithUser(ctx, &auth.UserInfo{ID: owner, Scopes: workspaceOnly})
			agentOnlyScopes, ok := authscope.ScopesFromWire([]leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_AGENT_WRITE})
			require.True(t, ok)
			agentOnly := auth.WithUser(ctx, &auth.UserInfo{ID: owner, Scopes: agentOnlyScopes})
			closeRequest := &leapmuxv1.CloseArtifactViewerRequest{WorkerId: worker.ID, TabId: viewerID}
			delegated := sessionCaller(user.ID)
			delegated.Credential = auth.DelegationCredential("delegated-token", worker.ID)
			_, err := svc.CloseArtifactViewer(auth.WithUser(ctx, delegated), closeRequest)
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(restricted, closeRequest)
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(agentOnly, closeRequest)
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(direct, &leapmuxv1.CloseArtifactViewerRequest{WorkerId: otherWorker.ID, TabId: viewerID})
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			_, err = svc.CloseArtifactViewer(direct, &leapmuxv1.CloseArtifactViewerRequest{WorkerId: worker.ID, TabId: fileID})
			require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

			execCmd := func(caller context.Context, key string, cmd *leapmuxv1.LayoutCommand) *leapmuxv1.LayoutCommandResult {
				t.Helper()
				result, err := svc.ExecuteLayoutCommands(caller, &leapmuxv1.ExecuteLayoutCommandsRequest{
					ClientId: "test-client:layout",
					Commands: []*leapmuxv1.LayoutCommandEnvelope{{IdempotencyKey: key, Command: cmd}},
				})
				require.NoError(t, err)
				require.Len(t, result.GetResults(), 1)
				return result.GetResults()[0]
			}
			moveCmd := func(tab *leapmuxv1.TabIdent, tileID string) *leapmuxv1.LayoutCommand {
				return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{
					MoveTab: &leapmuxv1.MoveTabCommand{Tab: tab, TargetTileId: tileID, SourceTileId: original, SourceWorkspaceId: ws0, TargetWorkspaceId: ws1},
				}}
			}
			closeCmd := func(tabs ...*leapmuxv1.TabIdent) *leapmuxv1.LayoutCommand {
				return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: tabs},
				}}
			}

			if racing {
				workspaceStore := &artifactViewerTransactionBarrier{Store: st}
				workspace := service.NewWorkspaceService(workspaceStore, nil)
				first := &artifactViewerTransaction{started: make(chan struct{}), wrote: make(chan struct{}), release: make(chan struct{})}
				second := &artifactViewerTransaction{started: make(chan struct{})}
				placementBarrier, deleteBarrier := first, second
				if deletionFirst {
					placementBarrier, deleteBarrier = second, first
				}
				engineStore.next.Store(placementBarrier)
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
						response, err := engine.PublishTab(ctx, owner, worker.ID, publishRequest(viewerID, artifactKind), nil)
						placed <- placementResult{accepted: response.GetPublished() != nil, err: err}
						return
					}
					response, err := svc.ExecuteLayoutCommands(direct, &leapmuxv1.ExecuteLayoutCommandsRequest{
						ClientId: "test-client:layout",
						Commands: []*leapmuxv1.LayoutCommandEnvelope{{
							IdempotencyKey: "racing-move",
							Command:        moveCmd(viewer, moved),
						}},
					})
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
				tab, tabErr := st.Layout().GetTab(ctx, owner, viewerID)
				if publishing && deletionFirst {
					require.ErrorIs(t, err, store.ErrNotFound)
					require.ErrorIs(t, tabErr, store.ErrNotFound)
					require.Empty(t, proofs)
					return
				}
				require.NoError(t, err)
				wantWorkspace, wantTile := workspaces[0], original
				if !publishing && !deletionFirst {
					wantWorkspace, wantTile = workspaces[1], moved
				}
				require.Equal(t, wantWorkspace, lifetime.WorkspaceID)
				require.Equal(t, wantWorkspace == deleted, lifetime.Revoked)
				if wantWorkspace == deleted {
					require.Equal(t, []string{viewerID}, proofs)
					require.ErrorIs(t, tabErr, store.ErrNotFound, "deleting the workspace removes its layout_tabs row")
				} else {
					require.Empty(t, proofs)
					require.NoError(t, tabErr)
					require.Equal(t, wantTile, tab.TileID)
				}
				return
			}

			// Mixed close under restricted scope must reject and leave both tabs alive.
			refused := execCmd(restricted, "mixed-denied", closeCmd(file, viewer))
			require.NotNil(t, refused.GetRejected())
			_, err = st.Layout().GetTab(ctx, owner, fileID)
			require.NoError(t, err)
			_, err = st.Layout().GetTab(ctx, owner, viewerID)
			require.NoError(t, err)
			lifetime, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
			require.NoError(t, err)
			require.False(t, lifetime.Revoked)

			// Moving nonexistent artifact tab is rejected.
			require.NotNil(t, execCmd(direct, "fake", moveCmd(&leapmuxv1.TabIdent{TabId: "fake", TabType: artifactKind}, original)).GetRejected())

			for _, anchor := range []string{"missing", fileID} {
				before, err := engine.GetSnapshot(ctx, owner, workspaces)
				require.NoError(t, err)
				cmd := moveCmd(viewer, moved)
				cmd.GetMoveTab().Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
				cmd.GetMoveTab().RelativeTabId = anchor
				require.NotNil(t, execCmd(direct, "bad-anchor-"+anchor, cmd).GetRejected())
				after, err := engine.GetSnapshot(ctx, owner, workspaces)
				require.NoError(t, err)
				assert.True(t, proto.Equal(before, after))
				unchanged, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
				require.NoError(t, err)
				assert.Equal(t, lifetime, unchanged)
			}
			// Cross-workspace move updates artifact_viewer_lifetimes.workspace_id.
			require.NotNil(t, execCmd(direct, "move", moveCmd(viewer, moved)).GetCommitted())
			lifetime, err = st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
			require.NoError(t, err)
			require.Equal(t, workspaces[1], lifetime.WorkspaceID)

			switch mode {
			case "live":
				closed := execCmd(direct, "confirmed", closeCmd(file, viewer))
				placement := closed.GetCommitted().GetClosedArtifactPlacements()[viewerID]
				require.Equal(t, moved, placement.GetTileId())
				require.Equal(t, workspaces[1], placement.GetWorkspaceId())
				require.Equal(t, worker.ID, placement.GetWorkerId())

				// Retry the same request after the original acknowledgement was lost.
				replay := execCmd(direct, "confirmed", closeCmd(file, viewer))
				replayed := replay.GetCommitted().GetClosedArtifactPlacements()[viewerID]
				require.Equal(t, moved, replayed.GetTileId())
				require.Equal(t, workspaces[1], replayed.GetWorkspaceId())
				require.Equal(t, worker.ID, replayed.GetWorkerId())
				require.Equal(t, closed.GetCommitted().GetRev(), replay.GetCommitted().GetRev())

				// The same principal can replay using a narrower scope, but
				// that scope cannot read the placement of an artifact close.
				narrow := execCmd(restricted, "confirmed", closeCmd(file, viewer))
				require.NotNil(t, narrow.GetCommitted())
				require.Empty(t, narrow.GetCommitted().GetClosedArtifactPlacements())
			default:
				inventory, err := engine.BeginWorkerTabInventory(ctx, owner, worker.ID)
				require.NoError(t, err)
				inventory.RecordHostedTabs([]*leapmuxv1.TabIdent{file})
				require.NoError(t, engine.FinishWorkerTabInventory(ctx, inventory))
				lifetime, err := st.ArtifactViewerLifetimes().Get(ctx, owner, viewerID)
				require.NoError(t, err)
				require.False(t, lifetime.Revoked, "inventory absence cannot retire a viewer")
			}

			for range 2 {
				_, err = svc.CloseArtifactViewer(direct, closeRequest)
				require.NoError(t, err)
			}
			proven, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{fileID, viewerID})
			require.NoError(t, err)
			require.Equal(t, []string{viewerID}, proven)

			foreignUser := storetest.SeedUser(t, st, "other-viewer-owner")
			foreignOwner := userid.MustNew(foreignUser.ID)
			foreignWorker, foreignToken := hubtestutil.CreateTestWorker(t, st, foreignUser.ID)
			foreignWorkspace := storetest.SeedWorkspace(t, st, foreignUser.ID)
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

			require.NoError(t, st.Workers().MarkDeleted(ctx, worker.ID))
			removed, err := st.Cleanup().HardDeleteWorkersBefore(ctx, time.Now().Add(time.Hour))
			require.NoError(t, err)
			require.EqualValues(t, 1, removed)
			_, err = st.Workers().GetByID(ctx, worker.ID)
			require.ErrorIs(t, err, store.ErrNotFound)
			require.NotNil(t, publish(otherWorker.ID, viewerID, fileKind).GetRejected())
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

func TestArtifactViewerReceiptCloseIsIdempotentAfterWorkspaceMoveAndDelete(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "viewer-owner")
	owner := userid.MustNew(user.ID)
	worker := storetest.SeedWorker(t, st, user.ID)
	source := storetest.SeedWorkspace(t, st, user.ID)
	target := storetest.SeedWorkspace(t, st, user.ID)
	const tabID = "viewer"
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{source}); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
			TabID: tabID, WorkerID: worker.ID, WorkspaceID: source,
		})
	}))
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		if _, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{target, source}); err != nil {
			return err
		}
		if _, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Move(ctx, owner, tabID, target)
	}))

	workspace := service.NewWorkspaceService(st, nil)
	caller := auth.WithUser(ctx, sessionCaller(user.ID))
	_, err := workspace.DeleteWorkspace(caller, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: source})
	require.NoError(t, err)

	engine := layout.NewEngine(st, nil, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	require.NoError(t, engine.CloseArtifactViewer(ctx, owner, worker.ID, tabID))

	viewer, err := st.ArtifactViewerLifetimes().Get(ctx, owner, tabID)
	require.NoError(t, err)
	require.True(t, viewer.Revoked)
	require.Equal(t, target, viewer.WorkspaceID)

	_, err = workspace.DeleteWorkspace(caller, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: target})
	require.NoError(t, err)
	require.NoError(t, engine.CloseArtifactViewer(ctx, owner, worker.ID, tabID))
}
