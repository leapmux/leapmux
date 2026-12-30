package service_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type layoutServiceEnv struct {
	st          store.Store
	broadcaster *syncbus.MemoryBroadcaster
	engine      *layout.Engine
	svc         *service.LayoutService
	owner       userid.UserID
	other       userid.UserID
	ws1         string
	ws1Root     string
	otherWS     string
	worker1     string
}

func newLayoutServiceEnv(t *testing.T) *layoutServiceEnv {
	t.Helper()
	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(t.Context()))

	u1 := storetest.SeedUser(t, st, "layout-svc-owner")
	u2 := storetest.SeedUser(t, st, "layout-svc-other")
	owner := userid.MustNew(u1.ID)
	other := userid.MustNew(u2.ID)

	ws1 := id.Generate()
	ws1Root := id.Generate()
	otherWS := id.Generate()
	otherRoot := id.Generate()

	require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID: ws1, OwnerUserID: owner, RootNodeID: ws1Root,
	}))
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: owner, NodeID: ws1Root, WorkspaceID: ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID: otherWS, OwnerUserID: other, RootNodeID: otherRoot,
	}))
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: other, NodeID: otherRoot, WorkspaceID: otherWS, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))

	worker1 := storetest.SeedWorker(t, st, u1.ID)

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	svc := service.NewLayoutService(st, engine, nil, nil)

	return &layoutServiceEnv{
		st:          st,
		broadcaster: broadcaster,
		engine:      engine,
		svc:         svc,
		owner:       owner,
		other:       other,
		ws1:         ws1,
		ws1Root:     ws1Root,
		otherWS:     otherWS,
		worker1:     worker1.ID,
	}
}

func sessionCtx(owner userid.UserID, sessionID string) context.Context {
	return auth.WithUser(context.Background(), &auth.UserInfo{
		ID:         owner,
		Credential: auth.SessionCredential(sessionID),
		Scopes:     authscope.UnscopedGrant(),
	})
}

func TestLayoutService_SnapshotACLAndCloseArtifactViewer(t *testing.T) {
	t.Parallel()
	env := newLayoutServiceEnv(t)

	// Unauthenticated requests fail with Unauthenticated.
	_, err := env.svc.GetLayoutSnapshot(t.Context(), &leapmuxv1.GetLayoutSnapshotRequest{})
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	// GetLayoutSnapshot silently drops unreadable foreign workspace_ids.
	ctx := sessionCtx(env.owner, "sess-1")

	for _, rank := range []store.LocationRank{
		{UserID: env.owner, WorkspaceID: env.ws1, WorkerID: env.worker1, LocationID: make([]byte, 32)},
		{UserID: env.other, WorkspaceID: env.otherWS, WorkerID: "hidden", LocationID: make([]byte, 32)},
	} {
		require.NoError(t, env.st.Layout().MarkLocationsArranged(ctx, rank.UserID, rank.WorkspaceID))
		require.NoError(t, env.st.Layout().InsertLocationRank(ctx, rank))
	}
	snapResp, err := env.svc.GetLayoutSnapshot(ctx, &leapmuxv1.GetLayoutSnapshotRequest{
		WorkspaceIds: []string{env.ws1, env.otherWS, "missing-ws"},
	})
	require.NoError(t, err)
	require.Len(t, snapResp.GetSnapshot().GetWorkspaces(), 1)
	assert.Equal(t, env.ws1, snapResp.GetSnapshot().GetWorkspaces()[0].GetWorkspaceId())

	summary := snapResp.GetSnapshot().GetWorkspaces()[0]
	assert.True(t, summary.LocationsArranged)
	require.Len(t, summary.LocationRanks, 1)
	assert.Equal(t, env.worker1, summary.LocationRanks[0].WorkerId)
	assert.Equal(t, make([]byte, 32), summary.LocationRanks[0].LocationId)
	assert.Equal(t, "session:sess-1", snapResp.GetSubscriberClientId())

	// Seed an artifact viewer tab and verify CloseArtifactViewer refuses
	// delegation bearers AND tokens without artifact:write unconditionally,
	// while direct owner session succeeds.
	artID := id.Generate()
	require.NoError(t, env.st.RunInTransaction(t.Context(), func(tx store.Store) error {
		if err := tx.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
			UserID: env.owner, TabID: artID, WorkspaceID: env.ws1, TileID: env.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, WorkerID: env.worker1, Position: "a", UpdatedRev: 1,
		}); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Create(t.Context(), env.owner, store.ArtifactViewerLifetime{
			TabID: artID, WorkerID: env.worker1, WorkspaceID: env.ws1,
		})
	}))

	delegationCtx := auth.WithUser(t.Context(), &auth.UserInfo{
		ID:         env.owner,
		Credential: auth.DelegationCredential("d-1", env.worker1),
		Scopes:     authscope.UnscopedGrant().NarrowTo(auth.CeilingFor(auth.BearerKindDelegation)),
	})
	_, err = env.svc.CloseArtifactViewer(delegationCtx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: env.worker1, TabId: artID,
	})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	noArtifactScopeCtx := auth.WithUser(t.Context(), &auth.UserInfo{
		ID:         env.owner,
		Credential: auth.APICredential("tok-1"),
		Scopes:     authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE).Close(),
	})
	_, err = env.svc.CloseArtifactViewer(noArtifactScopeCtx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: env.worker1, TabId: artID,
	})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// Direct owner session closes and revokes the artifact viewer and removes its layout_tabs row.
	_, err = env.svc.CloseArtifactViewer(ctx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: env.worker1, TabId: artID,
	})
	require.NoError(t, err)
	viewer, err := env.st.ArtifactViewerLifetimes().Get(t.Context(), env.owner, artID)
	require.NoError(t, err)
	assert.True(t, viewer.Revoked)
	_, err = env.st.Layout().GetTab(t.Context(), env.owner, artID)
	require.ErrorIs(t, err, store.ErrNotFound)

	// Retire a second Worker hosting an artifact viewer: delegation bearer and
	// missing artifact:write must STILL be refused unconditionally even when
	// the Worker is retired, while a direct owner token revokes the lifetime
	// and deletes the layout_tabs row.
	worker2 := storetest.SeedWorker(t, env.st, env.owner.String())
	artRetiredID := id.Generate()
	require.NoError(t, env.st.RunInTransaction(t.Context(), func(tx store.Store) error {
		if err := tx.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
			UserID: env.owner, TabID: artRetiredID, WorkspaceID: env.ws1, TileID: env.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, WorkerID: worker2.ID, Position: "b", UpdatedRev: 2,
		}); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Create(t.Context(), env.owner, store.ArtifactViewerLifetime{
			TabID: artRetiredID, WorkerID: worker2.ID, WorkspaceID: env.ws1,
		})
	}))
	deregistered, err := env.st.Workers().ForceDeregister(t.Context(), worker2.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, deregistered)
	_, err = env.st.Workers().GetByID(t.Context(), worker2.ID)
	require.ErrorIs(t, err, store.ErrNotFound)

	_, err = env.svc.CloseArtifactViewer(delegationCtx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: worker2.ID, TabId: artRetiredID,
	})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	_, err = env.svc.CloseArtifactViewer(noArtifactScopeCtx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: worker2.ID, TabId: artRetiredID,
	})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// Refused calls must leave the lifetime unrevoked and the tab row intact.
	retiredViewer, err := env.st.ArtifactViewerLifetimes().Get(t.Context(), env.owner, artRetiredID)
	require.NoError(t, err)
	assert.False(t, retiredViewer.Revoked)
	_, err = env.st.Layout().GetTab(t.Context(), env.owner, artRetiredID)
	require.NoError(t, err)

	// Direct owner API token with artifact:write + workspace:write succeeds on the retired Worker.
	directOwnerTokenCtx := auth.WithUser(t.Context(), &auth.UserInfo{
		ID:         env.owner,
		Credential: auth.APICredential("tok-owner-art"),
		Scopes:     authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE).Close(),
	})
	_, err = env.svc.CloseArtifactViewer(directOwnerTokenCtx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: worker2.ID, TabId: artRetiredID,
	})
	require.NoError(t, err)
	retiredViewer, err = env.st.ArtifactViewerLifetimes().Get(t.Context(), env.owner, artRetiredID)
	require.NoError(t, err)
	assert.True(t, retiredViewer.Revoked)
	_, err = env.st.Layout().GetTab(t.Context(), env.owner, artRetiredID)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestLayoutService_ExecuteAndPresence(t *testing.T) {
	t.Parallel()
	env := newLayoutServiceEnv(t)
	ctx := sessionCtx(env.owner, "sess-2")

	// ExecuteLayoutCommands maps invalid arguments to CodeInvalidArgument.
	_, err := env.svc.ExecuteLayoutCommands(ctx, &leapmuxv1.ExecuteLayoutCommandsRequest{
		ClientId: "bad\x00client",
	})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// Valid split commits and advances acked_client_seq.
	execResp, err := env.svc.ExecuteLayoutCommands(ctx, &leapmuxv1.ExecuteLayoutCommandsRequest{
		ClientId: "tab1:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{{
			ClientSeq:      1,
			IdempotencyKey: "svc-split-1",
			Command: &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: env.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "svc-a", ChildBId: "svc-b",
					},
				},
			},
		}},
	})
	require.NoError(t, err)
	require.Len(t, execResp.GetResults(), 1)
	require.NotNil(t, execResp.GetResults()[0].GetCommitted())
	assert.Equal(t, uint64(1), execResp.GetAckedClientSeq())

	// UpdatePresence validates client_id and scopes active-client presence per (credential, client_id).
	_, err = env.svc.UpdatePresence(ctx, &leapmuxv1.UpdatePresenceRequest{ClientId: "bad:id"})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = env.svc.UpdatePresence(ctx, &leapmuxv1.UpdatePresenceRequest{ClientId: "tab-a"})
	require.NoError(t, err)
	assert.Equal(t, "session:sess-2:tab-a", env.engine.Presence().Active(env.owner))

	_, err = env.svc.UpdatePresence(ctx, &leapmuxv1.UpdatePresenceRequest{ClientId: "tab-b"})
	require.NoError(t, err)
	assert.Equal(t, "session:sess-2:tab-b", env.engine.Presence().Active(env.owner))
}

func TestLayoutService_CloseArtifactViewer_PinnedTab(t *testing.T) {
	t.Parallel()
	env := newLayoutServiceEnv(t)
	ctx := sessionCtx(env.owner, "sess-pinned-art")

	artID := id.Generate()
	require.NoError(t, env.st.RunInTransaction(t.Context(), func(tx store.Store) error {
		if err := tx.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
			UserID: env.owner, TabID: artID, WorkspaceID: env.ws1, TileID: env.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, WorkerID: env.worker1,
			Position: "a", UpdatedRev: 1, Pinned: true,
		}); err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Create(t.Context(), env.owner, store.ArtifactViewerLifetime{
			TabID: artID, WorkerID: env.worker1, WorkspaceID: env.ws1,
		})
	}))

	_, err := env.svc.CloseArtifactViewer(ctx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: env.worker1, TabId: artID,
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "tab is pinned; unpin it before closing")

	sectionID := id.Generate()
	require.NoError(t, env.st.WorkspaceSections().Create(t.Context(), store.CreateWorkspaceSectionParams{
		ID: sectionID, UserID: env.owner, Name: "Archived", Position: "z",
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))
	require.NoError(t, env.st.WorkspaceSectionItems().Set(t.Context(), store.SetWorkspaceSectionItemParams{
		UserID: env.owner, WorkspaceID: env.ws1, SectionID: sectionID, Position: "a",
	}))
	_, err = env.svc.CloseArtifactViewer(ctx, &leapmuxv1.CloseArtifactViewerRequest{
		WorkerId: env.worker1, TabId: artID,
	})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.ErrorContains(t, err, "workspace is archived; unarchive it first")
}

func TestLayoutService_SidebarOrder(t *testing.T) {
	t.Parallel()
	for _, retirement := range []string{"offline", "removed", "deregistered"} {
		t.Run(retirement, func(t *testing.T) {
			t.Parallel()
			e := newLayoutServiceEnv(t)
			ctx := sessionCtx(e.owner, "direct")
			workers := []string{e.worker1, storetest.SeedWorker(t, e.st, e.owner.String()).ID, storetest.SeedWorker(t, e.st, e.owner.String()).ID, e.worker1}
			inv := &leapmuxv1.SetLocationOrderCommand{WorkspaceId: e.ws1}
			for i, worker := range workers {
				row := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id.Generate()}
				require.NoError(t, e.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{UserID: e.owner, WorkspaceID: e.ws1, TileID: e.ws1Root, TabID: row.TabId, TabType: row.TabType, WorkerID: worker, Position: string(rune('b' + i))}))
				inv.ExpectedRoots = append(inv.ExpectedRoots, &leapmuxv1.LocationRoot{Tab: row, WorkerId: worker})
				inv.AddedLocations = append(inv.AddedLocations, &leapmuxv1.SidebarLocationRank{WorkerId: worker, LocationId: bytes.Repeat([]byte{byte(i)}, 32)})
			}
			if retirement == "deregistered" {
				pin := id.Generate()
				require.NoError(t, e.st.Layout().UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{UserID: e.owner, WorkspaceID: e.ws1, WorkerID: workers[1], PinID: pin}))
				inv.ExpectedPins = []*leapmuxv1.CheckoutPinRecord{{WorkerId: workers[1], PinId: pin}}
			}
			a, b, c, d := inv.AddedLocations[0], inv.AddedLocations[1], inv.AddedLocations[2], inv.AddedLocations[3]
			op := &leapmuxv1.MoveLocationCommand{WorkspaceId: e.ws1, LocationId: a.LocationId, AnchorLocationId: d.LocationId, MovableLocationIds: [][]byte{a.LocationId, d.LocationId}, Inventory: inv}
			command := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveLocation{MoveLocation: op}}
			submit := func(caller context.Context, key string, cmd *leapmuxv1.LayoutCommand) *leapmuxv1.LayoutCommandResult {
				t.Helper()
				response, err := e.svc.ExecuteLayoutCommands(caller, &leapmuxv1.ExecuteLayoutCommandsRequest{Commands: []*leapmuxv1.LayoutCommandEnvelope{{IdempotencyKey: key, Command: cmd}}})
				require.NoError(t, err)
				return response.Results[0]
			}
			delegated := auth.WithUser(ctx, &auth.UserInfo{ID: e.owner, Credential: auth.DelegationCredential("delegated", e.worker1), Scopes: authscope.DelegationCeiling()})
			restricted := auth.WithUser(ctx, &auth.UserInfo{ID: e.owner, Credential: auth.APICredential("limited"), Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE)})
			key := id.Generate()
			for _, caller := range []context.Context{delegated, restricted, sessionCtx(e.other, "stranger")} {
				require.NotNil(t, submit(caller, id.Generate(), command).GetRejected())
			}
			committed := submit(ctx, key, command)
			require.NotNil(t, committed.GetCommitted(), committed)
			for _, caller := range []context.Context{delegated, restricted} {
				result := submit(caller, key, command)
				require.Equal(t, committed.GetCommitted().Rev, result.GetCommitted().GetRev())
				assert.Nil(t, result.GetCommitted().GetEffects().GetLocationOrder())
			}
			assert.True(t, proto.Equal(committed, submit(ctx, key, command)))
			update := proto.CloneOf(inv)
			update.ExpectedArranged = true
			update.ExpectedLocations = update.AddedLocations
			update.AddedLocations = nil
			want := []*leapmuxv1.SidebarLocationRank{d, c, a}
			switch retirement {
			case "offline":
				want = []*leapmuxv1.SidebarLocationRank{d, b, c, a}
			case "removed":
				require.NoError(t, e.st.Layout().DeleteTabsByIDs(ctx, e.owner, []string{update.ExpectedRoots[1].Tab.TabId}))
				update.ExpectedRoots = append(update.ExpectedRoots[:1], update.ExpectedRoots[2:]...)
			case "deregistered":
				_, err := e.st.Workers().ForceDeregister(ctx, workers[1])
				require.NoError(t, err)
			}
			if retirement != "offline" {
				update.RemovedLocationIds = [][]byte{b.LocationId}
			}
			op.Inventory, op.LocationId, op.AnchorLocationId = update, d.LocationId, a.LocationId
			result := submit(ctx, id.Generate(), command)
			require.NotNil(t, result.GetCommitted(), result)
			order := result.GetCommitted().GetEffects().GetLocationOrder()
			require.True(t, proto.Equal(&leapmuxv1.LocationOrderResult{WorkspaceId: e.ws1, Locations: want}, order))
			stored, err := e.st.Layout().ListLocationRanksByWorkspaces(ctx, e.owner, []string{e.ws1})
			require.NoError(t, err)
			require.Len(t, stored, len(want))
			for i, row := range stored {
				assert.Equal(t, want[i].LocationId, row.LocationID)
			}
		})
	}
}

func TestLayoutService_RejectsReadOnlyArrangement(t *testing.T) {
	t.Parallel()
	e := newLayoutServiceEnv(t)
	bearer := newScopedAPIBearer(t, e.st, e.owner.String(), "workspace:read worker:read")
	interceptor, cache := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: e.st, TokenValidator: bearer.tv})
	t.Cleanup(cache.Stop)
	server := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterLayoutServiceHandler(server, e.svc)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := leapmuxv1connect.NewLayoutServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	ctx, info := connect.NewClientContext(t.Context())
	info.RequestHeader().Set("Authorization", bearer.authHeader().Get("Authorization"))
	_, err := client.ExecuteLayoutCommands(ctx, &leapmuxv1.ExecuteLayoutCommandsRequest{Commands: []*leapmuxv1.LayoutCommandEnvelope{{IdempotencyKey: id.Generate(), Command: &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_ReorderTabs{ReorderTabs: &leapmuxv1.ReorderTabsCommand{WorkspaceId: e.ws1}}}}}})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}
