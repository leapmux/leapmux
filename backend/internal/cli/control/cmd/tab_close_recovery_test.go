package cmd

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestTabCloseSingleReviewsEveryCheckout(t *testing.T) {
	const kind = leapmuxv1.TabType_TAB_TYPE_FILE
	const requiresReview = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED
	const linked = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
	for _, tc := range []struct {
		name, dir, reviewPath            string
		crossCheckout, bothRequireReview bool
	}{
		{name: "linked file", dir: "/repo/main", reviewPath: "/repo/other", crossCheckout: true},
		{name: "working subdirectory", dir: "/repo/linked/sub", reviewPath: "/repo/linked"},
		{name: "two last checkouts", dir: "/repo/first", reviewPath: "/repo/second", crossCheckout: true, bothRequireReview: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := fullTestID("single-checkout-file")
			b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
				tabOnWorker(tab, "root-1", "worker-A", kind)
			ident := identForTab(refForTab(b.tabRecord(tab)))
			gitState := &leapmuxv1.BranchGitState{CanPush: true, OriginExists: true}
			review := &leapmuxv1.InspectTabsCloseResponse{
				Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: tc.dir}},
				Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
					Tabs: []*leapmuxv1.TabIdent{ident}, CheckoutPath: tc.reviewPath,
					Target: linked, Disposition: requiresReview, GitState: gitState,
				}},
			}
			if tc.crossCheckout {
				disposition := leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_STILL_IN_USE
				if tc.bothRequireReview {
					disposition = requiresReview
				}
				review.Checkouts = append(review.Checkouts, &leapmuxv1.TabCloseCheckoutReview{
					Tabs: []*leapmuxv1.TabIdent{ident}, CheckoutPath: tc.dir,
					Target:      leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH,
					Disposition: disposition,
				})
			}
			hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
			worker := &childCloseWorker{
				inspectBatchResp: review,
				inspectResp:      &leapmuxv1.InspectLastTabCloseResponse{WorkingDir: tc.dir},
			}
			if tc.bothRequireReview {
				worker.inspectResp = &leapmuxv1.InspectLastTabCloseResponse{
					Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, ShouldPrompt: true,
					WorkingDir: tc.dir, GitState: gitState,
				}
			}
			startSpawnIPC(t, hub, worker)

			failure := runControl(t, "tab", "close", "id:"+tab).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, failure.Message, tc.reviewPath)
			for _, action := range []string{"push", "discard"} {
				runControl(t, "tab", "close", "id:"+tab, "--worktree", action).requireFailure(t, cli.CodeUsage)
			}
			assert.Empty(t, worker.closed())
			assert.Empty(t, worker.recordedPushes())
			assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
			data := runControl(t, "tab", "close", "id:"+tab, "--worktree", "keep").Data(t)
			assert.Equal(t, tab, data["id"])
			assert.Equal(t, "confirmed", data["worker_teardown"])
			assert.NotContains(t, data, "closed")
			require.Len(t, worker.recordedCloseReqs(), 1)
			assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, worker.recordedCloseReqs()[0].GetWorktreeAction())
		})
	}
}

func TestTabCloseSingleRequiresPreparedSelectionForPushAndDiscard(t *testing.T) {
	const kind = leapmuxv1.TabType_TAB_TYPE_FILE
	const checkout = "/repo/linked"
	tab := fullTestID("missing-selection-review")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tab, "root-1", "worker-A", kind)
	ident := identForTab(refForTab(b.tabRecord(tab)))
	hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
	worker := &childCloseWorker{
		inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
			Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: checkout}},
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				Tabs:                          []*leapmuxv1.TabIdent{ident},
				CheckoutPath:                  checkout,
				Target:                        leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				Disposition:                   leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
				GitState:                      &leapmuxv1.BranchGitState{CanPush: true, OriginExists: true, HasUncommittedChanges: true},
				ReviewedPushUnavailableReason: "remote push target could not be verified",
			}},
		},
	}
	startSpawnIPC(t, hub, worker)

	failure := runControl(t, "tab", "close", "id:"+tab).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, checkout)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	assert.Empty(t, worker.closed())
	assert.Empty(t, worker.recordedPushes())

	failure = runControl(t, "tab", "close", "id:"+tab, "--worktree", "push").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "remote push target could not be verified")
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	assert.Empty(t, worker.recordedPushes())

	failure = runControl(t, "tab", "close", "id:"+tab, "--worktree", "discard").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "cannot discard")
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	assert.Empty(t, worker.recordedRemoveReqs())

	data := runControl(t, "tab", "close", "id:"+tab, "--worktree", "keep").Data(t)
	assert.Equal(t, "confirmed", data["worker_teardown"])
}

type tabCloseLayoutFixture struct {
	store       store.Store
	engine      *layout.Engine
	service     *service.LayoutService
	owner       userid.UserID
	workspaceID string
	rootNodeID  string
}

func newTabCloseLayoutFixture(t *testing.T) tabCloseLayoutFixture {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	owner := userid.MustNew(storetest.SeedUser(t, st, "close-owner").ID)
	workspaceID := id.Generate()
	const rootNodeID = "root"
	require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: owner,
		Title:       "close workspace",
		RootNodeID:  rootNodeID,
	}))
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID:      owner,
		NodeID:      rootNodeID,
		WorkspaceID: workspaceID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	broadcaster := syncbus.NewMemoryBroadcaster()
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	svc := service.NewLayoutService(st, engine, nil, nil)
	return tabCloseLayoutFixture{
		store:       st,
		engine:      engine,
		service:     svc,
		owner:       owner,
		workspaceID: workspaceID,
		rootNodeID:  rootNodeID,
	}
}

func (f tabCloseLayoutFixture) snapshot(t *testing.T) *leapmuxv1.LayoutStateSnapshot {
	t.Helper()
	snap, err := f.engine.GetSnapshot(t.Context(), f.owner, []string{f.workspaceID})
	require.NoError(t, err)
	return snap
}

func (f tabCloseLayoutFixture) publish(t *testing.T, tabID, worker, parent string, kind leapmuxv1.TabType) {
	t.Helper()
	response, err := f.engine.PublishTab(t.Context(), f.owner, worker, &leapmuxv1.TabPublication{
		TabType: kind, Creation: f.creation(tabID, parent),
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
	}, allowTabCloseFixtureReach)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished(), response)
}

func allowTabCloseFixtureReach(context.Context, store.Store, ...string) (bool, error) {
	return true, nil
}

func (f tabCloseLayoutFixture) creation(tabID, parent string) *leapmuxv1.TabCreation {
	return &leapmuxv1.TabCreation{
		TabId: tabID, Placement: &leapmuxv1.TabPlacement{
			WorkspaceId: f.workspaceID, Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.rootNodeID},
			Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST, ParentTabId: parent,
		},
	}
}

func (f tabCloseLayoutFixture) execute(t *testing.T, credential auth.CredentialIdentity, env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
	t.Helper()
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner, Credential: credential, Scopes: authscope.UnscopedGrant()})
	response, err := f.service.ExecuteLayoutCommands(ctx, &leapmuxv1.ExecuteLayoutCommandsRequest{
		ClientId: "test-cli:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{env},
	})
	if err != nil {
		return nil, err
	}
	return response.GetResults()[0], nil
}

func TestTabCloseLayoutOnlyDetachesExactlyTheStaleTabsChildren(t *testing.T) {
	const kind = leapmuxv1.TabType_TAB_TYPE_AGENT
	for _, tc := range []struct {
		name       string
		children   bool
		registered bool
		delegated  bool
		// pinnedChild pins the direct child, which the recovery only detaches.
		pinnedChild bool
	}{
		{name: "lost leaf"},
		{name: "lost parent", children: true},
		{name: "lost parent with a pinned child", children: true, pinnedChild: true},
		{name: "registered offline parent", children: true, registered: true},
		{name: "delegated refusal", children: true, delegated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			otherWorkerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			stale, child, grandchild := fullTestID("stale"), fullTestID("survivor"), fullTestID("nested")
			f.publish(t, stale, workerID, "", kind)
			if tc.children {
				f.publish(t, child, otherWorkerID, stale, kind)
				f.publish(t, grandchild, otherWorkerID, child, kind)
			}
			if tc.pinnedChild {
				f.commit(t, cmdSetTabPinned(kind, child, true))
			}
			previous := f.snapshot(t)
			hub := &recordingHub{
				layout: previous, canonicalPlacement: true, workers: workerRows(workerID, otherWorkerID),
				refuseChannelOpen: connect.Errorf(connect.CodeUnavailable, "test workers are offline"),
			}
			if !tc.registered {
				require.NoError(t, f.store.Workers().MarkDeleted(t.Context(), workerID))
				_, err := f.store.Workers().GetByID(t.Context(), workerID)
				require.ErrorIs(t, err, store.ErrNotFound)
				hub.workers = workerRows(otherWorkerID)
			}
			credential := auth.SessionCredential("close-owner-session")
			if tc.delegated {
				credential = auth.DelegationCredential("close-delegation", otherWorkerID)
			}
			var mu sync.Mutex
			var submitted []*leapmuxv1.LayoutCommandEnvelope
			hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				mu.Lock()
				submitted = append(submitted, proto.Clone(env).(*leapmuxv1.LayoutCommandEnvelope))
				mu.Unlock()
				return f.execute(t, credential, env)
			}
			commands := func() []*leapmuxv1.LayoutCommandEnvelope {
				mu.Lock()
				defer mu.Unlock()
				return append([]*leapmuxv1.LayoutCommandEnvelope(nil), submitted...)
			}
			worker := &childCloseWorker{}
			harness := startHubChannelHarness(t, hub, worker)

			result := runControl(t, "tab", "close", "id:"+stale, "--layout-only", "--hub", harness.url)
			switch {
			case tc.registered:
				assert.Contains(t, result.requireFailure(t, cli.CodeUsage).Message, "still registered")
				require.Empty(t, commands())
				assert.True(t, proto.Equal(previous, f.snapshot(t)))
				normal := runControl(t, "tab", "close", "id:"+stale, "--worktree", "keep", "--allow-busy", "--hub", harness.url).Data(t)
				rows, ok := normal["closed"].([]any)
				require.True(t, ok)
				require.Len(t, rows, 3)
				for _, raw := range rows {
					assert.Equal(t, "pending", raw.(map[string]any)["worker_teardown"])
				}
				require.Len(t, commands(), 1)
				require.NotNil(t, commands()[0].GetCommand().GetCloseTabs())
				assert.Empty(t, f.snapshot(t).GetTabs())
			case tc.delegated:
				result.requireFailure(t, cli.CodeConflict)
				require.Len(t, commands(), 1)
				after := f.snapshot(t)
				assert.Len(t, after.GetTabs(), len(previous.GetTabs()))
			default:
				data := result.Data(t)
				assert.Equal(t, stale, data["id"])
				assert.Equal(t, "ok", data["status"])
				assert.Equal(t, true, data["tombstoned"])
				assert.NotContains(t, data, "worker_teardown")
				require.Len(t, commands(), 1)
				require.NotNil(t, commands()[0].GetCommand().GetCloseTabs())
				tabs := indexLayoutSnapshot(f.snapshot(t)).Tabs
				assert.NotContains(t, tabs, stale)
				if tc.children {
					require.Len(t, tabs, 2)
					assert.Equal(t, "", tabs[child].GetParentTabId())
					assert.Equal(t, tc.pinnedChild, tabs[child].GetPinned())
					assert.Equal(t, child, tabs[grandchild].GetParentTabId())
				}
			}
			assert.Zero(t, harness.channelOpens())
			assert.Empty(t, worker.reviewedTabs())
			assert.Empty(t, worker.closed())
			assert.Empty(t, worker.recordedPushes())
		})
	}
}

func TestAgentCloseSingleNativeKeepsHostedLineage(t *testing.T) {
	f := newTabCloseLayoutFixture(t)
	workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
	root, tab, child, sibling := fullTestID("native-root"), fullTestID("native-tab"), fullTestID("native-child"), fullTestID("native-sibling")
	f.publish(t, root, workerID, "", leapmuxv1.TabType_TAB_TYPE_AGENT)
	place := func(tabID string) {
		t.Helper()
		published, err := f.engine.PlaceNativeAgentTab(t.Context(), f.owner, workerID, &leapmuxv1.PlaceNativeAgentTabRequest{
			Creation: f.creation(tabID, ""), RootAgentId: root,
			InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		}, allowTabCloseFixtureReach)
		require.NoError(t, err)
		require.Equal(t, tabID, published.GetTab().GetTabId())
	}
	place(tab)
	place(child)
	place(sibling)
	hub := &recordingHub{
		layout: f.snapshot(t), canonicalPlacement: true, workers: workerRows(workerID),
	}
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		closeCmd := env.GetCommand().GetCloseTabs()
		require.NotNil(t, closeCmd)
		var closed []string
		for _, ident := range closeCmd.GetTabs() {
			closed = append(closed, ident.GetTabId())
		}
		assert.ElementsMatch(t, []string{tab, child}, closed)
		return f.execute(t, auth.SessionCredential("native-owner-session"), env)
	}
	worker := &childCloseWorker{
		closeResp: &leapmuxv1.TabCloseOutcome{DescendantAgentIds: []string{child}},
		agents: []*leapmuxv1.AgentInfo{
			{Id: root}, {Id: tab, ParentAgentId: root},
			{Id: child, ParentAgentId: tab}, {Id: sibling, ParentAgentId: root},
		},
	}
	harness := startHubChannelHarness(t, hub, worker)
	data := runControl(t, "agent", "close", "id:"+tab, "--hub", harness.url).Data(t)
	assert.Equal(t, tab, data["id"])
	assert.Equal(t, "ok", data["status"])
	assert.Equal(t, true, data["tombstoned"])
	assert.NotContains(t, data, "worker_teardown")
	assert.Equal(t, []any{child}, data["closed_subagent_ids"])
	worker.mu.Lock()
	assert.Equal(t, 1, worker.lineageOnlyCalls)
	worker.mu.Unlock()
	assert.Empty(t, worker.closed())
	assert.Empty(t, worker.reviewedTabs())
	tabs := indexLayoutSnapshot(f.snapshot(t)).Tabs
	assert.NotContains(t, tabs, tab)
	assert.NotContains(t, tabs, child)
	require.Contains(t, tabs, root)
	require.Contains(t, tabs, sibling)
	place(tab)
	place(child)
	tabs = indexLayoutSnapshot(f.snapshot(t)).Tabs
	assert.Equal(t, root, tabs[tab].GetNativeRootAgentId())
	assert.Equal(t, root, tabs[child].GetNativeRootAgentId())
}

func TestAgentCloseExpandsSelectedNativeDescendants(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selected []string
	}{
		{"a parent and a sibling", []string{"parent", "sibling"}},
		{"a parent, a sibling and the parent's descendant", []string{"parent", "sibling", "child"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			root := fullTestID("native-root")
			ids := map[string]string{
				"parent": fullTestID("native-parent"), "child": fullTestID("native-child"),
				"sibling": fullTestID("native-sibling"), "unselected": fullTestID("native-unselected"),
			}
			parent, child, sibling, unselected := ids["parent"], ids["child"], ids["sibling"], ids["unselected"]
			f.publish(t, root, workerID, "", leapmuxv1.TabType_TAB_TYPE_AGENT)
			place := func(tabID string) {
				t.Helper()
				published, err := f.engine.PlaceNativeAgentTab(t.Context(), f.owner, workerID, &leapmuxv1.PlaceNativeAgentTabRequest{
					Creation: f.creation(tabID, ""), RootAgentId: root,
					InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
				}, allowTabCloseFixtureReach)
				require.NoError(t, err)
				require.Equal(t, tabID, published.GetTab().GetTabId())
			}
			for _, tabID := range []string{parent, child, sibling, unselected} {
				place(tabID)
			}
			var closed []string
			hub := &recordingHub{
				layout: f.snapshot(t), canonicalPlacement: true, workers: workerRows(workerID),
			}
			hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				closeCmd := env.GetCommand().GetCloseTabs()
				require.NotNil(t, closeCmd)
				for _, ident := range closeCmd.GetTabs() {
					closed = append(closed, ident.GetTabId())
				}
				return f.execute(t, auth.SessionCredential("native-owner-session"), env)
			}
			worker := &childCloseWorker{agents: []*leapmuxv1.AgentInfo{
				{Id: root},
				{Id: parent, ParentAgentId: root}, {Id: child, ParentAgentId: parent},
				{Id: sibling, ParentAgentId: root}, {Id: unselected, ParentAgentId: root},
			}}
			harness := startHubChannelHarness(t, hub, worker)
			args := []string{"agent", "close"}
			for _, name := range tc.selected {
				args = append(args, "id:"+ids[name])
			}
			data := runControl(t, append(args, "--hub", harness.url)...).Data(t)

			rows, ok := data["closed"].([]any)
			require.True(t, ok)
			require.Len(t, rows, 3)
			for i, tabID := range []string{parent, sibling, child} {
				row, ok := rows[i].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, tabID, row["id"])
				assert.Equal(t, "ok", row["status"])
				assert.Equal(t, true, row["tombstoned"])
			}
			assert.ElementsMatch(t, []string{parent, child, sibling}, closed)
			assert.Empty(t, worker.closed())
			assert.Empty(t, worker.reviewedTabs())
			assert.Empty(t, worker.inspectBatchReqs)
			tabs := indexLayoutSnapshot(f.snapshot(t)).Tabs
			for _, tabID := range []string{parent, child, sibling} {
				assert.NotContains(t, tabs, tabID)
			}
			require.Contains(t, tabs, root)
			require.Contains(t, tabs, unselected)

			place(parent)
			place(child)
			place(sibling)
			tabs = indexLayoutSnapshot(f.snapshot(t)).Tabs
			for _, tabID := range []string{parent, child, sibling} {
				assert.Equal(t, root, tabs[tabID].GetNativeRootAgentId())
			}
		})
	}
}

func TestTileCloseWithTabsSubmitsOneAdmittedCommand(t *testing.T) {
	f := newTabCloseLayoutFixture(t)
	workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
	const left, right = "left", "right"
	resp, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner:       f.owner,
		PrincipalID: f.owner.String(),
		ClientID:    "seed:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{{
			ClientSeq:      1,
			IdempotencyKey: "seed-split",
			Command:        cmdSplitTile(f.rootNodeID, leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, left, right, nil),
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, resp.GetResults()[0].GetCommitted())

	place := func(tabID, parent, tile string) {
		t.Helper()
		creation := f.creation(tabID, parent)
		creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tile}
		published, err := f.engine.PublishTab(t.Context(), f.owner, workerID, &leapmuxv1.TabPublication{
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Creation: creation,
			InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		}, allowTabCloseFixtureReach)
		require.NoError(t, err)
		require.NotNil(t, published.GetPublished(), published)
	}
	parent, child, independent := fullTestID("split-parent"), fullTestID("split-child"), fullTestID("independent")
	place(parent, "", left)
	place(child, parent, right)
	place(independent, "", right)

	worker := &childCloseWorker{agents: []*leapmuxv1.AgentInfo{
		{Id: parent, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		{Id: child, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		{Id: independent, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
	}}
	var submitted []*leapmuxv1.LayoutCommandEnvelope
	hub := &recordingHub{
		layout: f.snapshot(t), canonicalPlacement: true, workers: workerRows(workerID),
	}
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		assert.Empty(t, worker.closed(), "the Worker tears nothing down before the Hub acknowledges")
		submitted = append(submitted, proto.Clone(env).(*leapmuxv1.LayoutCommandEnvelope))
		return f.execute(t, auth.SessionCredential("tile-owner-session"), env)
	}
	harness := startHubChannelHarness(t, hub, worker)

	data := runControl(t, "tile", "close", left, "--with-tabs", "close", "--hub", harness.url).Data(t)

	assert.Equal(t, float64(2), data["tabs_closed"])
	cleanup, ok := data["worker_cleanup"].([]any)
	require.True(t, ok)
	require.Len(t, cleanup, 2)
	for _, row := range cleanup {
		assert.Equal(t, "ok", row.(map[string]any)["status"])
	}
	require.Len(t, submitted, 1, "one CloseTile command holds the guards and cascade closes")
	closeTile := submitted[0].GetCommand().GetCloseTile()
	require.NotNil(t, closeTile)
	assert.Equal(t, left, closeTile.GetTileId())
	require.Len(t, closeTile.GetExpectedPhysicalTabs(), 1)
	assert.Equal(t, parent, closeTile.GetExpectedPhysicalTabs()[0].GetTabId())
	require.Len(t, closeTile.GetAdditionalCloseTabs(), 1)
	assert.Equal(t, child, closeTile.GetAdditionalCloseTabs()[0].GetTabId())

	snap := indexLayoutSnapshot(f.snapshot(t))
	assert.NotContains(t, snap.Tabs, parent)
	assert.NotContains(t, snap.Tabs, child)
	require.Contains(t, snap.Tabs, independent)
	assert.Equal(t, f.rootNodeID, snap.Tabs[independent].GetTileId())
	assert.NotEmpty(t, snap.Tabs[independent].GetPosition())
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, snap.Nodes[f.rootNodeID].GetKind())
	assert.Nil(t, snap.Nodes[left])
	assert.Nil(t, snap.Nodes[right])
	assert.ElementsMatch(t, []string{parent, child}, worker.closed())
	for _, closeReq := range worker.recordedCloseReqs() {
		assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, closeReq.GetWorktreeAction())
	}
}
