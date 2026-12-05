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

func TestTabCloseSingleRequiresLaterCheckoutDecision(t *testing.T) {
	const kind = leapmuxv1.TabType_TAB_TYPE_FILE
	const checkout = "/repo/linked"
	tab := fullTestID("late-checkout-review")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tab, "root-1", "worker-A", kind).st
	state.Tabs[tab].ParentTabId = &leapmuxv1.LWWString{}
	ident := identForTab(refForTab(state.Tabs[tab]))
	hub := &recordingHub{materialized: state, canonicalPlacement: true, workers: workerRows("worker-A"), onSubmitOps: tabCloseHub().onSubmitOps}
	worker := &childCloseWorker{
		inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				Tabs: []*leapmuxv1.TabIdent{ident}, CheckoutPath: checkout,
				Target:      leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_NO_ACTION,
			}},
		},
		inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
			Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, ShouldPrompt: true,
			WorkingDir: checkout, WorktreePath: checkout,
			GitState: &leapmuxv1.BranchGitState{HasUncommittedChanges: true},
		},
	}
	startSpawnIPC(t, hub, worker)

	failure := runControl(t, "tab", "close", "id:"+tab).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, checkout)
	assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTSubmitOpsProcedure)
	assert.Empty(t, worker.closed())
	assert.Empty(t, worker.recordedPushes())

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
	const kind = leapmuxv1.TabType_TAB_TYPE_FILE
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
