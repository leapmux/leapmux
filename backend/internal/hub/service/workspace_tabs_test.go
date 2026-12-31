package service_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// renderedTabCollision seeds the shape that makes the tab lookups' tenancy
// axis observable: two users whose rendered rows carry the SAME
// (tab_type, tab_id), each in a workspace of their own.
//
// That is legal, not contrived: a tab id is unique only within one user. The
// composite workspace key keeps each row inside its own user's workspace, so
// the two rows cannot share one. The stranger's row is inserted FIRST so a
// lookup that resolves by index order rather than by owner reaches it.
//
// Returns each side's workspace and tile id -- the tile is what distinguishes
// the two rows in an assertion.
func renderedTabCollision(t *testing.T, st store.Store) (ownerID, strangerID, ownerWS, strangerWS, ownerTile, strangerTile string) {
	t.Helper()
	ctx := context.Background()

	owner := storetest.SeedUser(t, st, "tabs-owner")
	stranger := storetest.SeedUser(t, st, "tabs-stranger")
	ownerWS = storetest.SeedWorkspace(t, st, owner.ID)
	strangerWS = storetest.SeedWorkspace(t, st, stranger.ID)
	ownerWorker := storetest.SeedWorker(t, st, owner.ID)
	strangerWorker := storetest.SeedWorker(t, st, stranger.ID)

	const tabID = "shared-tab-id"
	for _, row := range []store.UpsertLayoutTabParams{
		{
			UserID: userid.MustNew(stranger.ID), WorkspaceID: strangerWS,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: tabID,
			WorkerID: strangerWorker.ID, TileID: "tile-stranger", Position: "a0",
		},
		{
			UserID: userid.MustNew(owner.ID), WorkspaceID: ownerWS,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: tabID,
			WorkerID: ownerWorker.ID, TileID: "tile-owner", Position: "a1",
		},
	} {
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: row.UserID, NodeID: row.TileID, WorkspaceID: row.WorkspaceID,
			Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, row))
	}
	return owner.ID, stranger.ID, ownerWS, strangerWS, "tile-owner", "tile-stranger"
}

// TestWorkspaceService_LocateTab_BindsTheCallerAsOwner pins the service half of
// the rendered-tab tenancy rule. The store query is owner-scoped, so a
// storetest passes no matter WHICH owner the service binds; only a test at this
// layer catches LocateTab binding the wrong id. LocateTab searches by
// (tab_type, tab_id) alone, so the owner binding is the ONLY thing separating
// the two colliding rows here -- and this is the path `leapmux control` uses to
// expand an env-injected tab id.
func TestWorkspaceService_LocateTab_BindsTheCallerAsOwner(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ownerID, strangerID, ownerWS, strangerWS, ownerTile, strangerTile := renderedTabCollision(t, st)

	svc := service.NewWorkspaceService(st, nil)
	locate := func(userID string) *leapmuxv1.LocateTabResponse {
		t.Helper()
		ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(userID)})
		resp, err := svc.LocateTab(ctx, &leapmuxv1.LocateTabRequest{
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
			TabId:   "shared-tab-id",
		})
		require.NoError(t, err)
		return resp
	}

	located := locate(ownerID).GetTab()
	assert.Equal(t, ownerTile, located.GetTileId(), "the owner must locate their own row")
	assert.Equal(t, ownerWS, located.GetWorkspaceId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, located.GetTab().GetTabType(), "the reply identifies the tab")
	assert.Equal(t, "shared-tab-id", located.GetTab().GetTabId())

	// The control that stops this being a one-sided assertion: the stranger
	// reaches THEIR row, not an error and not the owner's. Both rows are live
	// and share a key, so each side must be resolved by owner alone.
	located = locate(strangerID).GetTab()
	assert.Equal(t, strangerTile, located.GetTileId(), "the stranger must locate their own row, not the owner's")
	assert.Equal(t, strangerWS, located.GetWorkspaceId())
}

func TestWorkspaceService_LocateTab_FollowsOnlyAuthorizedReplacementLinks(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ownerID, strangerID, ownerWS, _, _, _ := renderedTabCollision(t, st)
	owner := userid.MustNew(ownerID)
	ctx := t.Context()
	live, err := st.Layout().GetTab(ctx, owner, "shared-tab-id")
	require.NoError(t, err)
	workerID := live.WorkerID
	foreignWorker := storetest.SeedWorker(t, st, strangerID)
	secondWorker := storetest.SeedWorker(t, st, ownerID)

	add := func(oldID, newID, workerID string) {
		t.Helper()
		require.NoError(t, st.Layout().InsertTabReplacement(ctx, owner, oldID, newID, workerID))
	}
	add("older", "retired", workerID)
	add("retired", "shared-tab-id", workerID)
	add("foreign", "shared-tab-id", foreignWorker.ID)
	add("wrong-worker", "retired", secondWorker.ID)
	add("loop1", "loop2", workerID)
	add("loop2", "loop1", workerID)
	add("missing", "gone", workerID)
	for hop := 1; hop <= 17; hop++ {
		next := "shared-tab-id"
		if hop > 1 {
			next = fmt.Sprintf("hop-%d", hop-1)
		}
		add(fmt.Sprintf("hop-%d", hop), next, workerID)
	}

	svc := service.NewWorkspaceService(st, nil)
	agentType := leapmuxv1.TabType_TAB_TYPE_AGENT
	locate := func(user auth.UserInfo, tabType leapmuxv1.TabType, tabID string) (*leapmuxv1.LocateTabResponse, error) {
		return svc.LocateTab(auth.WithUser(ctx, &user), &leapmuxv1.LocateTabRequest{TabType: tabType, TabId: tabID})
	}
	user := auth.UserInfo{ID: owner}
	agent := auth.UserInfo{ID: owner, Credential: auth.DelegationCredential("test", workerID)}
	for _, test := range []struct {
		user    auth.UserInfo
		tabType leapmuxv1.TabType
		tabID   string
	}{
		{user, agentType, "older"},
		{agent, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, "retired"},
		{user, agentType, "hop-16"},
	} {
		response, err := locate(test.user, test.tabType, test.tabID)
		require.NoError(t, err)
		assert.Equal(t, "shared-tab-id", response.GetTab().GetTab().GetTabId())
		assert.Equal(t, ownerWS, response.GetTab().GetWorkspaceId())
	}
	for _, test := range []struct {
		user    auth.UserInfo
		tabType leapmuxv1.TabType
		tabID   string
	}{
		{user, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "older"},
		{auth.UserInfo{ID: userid.MustNew(strangerID)}, agentType, "older"},
		{auth.UserInfo{ID: owner, Credential: auth.DelegationCredential("test", foreignWorker.ID)}, agentType, "older"},
		{user, agentType, "wrong-worker"},
		{user, agentType, "foreign"},
		{user, agentType, "loop1"},
		{user, agentType, "missing"},
		{user, agentType, "hop-17"},
	} {
		response, err := locate(test.user, test.tabType, test.tabID)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), test.tabID)
		assert.Nil(t, response)
	}

	deleted, err := st.Layout().DeleteExpiredTabReplacements(ctx, time.Now().UTC().Add(-30*24*time.Hour), 256)
	require.NoError(t, err)
	assert.Zero(t, deleted)
	deleted, err = st.Layout().DeleteExpiredTabReplacements(ctx, time.Now().UTC().Add(time.Hour), 256)
	require.NoError(t, err)
	assert.EqualValues(t, 24, deleted)
	_, err = locate(user, agentType, "older")
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// TestWorkspaceService_ListTabs_ListsOnlyTheCallersRows pins the tenancy of the
// listing that replaced GetTab. Both users hold a rendered row under the same
// (tab_type, tab_id), so only the owner binding separates them. A workspace the
// caller does not own is dropped from the request rather than read.
func TestWorkspaceService_ListTabs_ListsOnlyTheCallersRows(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ownerID, strangerID, ownerWS, strangerWS, ownerTile, strangerTile := renderedTabCollision(t, st)
	svc := service.NewWorkspaceService(st, nil)
	list := func(userID string, workspaceIDs ...string) []*leapmuxv1.WorkspaceTab {
		t.Helper()
		ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(userID)})
		resp, err := svc.ListTabs(ctx, &leapmuxv1.ListTabsRequest{WorkspaceIds: workspaceIDs})
		require.NoError(t, err)
		return resp.GetTabs()
	}

	for name, workspaceIDs := range map[string][]string{
		"the owner's workspace":          {ownerWS},
		"every workspace":                nil,
		"the owner's and another user's": {ownerWS, strangerWS},
	} {
		t.Run("the owner lists "+name, func(t *testing.T) {
			tabs := list(ownerID, workspaceIDs...)
			require.Len(t, tabs, 1, "another user's row with the same tab id must not be listed")
			assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, tabs[0].GetTab().GetTabType())
			assert.Equal(t, "shared-tab-id", tabs[0].GetTab().GetTabId())
			assert.Equal(t, ownerTile, tabs[0].GetTileId())
			assert.Equal(t, ownerWS, tabs[0].GetWorkspaceId())
		})
	}

	assert.Empty(t, list(strangerID, ownerWS), "a workspace the caller does not own lists nothing")
	strangers := list(strangerID)
	require.Len(t, strangers, 1)
	assert.Equal(t, strangerTile, strangers[0].GetTileId(), "the stranger lists their own row, not the owner's")
}

// A caller with no workspace has no tab to list, and the reply says so with
// an empty list rather than an error.
func TestWorkspaceService_ListTabs_ListsNothingForACallerWithNoWorkspace(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "tabs-nobody")
	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(user.ID)})

	resp, err := svc.ListTabs(ctx, &leapmuxv1.ListTabsRequest{})
	require.NoError(t, err)
	assert.Empty(t, resp.GetTabs())
}

func TestWorkspaceService_ListAndLocateTabs_PropagatesAttentionMode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "tabs-attention-user")
	uid := userid.MustNew(user.ID)
	wsID := storetest.SeedWorkspace(t, st, user.ID)
	worker := storetest.SeedWorker(t, st, user.ID)
	tileID := "tile-attn"
	require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID: uid, NodeID: tileID, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))

	rows := []store.UpsertLayoutTabParams{
		{
			UserID: uid, WorkspaceID: wsID, TileID: tileID, WorkerID: worker.ID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "tab-normal", Position: "a0",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL,
		},
		{
			UserID: uid, WorkspaceID: wsID, TileID: tileID, WorkerID: worker.ID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "tab-delegated", Position: "a1",
			ParentTabID:   "tab-normal",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
		},
		{
			UserID: uid, WorkspaceID: wsID, TileID: tileID, WorkerID: worker.ID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: "tab-muted", Position: "a2",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED,
		},
	}
	for _, r := range rows {
		require.NoError(t, st.Layout().UpsertTab(ctx, r))
	}

	svc := service.NewWorkspaceService(st, nil)
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: uid})

	listResp, err := svc.ListTabs(authCtx, &leapmuxv1.ListTabsRequest{WorkspaceIds: []string{wsID}})
	require.NoError(t, err)
	modeByID := make(map[string]leapmuxv1.TabAttentionMode, len(listResp.GetTabs()))
	for _, tab := range listResp.GetTabs() {
		modeByID[tab.GetTab().GetTabId()] = tab.GetAttentionMode()
	}
	assert.Equal(t, map[string]leapmuxv1.TabAttentionMode{
		"tab-normal":    leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL,
		"tab-delegated": leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
		"tab-muted":     leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED,
	}, modeByID)

	for _, r := range rows {
		locResp, err := svc.LocateTab(authCtx, &leapmuxv1.LocateTabRequest{
			TabType: r.TabType,
			TabId:   r.TabID,
		})
		require.NoError(t, err)
		assert.Equal(t, r.AttentionMode, locResp.GetTab().GetAttentionMode(), "tab %s", r.TabID)
	}
}

func TestWorkspaceService_ListTabsAndLocateTab_PopulatesPinned(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "tabs-pinned-user")
	uid := userid.MustNew(user.ID)
	wsID := storetest.SeedWorkspace(t, st, user.ID)
	worker := storetest.SeedWorker(t, st, user.ID)

	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: uid, NodeID: "tile-1", WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID: uid, WorkspaceID: wsID, TileID: "tile-1",
		TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: "tab-unpinned",
		WorkerID: worker.ID, Position: "a", UpdatedRev: 1, Pinned: false,
	}))
	require.NoError(t, st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID: uid, WorkspaceID: wsID, TileID: "tile-1",
		TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: "tab-pinned",
		WorkerID: worker.ID, Position: "z", UpdatedRev: 2, Pinned: true,
	}))

	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: uid})

	listResp, err := svc.ListTabs(ctx, &leapmuxv1.ListTabsRequest{WorkspaceIds: []string{wsID}})
	require.NoError(t, err)
	require.Len(t, listResp.GetTabs(), 2)
	assert.Equal(t, "tab-pinned", listResp.GetTabs()[0].GetTab().GetTabId())
	assert.True(t, listResp.GetTabs()[0].GetPinned())
	assert.Equal(t, "tab-unpinned", listResp.GetTabs()[1].GetTab().GetTabId())
	assert.False(t, listResp.GetTabs()[1].GetPinned())

	locPinned, err := svc.LocateTab(ctx, &leapmuxv1.LocateTabRequest{
		TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "tab-pinned",
	})
	require.NoError(t, err)
	assert.True(t, locPinned.GetTab().GetPinned())

	locUnpinned, err := svc.LocateTab(ctx, &leapmuxv1.LocateTabRequest{
		TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "tab-unpinned",
	})
	require.NoError(t, err)
	assert.False(t, locUnpinned.GetTab().GetPinned())
}
