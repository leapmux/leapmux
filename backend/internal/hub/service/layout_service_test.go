package service_test

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
		ID: ws1, OwnerUserID: owner, Title: "Owner WS", RootNodeID: ws1Root,
	}))
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: owner, NodeID: ws1Root, WorkspaceID: ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID: otherWS, OwnerUserID: other, Title: "Other WS", RootNodeID: otherRoot,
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
	snapResp, err := env.svc.GetLayoutSnapshot(ctx, &leapmuxv1.GetLayoutSnapshotRequest{
		WorkspaceIds: []string{env.ws1, env.otherWS, "missing-ws"},
	})
	require.NoError(t, err)
	require.Len(t, snapResp.GetSnapshot().GetWorkspaces(), 1)
	assert.Equal(t, env.ws1, snapResp.GetSnapshot().GetWorkspaces()[0].GetWorkspaceId())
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
