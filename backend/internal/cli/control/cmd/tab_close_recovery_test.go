package cmd

import (
	"context"
	"sync"
	"testing"
	"time"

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
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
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
			state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
				tabOnWorker(tab, "root-1", "worker-A", kind).st
			state.Tabs[tab].ParentTabId = &leapmuxv1.LWWString{}
			ident := identForTab(refForTab(state.Tabs[tab]))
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
			hub := &recordingHub{materialized: state, canonicalPlacement: true, workers: workerRows("worker-A"), onSubmitOps: tabCloseHub().onSubmitOps}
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
			assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTSubmitOpsProcedure)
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
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tab, "root-1", "worker-A", kind).st
	state.Tabs[tab].ParentTabId = &leapmuxv1.LWWString{}
	ident := identForTab(refForTab(state.Tabs[tab]))
	hub := &recordingHub{materialized: state, canonicalPlacement: true, workers: workerRows("worker-A"), onSubmitOps: tabCloseHub().onSubmitOps}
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
	assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTSubmitOpsProcedure)
	assert.Empty(t, worker.closed())
	assert.Empty(t, worker.recordedPushes())

	failure = runControl(t, "tab", "close", "id:"+tab, "--worktree", "push").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "remote push target could not be verified")
	assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTSubmitOpsProcedure)
	assert.Empty(t, worker.recordedPushes())

	failure = runControl(t, "tab", "close", "id:"+tab, "--worktree", "discard").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "cannot discard")
	assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTSubmitOpsProcedure)
	assert.Empty(t, worker.recordedRemoveReqs())

	data := runControl(t, "tab", "close", "id:"+tab, "--worktree", "keep").Data(t)
	assert.Equal(t, "confirmed", data["worker_teardown"])
}

type tabCloseJournalFixture struct {
	store       store.Store
	manager     *crdt.Manager
	service     *service.CRDTService
	owner       userid.UserID
	workspaceID string
}

func newTabCloseJournalFixture(t *testing.T) tabCloseJournalFixture {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	owner := userid.MustNew(storetest.SeedUser(t, st, "close-owner").ID)
	workspace := storetest.SeedWorkspace(t, st, owner.String(), "close workspace")
	registry := crdt.NewRegistry(func(ctx context.Context, owner userid.UserID) (*crdt.Manager, error) {
		manager := crdt.NewManager(owner, service.NewCRDTJournal(st), service.NewCRDTAuthChecker(st), nil, time.Now)
		if err := manager.Bootstrap(ctx); err != nil {
			return nil, err
		}
		return manager, nil
	}, nil, crdt.WithManagerIdleTTL(0))
	t.Cleanup(func() { registry.Shutdown(30 * time.Second) })
	manager, err := registry.Get(t.Context(), owner.String())
	require.NoError(t, err)

	const node = "root"
	results, err := manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{{
		BatchId: "seed-workspace",
		Ops: []*leapmuxv1.CrdtOp{
			{OpId: "seed-root", Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: &leapmuxv1.SetNodeRegisterOp{
				NodeId: node, Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
			}}},
			{OpId: "seed-workspace", Body: &leapmuxv1.CrdtOp_CreateWorkspace{CreateWorkspace: &leapmuxv1.CreateWorkspaceOp{
				WorkspaceId: workspace, RootNodeId: node,
			}}},
		},
	}}})
	require.NoError(t, err)
	require.NotNil(t, results[0].GetCommitted())
	return tabCloseJournalFixture{store: st, manager: manager, service: service.NewCRDTService(st, registry, nil, nil), owner: owner, workspaceID: workspace}
}

func (f tabCloseJournalFixture) publish(t *testing.T, id, worker, parent string, kind leapmuxv1.TabType) {
	t.Helper()
	response, err := f.manager.PublishTab(t.Context(), worker, &leapmuxv1.TabPublication{
		TabType: kind, Creation: f.creation(id, parent),
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
	}, allowTabCloseFixtureReach)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished(), response)
}

func allowTabCloseFixtureReach(context.Context, ...string) (bool, error) {
	return true, nil
}

func (f tabCloseJournalFixture) creation(id, parent string) *leapmuxv1.TabCreation {
	return &leapmuxv1.TabCreation{
		TabId: id, Placement: &leapmuxv1.TabPlacement{
			WorkspaceId: f.workspaceID, Destination: &leapmuxv1.TabPlacement_TileId{TileId: "root"},
			Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST, ParentTabId: parent,
		},
	}
}

func (f tabCloseJournalFixture) submit(t *testing.T, credential auth.CredentialIdentity, batch *leapmuxv1.OpBatch) (*leapmuxv1.BatchResult, error) {
	t.Helper()
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner, Credential: credential, Scopes: authscope.UnscopedGrant()})
	response, err := f.service.SubmitOps(ctx, &leapmuxv1.SubmitOpsRequest{Batches: []*leapmuxv1.OpBatch{batch}})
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
	}{
		{name: "lost leaf"},
		{name: "lost parent", children: true},
		{name: "registered offline parent", children: true, registered: true},
		{name: "delegated refusal", children: true, delegated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTabCloseJournalFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			otherWorkerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			stale, child, grandchild := fullTestID("stale"), fullTestID("survivor"), fullTestID("nested")
			f.publish(t, stale, workerID, "", kind)
			if tc.children {
				f.publish(t, child, otherWorkerID, stale, kind)
				f.publish(t, grandchild, otherWorkerID, child, kind)
			}
			previous := f.manager.Materialized(crdt.SubscriberFilter{})
			hub := &recordingHub{
				materialized: previous, canonicalPlacement: true, workers: workerRows(workerID, otherWorkerID),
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
			var submitted []*leapmuxv1.OpBatch
			hub.onSubmitBatch = func(batch *leapmuxv1.OpBatch) (*leapmuxv1.BatchResult, error) {
				mu.Lock()
				submitted = append(submitted, batch)
				mu.Unlock()
				return f.submit(t, credential, batch)
			}
			batches := func() []*leapmuxv1.OpBatch {
				mu.Lock()
				defer mu.Unlock()
				return append([]*leapmuxv1.OpBatch(nil), submitted...)
			}
			worker := &childCloseWorker{}
			harness := startHubChannelHarness(t, hub, worker)

			result := runControl(t, "tab", "close", "id:"+stale, "--layout-only", "--hub", harness.url)
			switch {
			case tc.registered:
				assert.Contains(t, result.requireFailure(t, cli.CodeUsage).Message, "still registered")
				require.Empty(t, batches())
				assert.True(t, proto.Equal(previous, f.manager.Materialized(crdt.SubscriberFilter{})))
				normal := runControl(t, "tab", "close", "id:"+stale, "--worktree", "keep", "--allow-busy", "--hub", harness.url).Data(t)
				rows, ok := normal["closed"].([]any)
				require.True(t, ok)
				require.Len(t, rows, 3)
				for _, raw := range rows {
					assert.Equal(t, "pending", raw.(map[string]any)["worker_teardown"])
				}
				require.Len(t, batches(), 1)
				require.Len(t, batches()[0].GetTabClosePlans(), 1)
				assert.Empty(t, f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs())
			case tc.delegated:
				result.requireFailure(t, cli.CodeConflict)
				require.Len(t, batches(), 1)
				assert.True(t, proto.Equal(previous, f.manager.Materialized(crdt.SubscriberFilter{})))
			default:
				data := result.Data(t)
				assert.Equal(t, stale, data["id"])
				assert.Equal(t, "ok", data["status"])
				assert.Equal(t, true, data["tombstoned"])
				assert.NotContains(t, data, "worker_teardown")
				require.Len(t, batches(), 1)
				assert.Empty(t, batches()[0].GetTabClosePlans())
				tabs := f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
				assert.NotContains(t, tabs, stale)
				if tc.children {
					require.Len(t, tabs, 2)
					assert.Equal(t, "", tabs[child].GetParentTabId().GetValue())
					assert.Equal(t, child, tabs[grandchild].GetParentTabId().GetValue())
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
	f := newTabCloseJournalFixture(t)
	workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
	root, tab, child, sibling := fullTestID("native-root"), fullTestID("native-tab"), fullTestID("native-child"), fullTestID("native-sibling")
	f.publish(t, root, workerID, "", leapmuxv1.TabType_TAB_TYPE_AGENT)
	place := func(id string) {
		t.Helper()
		published, err := f.manager.PlaceNativeAgentTab(t.Context(), workerID, &leapmuxv1.PlaceNativeAgentTabRequest{
			Creation: f.creation(id, ""), RootAgentId: root,
			InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		}, allowTabCloseFixtureReach)
		require.NoError(t, err)
		require.Equal(t, id, published.GetTab().GetTabId())
	}
	place(tab)
	place(child)
	place(sibling)
	hub := &recordingHub{
		materialized: f.manager.Materialized(crdt.SubscriberFilter{}), canonicalPlacement: true, workers: workerRows(workerID),
	}
	hub.onSubmitBatch = func(batch *leapmuxv1.OpBatch) (*leapmuxv1.BatchResult, error) {
		assert.Empty(t, batch.GetTabClosePlans())
		var closed []string
		for _, op := range batch.GetOps() {
			closed = append(closed, op.GetTombstoneTab().GetTab().GetTabId())
		}
		assert.ElementsMatch(t, []string{tab, child}, closed)
		return f.submit(t, auth.SessionCredential("native-owner-session"), batch)
	}
	worker := &childCloseWorker{
		closeResp: &leapmuxv1.CloseTabResponse{DescendantAgentIds: []string{child}},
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
	tabs := f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	assert.NotContains(t, tabs, tab)
	assert.NotContains(t, tabs, child)
	require.Contains(t, tabs, root)
	require.Contains(t, tabs, sibling)
	place(tab)
	place(child)
	tabs = f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	assert.Equal(t, root, tabs[tab].GetNativeRootAgentId().GetValue())
	assert.Equal(t, root, tabs[child].GetNativeRootAgentId().GetValue())
}

// The Hub stores only the native root of a view. The provider's parent link
// between two views lives on the Worker, so a selected native view closes its
// own native descendants even while its ordinary root stays open.
func TestAgentCloseExpandsSelectedNativeDescendants(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selected []string
	}{
		{"a parent and a sibling", []string{"parent", "sibling"}},
		{"a parent, a sibling and the parent's descendant", []string{"parent", "sibling", "child"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTabCloseJournalFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			root := fullTestID("native-root")
			ids := map[string]string{
				"parent": fullTestID("native-parent"), "child": fullTestID("native-child"),
				"sibling": fullTestID("native-sibling"), "unselected": fullTestID("native-unselected"),
			}
			parent, child, sibling, unselected := ids["parent"], ids["child"], ids["sibling"], ids["unselected"]
			f.publish(t, root, workerID, "", leapmuxv1.TabType_TAB_TYPE_AGENT)
			place := func(id string) {
				t.Helper()
				published, err := f.manager.PlaceNativeAgentTab(t.Context(), workerID, &leapmuxv1.PlaceNativeAgentTabRequest{
					Creation: f.creation(id, ""), RootAgentId: root,
					InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
				}, allowTabCloseFixtureReach)
				require.NoError(t, err)
				require.Equal(t, id, published.GetTab().GetTabId())
			}
			for _, id := range []string{parent, child, sibling, unselected} {
				place(id)
			}
			var tombstoned []string
			hub := &recordingHub{
				materialized: f.manager.Materialized(crdt.SubscriberFilter{}), canonicalPlacement: true, workers: workerRows(workerID),
			}
			hub.onSubmitBatch = func(batch *leapmuxv1.OpBatch) (*leapmuxv1.BatchResult, error) {
				assert.Empty(t, batch.GetTabClosePlans())
				for _, op := range batch.GetOps() {
					tombstoned = append(tombstoned, op.GetTombstoneTab().GetTab().GetTabId())
				}
				return f.submit(t, auth.SessionCredential("native-owner-session"), batch)
			}
			worker := &childCloseWorker{agents: []*leapmuxv1.AgentInfo{
				{Id: root},
				{Id: parent, ParentAgentId: root}, {Id: child, ParentAgentId: parent},
				{Id: sibling, ParentAgentId: root}, {Id: unselected, ParentAgentId: root},
			}}
			harness := startHubChannelHarness(t, hub, worker)
			args := []string{"agent", "close"}
			for _, id := range tc.selected {
				args = append(args, "id:"+ids[id])
			}
			data := runControl(t, append(args, "--hub", harness.url)...).Data(t)

			// The rows keep the selector's first-seen order. The descendant is last
			// when the command adds it, and it keeps the selector's position when the
			// caller selects it as well.
			rows, ok := data["closed"].([]any)
			require.True(t, ok)
			require.Len(t, rows, 3)
			for i, id := range []string{parent, sibling, child} {
				row, ok := rows[i].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, id, row["id"])
				assert.Equal(t, "ok", row["status"])
				assert.Equal(t, true, row["tombstoned"])
			}
			// One accepted batch closes each of the three views exactly once.
			assert.ElementsMatch(t, []string{parent, child, sibling}, tombstoned)
			assert.Empty(t, worker.closed())
			assert.Empty(t, worker.reviewedTabs())
			assert.Empty(t, worker.inspectBatchReqs)
			tabs := f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
			for _, id := range []string{parent, child, sibling} {
				assert.NotContains(t, tabs, id)
			}
			require.Contains(t, tabs, root)
			require.Contains(t, tabs, unselected)

			// The views reopen under the same root.
			place(parent)
			place(child)
			place(sibling)
			tabs = f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
			for _, id := range []string{parent, child, sibling} {
				assert.Equal(t, root, tabs[id].GetNativeRootAgentId().GetValue())
			}
		})
	}
}

// A tile close that takes a child from the sibling tile must satisfy the
// Hub's validator, which refuses a register write on a tab that the same
// batch tombstones. The CLI builds one batch with the exact tombstone set and
// the layout writes of the surviving tabs.
func TestTileCloseWithTabsSubmitsOneAdmittedBatch(t *testing.T) {
	f := newTabCloseJournalFixture(t)
	workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
	const left, right = "left", "right"
	reg := func(opID string, set *leapmuxv1.SetNodeRegisterOp) *leapmuxv1.CrdtOp {
		return &leapmuxv1.CrdtOp{OpId: opID, Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: set}}
	}
	split := []*leapmuxv1.CrdtOp{
		reg("seed-split", &leapmuxv1.SetNodeRegisterOp{NodeId: "root", Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT}}),
		reg("seed-direction", &leapmuxv1.SetNodeRegisterOp{NodeId: "root", Field: &leapmuxv1.SetNodeRegisterOp_Direction{Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL}}),
		reg("seed-ratios", &leapmuxv1.SetNodeRegisterOp{NodeId: "root", Field: &leapmuxv1.SetNodeRegisterOp_Ratios{Ratios: &leapmuxv1.DoubleList{Values: crdt.EqualRatios(2)}}}),
	}
	for i, leaf := range []string{left, right} {
		split = append(split,
			reg("seed-"+leaf+"-kind", &leapmuxv1.SetNodeRegisterOp{NodeId: leaf, Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}}),
			reg("seed-"+leaf+"-parent", &leapmuxv1.SetNodeRegisterOp{NodeId: leaf, Field: &leapmuxv1.SetNodeRegisterOp_ParentId{ParentId: "root"}}),
			reg("seed-"+leaf+"-position", &leapmuxv1.SetNodeRegisterOp{NodeId: leaf, Field: &leapmuxv1.SetNodeRegisterOp_Position{Position: []string{"a0", "a1"}[i]}}),
		)
	}
	results, err := f.manager.SubmitInternal(t.Context(), crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{{BatchId: "seed-split", Ops: split}}})
	require.NoError(t, err)
	for _, result := range results {
		require.NotNil(t, result.GetCommitted(), result)
	}
	place := func(id, parent, tile string) {
		t.Helper()
		creation := f.creation(id, parent)
		creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tile}
		published, err := f.manager.PublishTab(t.Context(), workerID, &leapmuxv1.TabPublication{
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
	var submitted []*leapmuxv1.OpBatch
	hub := &recordingHub{
		materialized: f.manager.Materialized(crdt.SubscriberFilter{}), canonicalPlacement: true, workers: workerRows(workerID),
	}
	hub.onSubmitBatch = func(batch *leapmuxv1.OpBatch) (*leapmuxv1.BatchResult, error) {
		assert.Empty(t, worker.closed(), "the Worker tears nothing down before the Hub acknowledges")
		submitted = append(submitted, batch)
		return f.submit(t, auth.SessionCredential("tile-owner-session"), batch)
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
	require.Len(t, submitted, 1, "one batch holds the tombstones and the layout writes")
	batch := submitted[0]
	require.Len(t, batch.GetTabClosePlans(), 1)
	assert.Equal(t, parent, batch.GetTabClosePlans()[0].GetRoot().GetTab().GetTabId())
	require.Len(t, batch.GetTabClosePlans()[0].GetDescendants(), 1)
	assert.Equal(t, child, batch.GetTabClosePlans()[0].GetDescendants()[0].GetTab().GetTabId())
	require.Len(t, batch.GetStructuralTabClosePlans(), 1)
	structural := batch.GetStructuralTabClosePlans()[0]
	assert.Equal(t, left, structural.GetNodeId())
	require.Len(t, structural.GetPhysicalTabs(), 1)
	assert.Equal(t, parent, structural.GetPhysicalTabs()[0].GetTabId())
	var tombstoned []string
	for _, op := range batch.GetOps() {
		if id := op.GetTombstoneTab().GetTab().GetTabId(); id != "" {
			tombstoned = append(tombstoned, id)
		}
		// A closed tab takes no register write in the batch that closes it.
		assert.NotContains(t, []string{parent, child}, op.GetSetTabRegister().GetTab().GetTabId(), "op %s", op.GetOpId())
	}
	assert.ElementsMatch(t, []string{parent, child}, tombstoned)

	state := f.manager.Materialized(crdt.SubscriberFilter{})
	tabs := state.GetTabs()
	assert.NotContains(t, tabs, parent)
	assert.NotContains(t, tabs, child)
	require.Contains(t, tabs, independent)
	// The two-leaf split collapses, so the surviving tab moves to the root leaf.
	assert.Equal(t, "root", tabs[independent].GetTileId().GetValue())
	assert.NotEmpty(t, tabs[independent].GetPosition().GetValue())
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, state.GetNodes()["root"].GetKind().GetValue())
	for _, leaf := range []string{left, right} {
		assert.False(t, state.GetNodes()[leaf] != nil && crdt.HLCIsZero(state.GetNodes()[leaf].GetTombstoneAt()), "leaf %s stays live", leaf)
	}
	assert.ElementsMatch(t, []string{parent, child}, worker.closed())
	for _, close := range worker.recordedCloseReqs() {
		assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, close.GetWorktreeAction())
	}
}
