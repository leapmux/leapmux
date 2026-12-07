package service

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestTabCloseSubmissionGuardsAreAbsentFromDurableJournal(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	response, err := f.call(t.Context(), firstLeafPublication(ws, "reviewed-file"))
	require.NoError(t, err)
	tab := response.GetPublished()
	require.NotNil(t, tab)
	root := tab.GetTileId()
	const selected, sibling = "selected-leaf", "sibling-leaf"
	ops := publicationChildLeaves(root, selected, sibling)
	ops = append(ops,
		publicationNodeKind(root, leapmuxv1.NodeKind_NODE_KIND_SPLIT),
		publicationNodeSet(root, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Direction{Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL}}),
		publicationNodeSet(root, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Ratios{Ratios: &leapmuxv1.DoubleList{Values: []float64{0.5, 0.5}}}}),
		publicationSetTile(tab.GetTab(), selected),
	)
	split := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: "split-reviewed-root", Ops: ops})
	require.NotNil(t, split.GetCommitted(), split)
	survivorRequest := firstLeafPublication(ws, "surviving-file")
	survivorRequest.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: sibling}
	survivor := publishFixtureTab(t, f, f.workerToken, survivorRequest)

	events := make(chan *leapmuxv1.WatchUserEvent, 8)
	state, unsubscribe := f.manager.Subscribe(&crdt.Subscriber{
		UserID: f.owner.String(), Filter: crdt.NewSubscriberFilter(map[string]bool{ws: true}),
		Send: func(event *crdt.MarshaledEvent) error {
			select {
			case events <- event.Event:
				return nil
			default:
				return crdt.ErrSubscriberSlow
			}
		},
	})
	defer unsubscribe()
	batch := &leapmuxv1.OpBatch{
		BatchId: "reviewed-file-close", Ops: []*leapmuxv1.CrdtOp{
			publicationTombstone(tab.GetTab()),
			publicationTombstoneNode(selected),
			publicationSetTile(survivor.GetTab(), root),
			publicationTombstoneNode(sibling),
			publicationNodeKind(root, leapmuxv1.NodeKind_NODE_KIND_LEAF),
		},
		TabClosePlans: []*leapmuxv1.TabClosePlan{{Root: publicationCloseTarget(tab, state)}},
		StructuralTabClosePlans: []*leapmuxv1.StructuralTabClosePlan{{
			Target:       &leapmuxv1.StructuralTabClosePlan_NodeId{NodeId: selected},
			PhysicalTabs: []*leapmuxv1.TabIdent{tab.GetTab()},
		}},
	}
	index := store.ListOwnedTabsByWorkspaceParams{UserID: f.owner, WorkspaceID: ws}
	beforeOwned, err := f.base.WorkspaceTabIndex().ListOwnedTabsByWorkspace(t.Context(), index)
	require.NoError(t, err)
	beforeBatches, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		ops  []*leapmuxv1.CrdtOp
	}{
		{
			name: "position change on reviewed leaf",
			ops: []*leapmuxv1.CrdtOp{
				publicationNodeSet(selected, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Position{Position: "z"}}),
			},
		},
		{
			name: "close the other leaf",
			ops: []*leapmuxv1.CrdtOp{
				publicationSetTile(survivor.GetTab(), selected),
				publicationTombstoneNode(sibling),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forged := proto.CloneOf(batch)
			forged.BatchId = id.Generate()
			forged.Ops = append(forged.Ops[:1], tc.ops...)
			result := f.submit(t, f.session(), forged)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, result.GetRejected().GetReason())
			after := f.manager.Materialized(crdt.SubscriberFilter{})
			assert.True(t, proto.Equal(state, after))
			afterOwned, err := f.base.WorkspaceTabIndex().ListOwnedTabsByWorkspace(t.Context(), index)
			require.NoError(t, err)
			assert.Equal(t, beforeOwned, afterOwned)
			afterBatches, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
			require.NoError(t, err)
			assert.Equal(t, beforeBatches, afterBatches)
			assert.Empty(t, events)
		})
	}

	result := f.submit(t, f.session(), batch)
	require.NotNil(t, result.GetCommitted(), result)
	f.manager.WithStateRLock(func(after *leapmuxv1.UserCrdtState) {
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, after.GetNodes()[root].GetKind().GetValue())
		assert.False(t, crdt.HLCIsZero(after.GetNodes()[selected].GetTombstoneAt()))
		assert.False(t, crdt.HLCIsZero(after.GetNodes()[sibling].GetTombstoneAt()))
		assert.Equal(t, root, after.GetTabs()[survivor.GetTab().GetTabId()].GetTileId().GetValue())
	})
	rows, err := f.base.UserOpBatches().ListAfter(t.Context(), store.ListUserOpBatchesAfterParams{
		UserID: f.owner, AfterPhysicalMs: state.GetMaxHlc().GetPhysical(),
		AfterLogical: state.GetMaxHlc().GetLogical(), Limit: 2,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	persisted := &leapmuxv1.OpBatch{}
	require.NoError(t, proto.Unmarshal(rows[0].BatchPayload, persisted))
	require.Equal(t, batch.GetBatchId(), persisted.GetBatchId())
	require.Len(t, persisted.GetOps(), len(batch.GetOps()))
	assert.True(t, proto.Equal(tab.GetTab(), persisted.GetOps()[0].GetTombstoneTab().GetTab()))
	assert.Equal(t, selected, persisted.GetOps()[1].GetTombstoneNode().GetNodeId())
	assert.Empty(t, persisted.GetTabClosePlans())
	assert.Empty(t, persisted.GetStructuralTabClosePlans())

	var liveBatch *leapmuxv1.OpBatch
	for range len(events) {
		if event := <-events; event.GetBatch() != nil {
			require.Nil(t, liveBatch)
			liveBatch = event.GetBatch()
		}
	}
	require.NotNil(t, liveBatch)
	require.Equal(t, batch.GetBatchId(), liveBatch.GetBatchId())
	require.Empty(t, liveBatch.GetTabClosePlans())
	require.Empty(t, liveBatch.GetStructuralTabClosePlans())
	delta, err := f.manager.SubscribeWithACL(t.Context(), &crdt.Subscriber{
		UserID: f.owner.String(), Send: func(*crdt.MarshaledEvent) error { return nil },
	}, state.GetMaxHlc(), state.GetCurrentEpoch(), func() (map[string]bool, error) { return map[string]bool{ws: true}, nil })
	require.NoError(t, err)
	defer delta.Unsub()()
	require.Equal(t, crdt.SubscribeDelta, delta.Mode())
	var deltaBatch *leapmuxv1.OpBatch
	for _, frame := range delta.Delta().GetFrames() {
		if frame.GetBatch() != nil {
			require.Nil(t, deltaBatch)
			deltaBatch = frame.GetBatch()
		}
	}
	require.NotNil(t, deltaBatch)
	assert.True(t, proto.Equal(liveBatch, deltaBatch))

	retry := f.submit(t, f.session(), batch)
	assert.True(t, proto.Equal(result, retry))
	logical := proto.CloneOf(batch)
	logical.TabClosePlans[0].Root.ParentTabId = "forged-parent"
	collision := f.submit(t, f.session(), logical)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_OP_ID_COLLISION, collision.GetRejected().GetReason())
	structural := proto.CloneOf(batch)
	structural.StructuralTabClosePlans[0].PhysicalTabs = nil
	collision = f.submit(t, f.session(), structural)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_OP_ID_COLLISION, collision.GetRejected().GetReason())
}

func TestStructuralCloseConvertsRegisteredRootToEmptyLeaf(t *testing.T) {
	t.Parallel()
	for _, floating := range []bool{false, true} {
		t.Run(fmt.Sprintf("floating_%t", floating), func(t *testing.T) {
			f := newPublicationLifecycleFixture(t)
			ws := f.createPendingWorkspace(t)
			f.failList.Store(false)
			tab := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "grid-file"))
			root := tab.GetTileId()
			const windowID = "converted-window"
			if floating {
				root = "converted-window-root"
				createPublicationWindow(t, f, ws, windowID, root)
			}
			const cell = "grid-cell"
			ops := publicationChildLeaves(root, cell)
			ops = append(ops,
				publicationNodeKind(root, leapmuxv1.NodeKind_NODE_KIND_GRID),
				publicationNodeSet(root, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Rows{Rows: 1}}),
				publicationNodeSet(root, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Cols{Cols: 1}}),
				publicationNodeSet(root, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_RowRatios{RowRatios: &leapmuxv1.DoubleList{Values: []float64{1}}}}),
				publicationNodeSet(root, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_ColRatios{ColRatios: &leapmuxv1.DoubleList{Values: []float64{1}}}}),
				publicationSetTile(tab.GetTab(), cell),
			)
			grid := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: "make-reviewed-grid", Ops: ops})
			require.NotNil(t, grid.GetCommitted(), grid)
			otherRoot := tab.GetTileId()
			if !floating {
				otherRoot = "outside-grid-root"
				createPublicationWindow(t, f, ws, "outside-grid-window", otherRoot)
			}
			otherRequest := firstLeafPublication(ws, "outside-grid-file")
			otherRequest.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: otherRoot}
			other := publishFixtureTab(t, f, f.workerToken, otherRequest)
			before := f.manager.Materialized(crdt.SubscriberFilter{})
			batch := &leapmuxv1.OpBatch{
				BatchId: "close-reviewed-grid", Ops: []*leapmuxv1.CrdtOp{
					publicationTombstone(tab.GetTab()),
					publicationTombstoneNode(cell),
					publicationNodeKind(root, leapmuxv1.NodeKind_NODE_KIND_LEAF),
				},
				TabClosePlans: []*leapmuxv1.TabClosePlan{{Root: publicationCloseTarget(tab, before)}},
				StructuralTabClosePlans: []*leapmuxv1.StructuralTabClosePlan{{
					Target: &leapmuxv1.StructuralTabClosePlan_NodeId{NodeId: root}, PhysicalTabs: []*leapmuxv1.TabIdent{tab.GetTab()},
				}},
			}
			forged := proto.CloneOf(batch)
			forged.BatchId = "leave-reviewed-grid-cell-live"
			forged.Ops = []*leapmuxv1.CrdtOp{forged.Ops[0], forged.Ops[2]}
			result := f.submit(t, f.session(), forged)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, result.GetRejected().GetReason())
			assert.True(t, proto.Equal(before, f.manager.Materialized(crdt.SubscriberFilter{})))

			forged = proto.CloneOf(batch)
			forged.BatchId = "move-file-into-reviewed-grid"
			forged.Ops = append(forged.Ops, publicationSetTile(other.GetTab(), root))
			result = f.submit(t, f.session(), forged)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, result.GetRejected().GetReason())
			assert.True(t, proto.Equal(before, f.manager.Materialized(crdt.SubscriberFilter{})))

			result = f.submit(t, f.session(), batch)
			require.NotNil(t, result.GetCommitted(), result)
			f.manager.WithStateRLock(func(after *leapmuxv1.UserCrdtState) {
				assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, after.GetNodes()[root].GetKind().GetValue())
				assert.True(t, crdt.HLCIsZero(after.GetNodes()[root].GetTombstoneAt()))
				assert.False(t, crdt.HLCIsZero(after.GetNodes()[cell].GetTombstoneAt()))
				assert.False(t, crdt.HLCIsZero(after.GetTabs()[tab.GetTab().GetTabId()].GetTombstoneAt()))
				if floating {
					assert.Equal(t, root, after.GetFloatingWindows()[windowID].GetRootNodeId())
				} else {
					assert.Equal(t, root, after.GetWorkspaces()[ws].GetRootNodeId())
				}
			})
		})
	}
}

func publicationChildLeaves(parentID string, nodeIDs ...string) []*leapmuxv1.CrdtOp {
	var ops []*leapmuxv1.CrdtOp
	for i, nodeID := range nodeIDs {
		ops = append(ops,
			publicationNodeKind(nodeID, leapmuxv1.NodeKind_NODE_KIND_LEAF),
			publicationNodeSet(nodeID, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_ParentId{ParentId: parentID}}),
			publicationNodeSet(nodeID, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Position{Position: fmt.Sprintf("a%d", i)}}),
		)
	}
	return ops
}

func publicationNodeKind(nodeID string, kind leapmuxv1.NodeKind) *leapmuxv1.CrdtOp {
	return publicationNodeSet(nodeID, &leapmuxv1.SetNodeRegisterOp{Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: kind}})
}

func publicationNodeSet(nodeID string, op *leapmuxv1.SetNodeRegisterOp) *leapmuxv1.CrdtOp {
	op.NodeId = nodeID
	return &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: op}}
}

func publicationTombstoneNode(nodeID string) *leapmuxv1.CrdtOp {
	return &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_TombstoneNode{TombstoneNode: &leapmuxv1.TombstoneNodeOp{NodeId: nodeID}}}
}

func firstLeafAgentPublication(workspaceID, tabID string) *leapmuxv1.TabPublication {
	req := firstLeafPublication(workspaceID, tabID)
	req.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	return req
}

func publicationSetParent(tab *leapmuxv1.TabIdent, parentID string) *leapmuxv1.CrdtOp {
	return &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
		Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_ParentTabId{ParentTabId: parentID},
	}}}
}

func TestSubmitOpsOwnerSessionCanDetachChildrenOfLostWorker(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	parentRequest := firstLeafAgentPublication(ws, "lost-parent")
	parent := publishFixtureTab(t, f, f.workerToken, parentRequest)
	leaf := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "lost-leaf"))
	otherWorker, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	childReq := fixtureChildPublication(ws, "surviving-child", parent.GetTab().GetTabId())
	childReq.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	child := publishFixtureTab(t, f, otherToken, childReq)
	grandchild := publishFixtureTab(t, f, otherToken, fixtureChildPublication(ws, "surviving-grandchild", child.GetTab().GetTabId()))

	layoutOnly := &leapmuxv1.OpBatch{BatchId: "lost-parent-recovery", Ops: []*leapmuxv1.CrdtOp{
		publicationSetParent(child.GetTab(), ""), publicationTombstone(parent.GetTab()), publicationTombstone(leaf.GetTab()),
	}}
	pre := f.manager.Materialized(crdt.SubscriberFilter{})
	// The connector has never connected its Worker stream. Its registration
	// still permits normal closes and requires review of the subtree.
	offline := f.submit(t, f.session(), layoutOnly)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, offline.GetRejected().GetReason())
	assert.True(t, proto.Equal(pre, f.manager.Materialized(crdt.SubscriberFilter{})))

	require.NoError(t, f.base.Workers().MarkDeleted(t.Context(), f.workerID))
	deleted, err := f.base.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	bearer := &auth.UserInfo{ID: f.owner, Credential: auth.DelegationCredential("active-worker-token", otherWorker.ID), Scopes: authscope.UnscopedGrant()}
	denied := f.submit(t, bearer, layoutOnly)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, denied.GetRejected().GetReason())
	mixed := proto.CloneOf(layoutOnly)
	mixed.BatchId = "mixed-worker-close"
	mixed.Ops = append(mixed.Ops, publicationTombstone(grandchild.GetTab()))
	denied = f.submit(t, f.session(), mixed)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, denied.GetRejected().GetReason())
	assert.True(t, proto.Equal(pre, f.manager.Materialized(crdt.SubscriberFilter{})))

	stale := proto.CloneOf(layoutOnly)
	stale.BatchId = "stale-detach-recovery"
	stale.Ops = append(stale.Ops, publicationSetParent(grandchild.GetTab(), ""))
	denied = f.submit(t, f.session(), stale)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, denied.GetRejected().GetReason())
	assert.True(t, proto.Equal(pre, f.manager.Materialized(crdt.SubscriberFilter{})))

	closed := f.submit(t, f.session(), layoutOnly)
	require.NotNil(t, closed.GetCommitted(), closed)
	after := f.manager.Materialized(crdt.SubscriberFilter{})
	assert.NotContains(t, after.GetTabs(), parent.GetTab().GetTabId())
	assert.NotContains(t, after.GetTabs(), leaf.GetTab().GetTabId())
	assert.Equal(t, "", after.GetTabs()[child.GetTab().GetTabId()].GetParentTabId().GetValue())
	assert.Equal(t, child.GetTab().GetTabId(), after.GetTabs()[grandchild.GetTab().GetTabId()].GetParentTabId().GetValue())
	for _, expected := range []*leapmuxv1.PublishedTab{child, grandchild} {
		owned, err := f.base.WorkspaceTabIndex().GetOwned(t.Context(), store.GetOwnedTabParams{UserID: f.owner, TabID: expected.GetTab().GetTabId()})
		require.NoError(t, err)
		assert.Equal(t, otherWorker.ID, owned.WorkerID)
		assert.Equal(t, after.GetTabs()[expected.GetTab().GetTabId()].GetParentTabId().GetValue(), owned.ParentTabID)
	}
	ordinaryReplay, err := f.client.PublishTab(publicationConnectorContext(t.Context(), otherToken), &leapmuxv1.PublishTabRequest{Publication: parentRequest})
	require.NoError(t, err)
	require.NotNil(t, ordinaryReplay.GetRejected())
	f.manager.TickHousekeeping(t.Context())
	persisted, _, err := NewCRDTJournal(f.base).LoadState(t.Context(), f.owner.String())
	require.NoError(t, err)
	require.NotNil(t, persisted)
	require.NotContains(t, persisted.GetTabs(), parent.GetTab().GetTabId())
	receipt, err := f.base.WorkerTabPublications().GetByTabID(t.Context(), f.owner, parent.GetTab().GetTabId())
	require.NoError(t, err)
	assert.Equal(t, f.workerID, receipt.WorkerID)
	ordinaryReplay, err = f.client.PublishTab(publicationConnectorContext(t.Context(), otherToken), &leapmuxv1.PublishTabRequest{Publication: parentRequest})
	require.NoError(t, err)
	require.NotNil(t, ordinaryReplay.GetRejected())
}

func TestChildPublicationAndSubmitOpsApplyEndpointReach(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "parent"))
	otherWorker, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	foreign := storetest.SeedUser(t, f.base, "foreign-minter-owner")
	foreignWorker, foreignToken := hubtestutil.CreateTestWorker(t, f.base, foreign.ID)
	foreignWorkspace, err := f.workspaces.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(foreign.ID)}),
		&leapmuxv1.CreateWorkspaceRequest{Title: "Foreign parent workspace"})
	require.NoError(t, err)
	foreignParent := publishFixtureTab(t, f, foreignToken, firstLeafAgentPublication(foreignWorkspace.GetWorkspaceId(), "foreign-parent"))
	ownCtx := publicationConnectorContext(t.Context(), otherToken)

	for _, scenario := range []struct {
		label  string
		minter string
		allow  bool
	}{
		{label: "A-only minter", minter: foreignWorker.ID},
		{label: "direct client", allow: true},
		{label: "local IPC", minter: otherWorker.ID, allow: true},
		{label: "relayed launch", minter: f.workerID, allow: true},
	} {
		t.Run(scenario.label, func(t *testing.T) {
			request := fixtureChildPublication(ws, id.Generate(), parent.GetTab().GetTabId())
			if scenario.minter != "" {
				request.InitiatingAuthority = &leapmuxv1.TabPublication_InitiatingWorkerId{InitiatingWorkerId: scenario.minter}
			}
			published, err := f.client.PublishTab(ownCtx, &leapmuxv1.PublishTabRequest{Publication: request})
			require.NoError(t, err)
			if scenario.allow {
				require.Equal(t, parent.GetTab().GetTabId(), published.GetPublished().GetParentTabId(), published)
			} else {
				require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, published.GetRejected().GetReason(), published)
			}

			child := publishFixtureTab(t, f, otherToken, firstLeafPublication(ws, id.Generate()))
			caller := f.session()
			if scenario.minter != "" {
				caller.Credential = auth.DelegationCredential(id.Generate(), scenario.minter)
			}
			result := f.submit(t, caller, &leapmuxv1.OpBatch{BatchId: id.Generate(), Ops: []*leapmuxv1.CrdtOp{
				publicationSetParent(child.GetTab(), parent.GetTab().GetTabId()),
			}})
			owned, err := f.base.WorkspaceTabIndex().GetOwned(t.Context(), store.GetOwnedTabParams{UserID: f.owner, TabID: child.GetTab().GetTabId()})
			require.NoError(t, err)
			if scenario.allow {
				require.NotNil(t, result.GetCommitted(), result)
				require.Equal(t, parent.GetTab().GetTabId(), owned.ParentTabID)
			} else {
				require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, result.GetRejected().GetReason(), result)
				require.Empty(t, owned.ParentTabID)
			}
		})
	}

	for _, parentID := range []string{"unknown-parent", foreignParent.GetTab().GetTabId()} {
		request := fixtureChildPublication(ws, id.Generate(), parentID)
		denied, err := f.client.PublishTab(ownCtx, &leapmuxv1.PublishTabRequest{Publication: request})
		require.NoError(t, err)
		require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, denied.GetRejected().GetReason())
		assert.NotContains(t, f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), request.GetCreation().GetTabId())
	}

	// The retry cannot change the captured parent, even when the replacement
	// would permit an ordinary attachment in this workspace.
	request := fixtureChildPublication(ws, "immutable-child", parent.GetTab().GetTabId())
	first := publishFixtureTab(t, f, otherToken, request)
	request.Creation.Placement.ParentTabId = ""
	_, err = f.client.PublishTab(ownCtx, &leapmuxv1.PublishTabRequest{Publication: request})
	require.ErrorContains(t, err, "a different creation request")
	assert.Equal(t, first.GetParentTabId(), f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()[first.GetTab().GetTabId()].GetParentTabId().GetValue())
}

func TestSubmitOpsRefusesInvalidCloseGuardsWithoutEffects(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "guard-parent"))
	child := publishFixtureTab(t, f, f.workerToken, fixtureChildPublication(ws, "guard-child", parent.GetTab().GetTabId()))
	before := f.manager.Materialized(crdt.SubscriberFilter{})
	plan := &leapmuxv1.TabClosePlan{
		Root:        publicationCloseTarget(parent, before),
		Descendants: []*leapmuxv1.TabCloseTarget{publicationCloseTarget(child, before)},
	}
	reviewed := &leapmuxv1.OpBatch{
		TabClosePlans: []*leapmuxv1.TabClosePlan{plan},
		Ops:           []*leapmuxv1.CrdtOp{publicationTombstone(parent.GetTab()), publicationTombstone(child.GetTab())},
	}
	baseRows, err := f.base.WorkspaceTabIndex().ListOwnedByWorker(t.Context(), store.ListOwnedTabsByWorkerParams{UserID: f.owner, WorkerID: f.workerID})
	require.NoError(t, err)
	baseCount, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
	require.NoError(t, err)
	var frames atomic.Int32
	_, unsubscribe := f.manager.Subscribe(&crdt.Subscriber{
		UserID: f.owner.String(), Send: func(*crdt.MarshaledEvent) error { frames.Add(1); return nil },
	})
	defer unsubscribe()
	for _, tc := range []struct {
		label  string
		mutate func(*leapmuxv1.OpBatch)
	}{
		{label: "missing guard", mutate: func(batch *leapmuxv1.OpBatch) { batch.TabClosePlans = nil }},
		{label: "partial plan", mutate: func(batch *leapmuxv1.OpBatch) { batch.TabClosePlans[0].Descendants = nil }},
		{label: "forged Workspace", mutate: func(batch *leapmuxv1.OpBatch) { batch.TabClosePlans[0].Root.WorkspaceId = "forged" }},
		{label: "forged Worker", mutate: func(batch *leapmuxv1.OpBatch) { batch.TabClosePlans[0].Descendants[0].WorkerId = "forged" }},
		{label: "forged type", mutate: func(batch *leapmuxv1.OpBatch) {
			batch.TabClosePlans[0].Root.Tab.TabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
		}},
		{label: "overlapping roots", mutate: func(batch *leapmuxv1.OpBatch) {
			batch.TabClosePlans = append(batch.TabClosePlans, &leapmuxv1.TabClosePlan{Root: batch.TabClosePlans[0].Descendants[0]})
		}},
		{label: "detach before close", mutate: func(batch *leapmuxv1.OpBatch) {
			batch.Ops = append([]*leapmuxv1.CrdtOp{publicationSetParent(child.GetTab(), "")}, batch.Ops...)
		}},
		{label: "partial tombstones", mutate: func(batch *leapmuxv1.OpBatch) { batch.Ops = batch.Ops[:1] }},
	} {
		t.Run(tc.label, func(t *testing.T) {
			batch := proto.CloneOf(reviewed)
			batch.BatchId = id.Generate()
			tc.mutate(batch)
			result := f.submit(t, f.session(), batch)
			require.NotNil(t, result.GetRejected(), result)
			assert.True(t, proto.Equal(before, f.manager.Materialized(crdt.SubscriberFilter{})))
			afterCount, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
			require.NoError(t, err)
			assert.Equal(t, baseCount, afterCount)
			afterRows, err := f.base.WorkspaceTabIndex().ListOwnedByWorker(t.Context(), store.ListOwnedTabsByWorkerParams{UserID: f.owner, WorkerID: f.workerID})
			require.NoError(t, err)
			assert.Equal(t, baseRows, afterRows)
			assert.Zero(t, frames.Load())
		})
	}
	for _, grant := range []struct {
		label  string
		scopes authscope.ScopeSet
	}{
		{label: "missing worker read", scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_FILE_READ)},
		{label: "missing file read", scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_WORKER_READ)},
	} {
		t.Run(grant.label, func(t *testing.T) {
			caller := f.session()
			caller.Scopes = grant.scopes
			for _, batch := range []*leapmuxv1.OpBatch{
				{Ops: []*leapmuxv1.CrdtOp{publicationTombstone(child.GetTab())}},
				proto.CloneOf(reviewed),
			} {
				batch.BatchId = id.Generate()
				result := f.submit(t, caller, batch)
				require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, result.GetRejected().GetReason())
			}
			assert.True(t, proto.Equal(before, f.manager.Materialized(crdt.SubscriberFilter{})))
			afterCount, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
			require.NoError(t, err)
			assert.Equal(t, baseCount, afterCount)
			afterRows, err := f.base.WorkspaceTabIndex().ListOwnedByWorker(t.Context(), store.ListOwnedTabsByWorkerParams{UserID: f.owner, WorkerID: f.workerID})
			require.NoError(t, err)
			assert.Equal(t, baseRows, afterRows)
			assert.Zero(t, frames.Load())
		})
	}
	reviewed.BatchId = "exact-guard"
	result := f.submit(t, f.session(), reviewed)
	require.NotNil(t, result.GetCommitted(), result)
	assert.Empty(t, f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs())
}

func TestSubmitOpsOrdinaryRetirementRejectsReviveAndWorkerRebind(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	published := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "ordinary-file"))
	tab := published.GetTab()
	state := f.manager.Materialized(crdt.SubscriberFilter{})
	other := storetest.SeedWorker(t, f.base, f.owner.String())
	for _, workerID := range []string{"", other.ID} {
		result := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: id.Generate(), Ops: []*leapmuxv1.CrdtOp{
			{Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
				Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_WorkerId{WorkerId: workerID},
			}}},
		}})
		require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, result.GetRejected().GetReason())
	}
	revive := &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_ReviveTab{ReviveTab: &leapmuxv1.ReviveTabOp{Tab: tab}}}
	for _, plans := range [][]*leapmuxv1.TabClosePlan{nil, {{Root: publicationCloseTarget(published, state)}}} {
		result := f.submit(t, f.session(), &leapmuxv1.OpBatch{
			BatchId: id.Generate(), TabClosePlans: plans,
			Ops: []*leapmuxv1.CrdtOp{
				publicationTombstone(tab), revive, publicationSetTile(tab, published.GetTileId()),
				{Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
					Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_WorkerId{WorkerId: f.workerID},
				}}},
				{Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
					Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_Position{Position: "a"},
				}}},
			},
		})
		require.NotNil(t, result.GetRejected(), result)
	}
	assert.True(t, proto.Equal(state, f.manager.Materialized(crdt.SubscriberFilter{})))
	result := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: id.Generate(), Ops: []*leapmuxv1.CrdtOp{publicationTombstone(tab)}})
	require.NotNil(t, result.GetCommitted(), result)
	f.manager.TickHousekeeping(t.Context())
	result = f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: id.Generate(), Ops: []*leapmuxv1.CrdtOp{revive}})
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TOMBSTONED_TARGET, result.GetRejected().GetReason())
	assert.NotContains(t, f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), tab.GetTabId())
}

func publicationSetTile(tab *leapmuxv1.TabIdent, tileID string) *leapmuxv1.CrdtOp {
	return &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: &leapmuxv1.SetTabRegisterOp{
		Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_TileId{TileId: tileID},
	}}}
}

func createPublicationWindow(t *testing.T, f *publicationLifecycleFixture, workspaceID, windowID, tileID string) {
	t.Helper()
	ops := []*leapmuxv1.CrdtOp{
		{Body: &leapmuxv1.CrdtOp_SetNodeRegister{SetNodeRegister: &leapmuxv1.SetNodeRegisterOp{
			NodeId: tileID, Field: &leapmuxv1.SetNodeRegisterOp_Kind{Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
		}}},
	}
	for _, set := range []*leapmuxv1.SetFloatingWindowRegisterOp{
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_RootNodeId{RootNodeId: tileID}},
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_WorkspaceId{WorkspaceId: workspaceID}},
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_X{X: 10}},
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_Y{Y: 10}},
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_Width{Width: 100}},
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_Height{Height: 100}},
		{Field: &leapmuxv1.SetFloatingWindowRegisterOp_Opacity{Opacity: 1}},
	} {
		set.WindowId = windowID
		ops = append(ops, &leapmuxv1.CrdtOp{Body: &leapmuxv1.CrdtOp_SetFloatingWindowRegister{SetFloatingWindowRegister: set}})
	}
	result := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: "create-" + windowID, Ops: ops})
	require.NotNil(t, result.GetCommitted(), result)
}

func TestSubmitOpsStructuralCloseRequiresExactNativeAndOrdinaryMembership(t *testing.T) {
	t.Parallel()
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed_%t", mixed), func(t *testing.T) {
			f := newPublicationLifecycleFixture(t)
			ws := f.createPendingWorkspace(t)
			f.failList.Store(false)
			rootRequest := firstLeafPublication(ws, "native-root")
			rootRequest.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
			root := publishFixtureTab(t, f, f.workerToken, rootRequest)
			const windowID, tileID = "transcript-window", "transcript-tile"
			createPublicationWindow(t, f, ws, windowID, tileID)

			plan := &leapmuxv1.StructuralTabClosePlan{Target: &leapmuxv1.StructuralTabClosePlan_FloatingWindowId{FloatingWindowId: windowID}}
			closeWindow := &leapmuxv1.OpBatch{Ops: []*leapmuxv1.CrdtOp{
				{Body: &leapmuxv1.CrdtOp_TombstoneNode{TombstoneNode: &leapmuxv1.TombstoneNodeOp{NodeId: tileID}}},
				{Body: &leapmuxv1.CrdtOp_TombstoneFloatingWindow{TombstoneFloatingWindow: &leapmuxv1.TombstoneFloatingWindowOp{WindowId: windowID}}},
			}, StructuralTabClosePlans: []*leapmuxv1.StructuralTabClosePlan{plan}}
			emptyReview := proto.CloneOf(closeWindow)
			emptyReview.BatchId = "review-before-arrival"

			request := &leapmuxv1.PlaceNativeAgentTabRequest{
				Creation: firstLeafPublication(ws, "native-view").GetCreation(), RootAgentId: root.GetTab().GetTabId(),
				InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
			}
			request.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
			workerCtx := publicationConnectorContext(t.Context(), f.workerToken)
			native, err := f.client.PlaceNativeAgentTab(workerCtx, request)
			require.NoError(t, err)
			require.NotNil(t, native.GetTab())
			require.Equal(t, tileID, native.GetTileId())
			for _, op := range []*leapmuxv1.CrdtOp{
				publicationSetParent(native.GetTab(), root.GetTab().GetTabId()),
				publicationSetParent(root.GetTab(), native.GetTab().GetTabId()),
				publicationSetParent(&leapmuxv1.TabIdent{TabType: root.GetTab().GetTabType(), TabId: "absent"}, ""),
			} {
				refused := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: id.Generate(), Ops: []*leapmuxv1.CrdtOp{op}})
				require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, refused.GetRejected().GetReason())
			}
			badParent := fixtureChildPublication(ws, "child-of-native", native.GetTab().GetTabId())
			rejected, err := f.client.PublishTab(workerCtx, &leapmuxv1.PublishTabRequest{Publication: badParent})
			require.NoError(t, err)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, rejected.GetRejected().GetReason())
			result := f.submit(t, f.session(), emptyReview)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, result.GetRejected().GetReason())
			assert.Contains(t, f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs(), native.GetTab().GetTabId())

			_, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
			plan.PhysicalTabs = append(plan.PhysicalTabs, native.GetTab())
			closeWindow.Ops = append([]*leapmuxv1.CrdtOp{publicationTombstone(native.GetTab())}, closeWindow.Ops...)
			if mixed {
				file := firstLeafPublication(ws, "ordinary-file")
				file.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
				ordinary := publishFixtureTab(t, f, otherToken, file)
				plan.PhysicalTabs = append(plan.PhysicalTabs, ordinary.GetTab())
				closeWindow.TabClosePlans = []*leapmuxv1.TabClosePlan{{
					Root: publicationCloseTarget(ordinary, f.manager.Materialized(crdt.SubscriberFilter{})),
				}}
				closeWindow.Ops = append([]*leapmuxv1.CrdtOp{publicationTombstone(ordinary.GetTab())}, closeWindow.Ops...)
				for i, target := range []string{root.GetTileId(), tileID} {
					move := f.submit(t, f.session(), &leapmuxv1.OpBatch{
						BatchId: id.Generate(), Ops: []*leapmuxv1.CrdtOp{publicationSetTile(ordinary.GetTab(), target)},
					})
					require.NotNil(t, move.GetCommitted(), move)
					if i == 0 {
						stale := proto.CloneOf(closeWindow)
						stale.BatchId = "review-before-move"
						rejected := f.submit(t, f.session(), stale)
						require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED, rejected.GetRejected().GetReason())
						assert.Equal(t, target, f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()[ordinary.GetTab().GetTabId()].GetTileId().GetValue())
					}
				}
			}

			before := f.manager.Materialized(crdt.SubscriberFilter{})
			batchCount, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
			require.NoError(t, err)
			owned, err := f.base.WorkspaceTabIndex().ListOwnedTabsByWorkspace(t.Context(), store.ListOwnedTabsByWorkspaceParams{UserID: f.owner, WorkspaceID: ws})
			require.NoError(t, err)
			receipt, err := f.base.WorkerTabPublications().GetByTabID(t.Context(), f.owner, root.GetTab().GetTabId())
			require.NoError(t, err)
			missingNativeGrant := f.session()
			missingNativeGrant.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ)
			refused := proto.CloneOf(closeWindow)
			refused.BatchId = "missing-native-permission"
			result = f.submit(t, missingNativeGrant, refused)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, result.GetRejected().GetReason())
			foreign := storetest.SeedUser(t, f.base, "narrow-minter-owner")
			minter := storetest.SeedWorker(t, f.base, foreign.ID)
			missingReach := &auth.UserInfo{ID: f.owner, Scopes: authscope.UnscopedGrant(), Credential: auth.DelegationCredential("restricted", minter.ID)}
			refused = proto.CloneOf(closeWindow)
			refused.BatchId = "missing-native-worker"
			result = f.submit(t, missingReach, refused)
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, result.GetRejected().GetReason())
			assert.True(t, proto.Equal(before, f.manager.Materialized(crdt.SubscriberFilter{})))
			afterCount, err := f.base.UserOpBatches().Count(t.Context(), f.owner)
			require.NoError(t, err)
			assert.Equal(t, batchCount, afterCount)
			afterOwned, err := f.base.WorkspaceTabIndex().ListOwnedTabsByWorkspace(t.Context(), store.ListOwnedTabsByWorkspaceParams{UserID: f.owner, WorkspaceID: ws})
			require.NoError(t, err)
			assert.Equal(t, owned, afterOwned)
			afterReceipt, err := f.base.WorkerTabPublications().GetByTabID(t.Context(), f.owner, root.GetTab().GetTabId())
			require.NoError(t, err)
			assert.Equal(t, receipt, afterReceipt)

			closeWindow.BatchId = "exact-structural-close"
			result = f.submit(t, f.session(), closeWindow)
			require.NotNil(t, result.GetCommitted(), result)
			after := f.manager.Materialized(crdt.SubscriberFilter{})
			require.Contains(t, after.GetTabs(), root.GetTab().GetTabId())
			require.NotContains(t, after.GetTabs(), native.GetTab().GetTabId())
			require.NotContains(t, after.GetTabs(), "ordinary-file")
			request.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: root.GetTileId()}
			reopened, err := f.client.PlaceNativeAgentTab(workerCtx, request)
			require.NoError(t, err)
			assert.Equal(t, native.GetTab().GetTabId(), reopened.GetTab().GetTabId())
		})
	}
}

func TestParentPlacementSurvivesReplayProjectionAndStructuralMove(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	left := f.createPendingWorkspace(t)
	f.failList.Store(false)
	created, err := f.workspaces.CreateWorkspace(auth.WithUser(t.Context(), f.session()), &leapmuxv1.CreateWorkspaceRequest{Title: "Other workspace"})
	require.NoError(t, err)
	right := created.GetWorkspaceId()

	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(left, "layout-parent"))
	_, otherWorkerToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	const windowID, tileID = "child-window", "child-tile"
	createPublicationWindow(t, f, left, windowID, tileID)
	childReq := firstLeafPublication(left, "layout-child")
	childReq.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
	child := publishFixtureTab(t, f, otherWorkerToken, childReq)
	before, err := f.base.WorkspaceTabIndex().GetOwned(t.Context(), store.GetOwnedTabParams{UserID: f.owner, TabID: child.GetTab().GetTabId()})
	require.NoError(t, err)
	attached := f.submit(t, f.session(), &leapmuxv1.OpBatch{
		BatchId: "attach-child-in-window", Ops: []*leapmuxv1.CrdtOp{publicationSetParent(child.GetTab(), parent.GetTab().GetTabId())},
	})
	require.NotNil(t, attached.GetCommitted(), attached)
	indexed, err := f.base.WorkspaceTabIndex().GetOwned(t.Context(), store.GetOwnedTabParams{UserID: f.owner, TabID: child.GetTab().GetTabId()})
	require.NoError(t, err)
	expected := *before
	expected.ParentTabID = parent.GetTab().GetTabId()
	require.Equal(t, expected, *indexed)

	assertColdLayout := func() {
		t.Helper()
		cold := crdt.NewManager(f.owner, NewCRDTJournal(f.base), NewCRDTAuthChecker(f.base), nil, time.Now)
		require.NoError(t, cold.Bootstrap(t.Context()))
		live := f.manager.Materialized(crdt.SubscriberFilter{})
		rebuilt := cold.Materialized(crdt.SubscriberFilter{})
		assert.True(t, proto.Equal(live.GetTabs()[child.GetTab().GetTabId()], rebuilt.GetTabs()[child.GetTab().GetTabId()]))
		assert.True(t, proto.Equal(live.GetFloatingWindows()[windowID], rebuilt.GetFloatingWindows()[windowID]))
	}
	assertColdLayout()
	f.manager.TickHousekeeping(t.Context())
	assertColdLayout()

	beforeMove := f.manager.Materialized(crdt.SubscriberFilter{})
	destination := beforeMove.GetWorkspaces()[right].GetRootNodeId()
	move := []*leapmuxv1.CrdtOp{
		publicationSetTile(child.GetTab(), destination),
		{Body: &leapmuxv1.CrdtOp_TombstoneNode{TombstoneNode: &leapmuxv1.TombstoneNodeOp{NodeId: tileID}}},
		{Body: &leapmuxv1.CrdtOp_TombstoneFloatingWindow{TombstoneFloatingWindow: &leapmuxv1.TombstoneFloatingWindowOp{WindowId: windowID}}},
	}
	result := f.submit(t, f.session(), &leapmuxv1.OpBatch{BatchId: "move-without-clear", Ops: move})
	require.NotNil(t, result.GetRejected(), result)
	foreign := storetest.SeedUser(t, f.base, "movement-minter")
	minter := storetest.SeedWorker(t, f.base, foreign.ID)
	bearer := &auth.UserInfo{ID: f.owner, Credential: auth.DelegationCredential("restricted-edge", minter.ID), Scopes: authscope.UnscopedGrant()}
	moveAndClear := &leapmuxv1.OpBatch{
		BatchId: "move-with-clear", Ops: append(move, publicationSetParent(child.GetTab(), "")),
	}
	result = f.submit(t, bearer, moveAndClear)
	require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, result.GetRejected().GetReason())
	assert.True(t, proto.Equal(beforeMove, f.manager.Materialized(crdt.SubscriberFilter{})))
	result = f.submit(t, f.session(), moveAndClear)
	require.NotNil(t, result.GetCommitted(), result)
	moved, err := f.base.WorkspaceTabIndex().GetOwned(t.Context(), store.GetOwnedTabParams{UserID: f.owner, TabID: child.GetTab().GetTabId()})
	require.NoError(t, err)
	expected.WorkspaceID = right
	expected.TileID = destination
	expected.ParentTabID = ""
	assert.Equal(t, expected, *moved)
	assertColdLayout()
}

func TestSubmitOpsConcurrentReparentAdmitsOnlyOneEdge(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	a := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "cycle-a"))
	b := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "cycle-b"))
	var wg sync.WaitGroup
	type submission struct {
		result *leapmuxv1.SubmitOpsResponse
		err    error
	}
	decisions := make(chan submission, 2)
	start := make(chan struct{})
	epoch := f.manager.Materialized(crdt.SubscriberFilter{}).GetCurrentEpoch()
	for _, pair := range [][2]*leapmuxv1.PublishedTab{{a, b}, {b, a}} {
		wg.Go(func() {
			<-start
			outcome, err := f.crdt.SubmitOps(auth.WithUser(t.Context(), f.session()), &leapmuxv1.SubmitOpsRequest{Batches: []*leapmuxv1.OpBatch{{
				BatchId: id.Generate(), Epoch: epoch, Ops: []*leapmuxv1.CrdtOp{publicationSetParent(pair[0].GetTab(), pair[1].GetTab().GetTabId())},
			}}})
			decisions <- submission{outcome, err}
		})
	}
	close(start)
	wg.Wait()
	close(decisions)
	committed := 0
	for outcome := range decisions {
		require.NoError(t, outcome.err)
		require.Len(t, outcome.result.GetResults(), 1)
		batch := outcome.result.GetResults()[0]
		if batch.GetCommitted() == nil {
			require.Equal(t, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID, batch.GetRejected().GetReason())
		} else {
			committed++
		}
	}
	require.Equal(t, 1, committed)
	layout := f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	require.NotEqual(t, layout[a.GetTab().GetTabId()].GetParentTabId().GetValue() == "", layout[b.GetTab().GetTabId()].GetParentTabId().GetValue() == "")
}

func TestSubmitOpsAPICredentialCanDetachChildrenOfLostWorker(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "api-lost-parent"))
	otherWorker, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	child := publishFixtureTab(t, f, otherToken, fixtureChildPublication(ws, "api-surviving-child", parent.GetTab().GetTabId()))

	require.NoError(t, f.base.Workers().MarkDeleted(t.Context(), f.workerID))
	deleted, err := f.base.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	// A non-delegation API bearer token (e.g. `leapmux login`) must be allowed to
	// run lost-Worker stale-tab recovery just like a browser session or solo mode.
	apiUser := &auth.UserInfo{ID: f.owner, Credential: auth.APICredential("cli-api-token"), Scopes: authscope.UnscopedGrant()}
	layoutOnly := &leapmuxv1.OpBatch{BatchId: "api-lost-worker-recovery", Ops: []*leapmuxv1.CrdtOp{
		publicationSetParent(child.GetTab(), ""), publicationTombstone(parent.GetTab()),
	}}
	res := f.submit(t, apiUser, layoutOnly)
	require.NotNil(t, res.GetCommitted(), "expected API credential recovery to commit, got: %v", res)
	after := f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	assert.NotContains(t, after, parent.GetTab().GetTabId())
	assert.Equal(t, "", after[child.GetTab().GetTabId()].GetParentTabId().GetValue())
	_ = otherWorker
}

func TestSubmitOpsLostWorkerRecoveryCanDetachChildOnRetiredWorker(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createPendingWorkspace(t)
	f.failList.Store(false)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "same-retired-parent"))
	child := publishFixtureTab(t, f, f.workerToken, fixtureChildPublication(ws, "same-retired-child", parent.GetTab().GetTabId()))

	require.NoError(t, f.base.Workers().MarkDeleted(t.Context(), f.workerID))
	deleted, err := f.base.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	layoutOnly := &leapmuxv1.OpBatch{BatchId: "same-retired-worker-recovery", Ops: []*leapmuxv1.CrdtOp{
		publicationSetParent(child.GetTab(), ""), publicationTombstone(parent.GetTab()),
	}}
	res := f.submit(t, f.session(), layoutOnly)
	require.NotNil(t, res.GetCommitted(), "expected lost-Worker recovery to detach child on retired Worker, got: %v", res)
	after := f.manager.Materialized(crdt.SubscriberFilter{}).GetTabs()
	assert.NotContains(t, after, parent.GetTab().GetTabId())
	require.Contains(t, after, child.GetTab().GetTabId())
	assert.Equal(t, "", after[child.GetTab().GetTabId()].GetParentTabId().GetValue())
}
