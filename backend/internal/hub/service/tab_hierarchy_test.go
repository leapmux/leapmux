package service

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func firstLeafAgentPublication(workspaceID, tabID string) *leapmuxv1.TabPublication {
	req := firstLeafPublication(workspaceID, tabID)
	req.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	return req
}

func cmdSetParent(ws string, tab *leapmuxv1.TabIdent, parentID string) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SetTabParent{
			SetTabParent: &leapmuxv1.SetTabParentCommand{ExpectedParent: &leapmuxv1.ExpectedTabParent{WorkspaceId: ws},
				Tab:         tab,
				ParentTabId: parentID,
			},
		},
	}
}

func createPublicationWindow(t *testing.T, f *publicationLifecycleFixture, workspaceID, windowID, tileID string) {
	t.Helper()
	res := f.exec(t, f.session(), "create-"+windowID, &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
			AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
				WindowId:    windowID,
				WorkspaceId: workspaceID,
				RootNodeId:  tileID,
				X:           10,
				Y:           10,
				Width:       100,
				Height:      100,
				Opacity:     1,
			},
		},
	})
	require.NotNil(t, res.GetCommitted(), res)
}

func TestCloseTileInverseSplitCollapseAndIdempotency(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	response, err := f.call(t.Context(), firstLeafPublication(ws, "reviewed-file"))
	require.NoError(t, err)
	tab := response.GetPublished()
	require.NotNil(t, tab)
	root := tab.GetTileId()

	const selected, sibling = "selected-leaf", "sibling-leaf"
	split := f.exec(t, f.session(), "split-reviewed-root", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SplitTile{
			SplitTile: &leapmuxv1.SplitTileCommand{
				TileId:    root,
				Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
				ChildAId:  selected,
				ChildBId:  sibling,
				Ratios:    []float64{0.5, 0.5},
			},
		},
	})
	require.NotNil(t, split.GetCommitted(), split)

	survivorRequest := firstLeafPublication(ws, "surviving-file")
	survivorRequest.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: sibling}
	survivor := publishFixtureTab(t, f, f.workerToken, survivorRequest)

	snap := f.snapshot(t)
	closeCmd := &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTile{
			CloseTile: &leapmuxv1.CloseTileCommand{
				TileId:                      selected,
				TabGuards:                   []*leapmuxv1.TabCloseGuard{publicationCloseGuard(tab, snap)},
				ExpectedPhysicalTabs:        []*leapmuxv1.TabIdent{tab.GetTab()},
				EnforceExpectedPhysicalTabs: true,
			},
		},
	}

	// Forged expected_physical_tabs must reject without mutating state.
	forged := proto.CloneOf(closeCmd)
	forged.GetCloseTile().ExpectedPhysicalTabs = nil
	res := f.exec(t, f.session(), "forged-physical-tabs", forged)
	require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, res.GetRejected().GetReason())
	assertSameLayoutState(t, snap, f.snapshot(t))

	// Valid close collapses split back to root leaf and moves survivor onto root.
	result := f.exec(t, f.session(), "reviewed-file-close", closeCmd)
	require.NotNil(t, result.GetCommitted(), result)
	after := f.snapshot(t)
	afterNodes := snapNodes(after)
	afterTabs := snapTabs(after)
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, afterNodes[root].GetKind())
	assert.NotContains(t, afterNodes, selected)
	assert.NotContains(t, afterNodes, sibling)
	assert.NotContains(t, afterTabs, tab.GetTab().GetTabId())
	assert.Equal(t, root, afterTabs[survivor.GetTab().GetTabId()].GetTileId())

	// Exact idempotency replay returns committed; mutated payload under same key returns IDEMPOTENCY_CONFLICT.
	retry := f.exec(t, f.session(), "reviewed-file-close", closeCmd)
	assert.True(t, proto.Equal(result, retry))

	mutated := proto.CloneOf(closeCmd)
	mutated.GetCloseTile().TabGuards[0].ExpectedParentTabId = "forged-parent"
	conflict := f.exec(t, f.session(), "reviewed-file-close", mutated)
	require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_IDEMPOTENCY_CONFLICT, conflict.GetRejected().GetReason())
}

func TestStructuralCloseConvertsRegisteredRootToEmptyLeaf(t *testing.T) {
	t.Parallel()
	for _, floating := range []bool{false, true} {
		t.Run(fmt.Sprintf("floating_%t", floating), func(t *testing.T) {
			f := newPublicationLifecycleFixture(t)
			ws := f.createWorkspace(t)
			tab := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "grid-file"))
			root := tab.GetTileId()
			const windowID = "converted-window"
			if floating {
				root = "converted-window-root"
				createPublicationWindow(t, f, ws, windowID, root)
				moved := f.exec(t, f.session(), "move-to-window", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_MoveTab{
						MoveTab: &leapmuxv1.MoveTabCommand{Tab: tab.GetTab(), TargetTileId: root, SourceWorkspaceId: ws, TargetWorkspaceId: ws, SourceTileId: tab.GetTileId()},
					},
				})
				require.NotNil(t, moved.GetCommitted(), moved)
			}
			const cell = "grid-cell"
			grid := f.exec(t, f.session(), "make-reviewed-grid", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MakeGrid{
					MakeGrid: &leapmuxv1.MakeGridCommand{
						TileId:    root,
						Rows:      1,
						Cols:      1,
						Cells:     []*leapmuxv1.GridCellSeed{{NodeId: cell, Position: "0,0"}},
						RowRatios: []float64{1},
						ColRatios: []float64{1},
					},
				},
			})
			require.NotNil(t, grid.GetCommitted(), grid)

			before := f.snapshot(t)
			closeGrid := &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTile{
					CloseTile: &leapmuxv1.CloseTileCommand{
						TileId:                      root,
						Recursive:                   true,
						TabGuards:                   []*leapmuxv1.TabCloseGuard{publicationCloseGuard(tab, before)},
						ExpectedPhysicalTabs:        []*leapmuxv1.TabIdent{tab.GetTab()},
						EnforceExpectedPhysicalTabs: true,
					},
				},
			}
			stale := proto.CloneOf(closeGrid)
			stale.GetCloseTile().ExpectedPhysicalTabs = nil
			rejected := f.exec(t, f.session(), "stale-grid-close", stale)
			require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, rejected.GetRejected().GetReason())

			result := f.exec(t, f.session(), "close-reviewed-grid", closeGrid)
			require.NotNil(t, result.GetCommitted(), result)
			after := f.snapshot(t)
			afterNodes := snapNodes(after)
			assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, afterNodes[root].GetKind())
			assert.NotContains(t, afterNodes, cell)
			assert.NotContains(t, snapTabs(after), tab.GetTab().GetTabId())
			if floating {
				assert.Equal(t, root, snapWindows(after)[windowID].GetRootNodeId())
			} else {
				assert.Equal(t, root, snapWorkspaces(after)[ws].GetRootNodeId())
			}
		})
	}
}

func TestExecuteLayoutCommandsOwnerSessionCanDetachChildrenOfLostWorker(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	parentRequest := firstLeafAgentPublication(ws, "lost-parent")
	parent := publishFixtureTab(t, f, f.workerToken, parentRequest)
	leaf := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "lost-leaf"))
	otherWorker, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	childReq := fixtureChildPublication(ws, "surviving-child", parent.GetTab().GetTabId())
	childReq.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	child := publishFixtureTab(t, f, otherToken, childReq)
	grandchild := publishFixtureTab(t, f, otherToken, fixtureChildPublication(ws, "surviving-grandchild", child.GetTab().GetTabId()))

	recoveryCmd := &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{
				Tabs: []*leapmuxv1.TabIdent{parent.GetTab(), leaf.GetTab()},
				Reparents: []*leapmuxv1.SetTabParentCommand{
					{Tab: child.GetTab(), ParentTabId: ""},
				},
			},
		},
	}

	pre := f.snapshot(t)
	require.NoError(t, f.base.Workers().MarkDeleted(t.Context(), f.workerID))
	deleted, err := f.base.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	// Delegation bearer cannot use retired-Worker recovery.
	bearer := &auth.UserInfo{ID: f.owner, Credential: auth.DelegationCredential("active-worker-token", otherWorker.ID), Scopes: authscope.UnscopedGrant()}
	denied := f.exec(t, bearer, "delegation-lost-worker", recoveryCmd)
	require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, denied.GetRejected().GetReason())

	// Mixed live + retired close is rejected.
	mixed := proto.CloneOf(recoveryCmd)
	mixed.GetCloseTabs().Tabs = append(mixed.GetCloseTabs().Tabs, grandchild.GetTab())
	denied = f.exec(t, f.session(), "mixed-worker-close", mixed)
	require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, denied.GetRejected().GetReason())
	assertSameLayoutState(t, pre, f.snapshot(t))

	// Detaching an unrelated grandchild (not a direct child of a closed tab) is rejected.
	stale := proto.CloneOf(recoveryCmd)
	stale.GetCloseTabs().Reparents = append(stale.GetCloseTabs().Reparents, &leapmuxv1.SetTabParentCommand{
		Tab: grandchild.GetTab(), ParentTabId: "",
	})
	denied = f.exec(t, f.session(), "stale-detach-recovery", stale)
	require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, denied.GetRejected().GetReason())
	assertSameLayoutState(t, pre, f.snapshot(t))

	// The receipt of the tab went away with its Worker. Another Worker still cannot
	// take the ID of the live tab.
	takeover, err := f.client.PublishTab(publicationConnectorContext(t.Context(), otherToken), &leapmuxv1.PublishTabRequest{Publication: parentRequest})
	require.NoError(t, err)
	require.NotNil(t, takeover.GetRejected())
	assertSameLayoutState(t, pre, f.snapshot(t))

	// Owner session recovery commits cleanly.
	closed := f.exec(t, f.session(), "lost-parent-recovery", recoveryCmd)
	require.NotNil(t, closed.GetCommitted(), closed)
	afterTabs := snapTabs(f.snapshot(t))
	assert.NotContains(t, afterTabs, parent.GetTab().GetTabId())
	assert.NotContains(t, afterTabs, leaf.GetTab().GetTabId())
	assert.Equal(t, "", afterTabs[child.GetTab().GetTabId()].GetParentTabId())
	assert.Equal(t, child.GetTab().GetTabId(), afterTabs[grandchild.GetTab().GetTabId()].GetParentTabId())

	for _, expected := range []*leapmuxv1.PublishedTab{child, grandchild} {
		row, err := f.base.Layout().GetTab(t.Context(), f.owner, expected.GetTab().GetTabId())
		require.NoError(t, err)
		assert.Equal(t, otherWorker.ID, row.WorkerID)
		assert.Equal(t, afterTabs[expected.GetTab().GetTabId()].GetParentTabId(), row.ParentTabID)
	}
}

func TestChildPublicationAndSetTabParentApplyEndpointReach(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "parent"))
	otherWorker, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	foreign := storetest.SeedUser(t, f.base, "foreign-minter-owner")
	foreignWorker, foreignToken := hubtestutil.CreateTestWorker(t, f.base, foreign.ID)
	foreignWorkspace, err := f.workspaces.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(foreign.ID)}),
		&leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	foreignParent := publishFixtureTab(t, f, foreignToken, firstLeafAgentPublication(foreignWorkspace.GetWorkspace().GetId(), "foreign-parent"))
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
				require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, published.GetRejected().GetReason(), published)
			}

			child := publishFixtureTab(t, f, otherToken, firstLeafPublication(ws, id.Generate()))
			caller := f.session()
			if scenario.minter != "" {
				caller.Credential = auth.DelegationCredential(id.Generate(), scenario.minter)
			}
			result := f.exec(t, caller, id.Generate(), cmdSetParent(ws, child.GetTab(), parent.GetTab().GetTabId()))
			row, err := f.base.Layout().GetTab(t.Context(), f.owner, child.GetTab().GetTabId())
			require.NoError(t, err)
			if scenario.allow {
				require.NotNil(t, result.GetCommitted(), result)
				require.Equal(t, parent.GetTab().GetTabId(), row.ParentTabID)
			} else {
				require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, result.GetRejected().GetReason(), result)
				require.Empty(t, row.ParentTabID)
			}
		})
	}

	for _, parentID := range []string{"unknown-parent", foreignParent.GetTab().GetTabId()} {
		request := fixtureChildPublication(ws, id.Generate(), parentID)
		denied, err := f.client.PublishTab(ownCtx, &leapmuxv1.PublishTabRequest{Publication: request})
		require.NoError(t, err)
		require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, denied.GetRejected().GetReason())
		assert.NotContains(t, snapTabs(f.snapshot(t)), request.GetCreation().GetTabId())
	}

	request := fixtureChildPublication(ws, "immutable-child", parent.GetTab().GetTabId())
	first := publishFixtureTab(t, f, otherToken, request)
	request.Creation.Placement.ParentTabId = ""
	_, err = f.client.PublishTab(ownCtx, &leapmuxv1.PublishTabRequest{Publication: request})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.ErrorContains(t, err, "the tab ID belongs to a different creation")
	assert.Equal(t, first.GetParentTabId(), snapTabs(f.snapshot(t))[first.GetTab().GetTabId()].GetParentTabId())
}

func TestExecuteLayoutCommandsRefusesInvalidCloseGuardsAndScopes(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "guard-parent"))
	child := publishFixtureTab(t, f, f.workerToken, fixtureChildPublication(ws, "guard-child", parent.GetTab().GetTabId()))
	before := f.snapshot(t)

	reviewed := &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{
				Tabs: []*leapmuxv1.TabIdent{parent.GetTab(), child.GetTab()},
				Guards: []*leapmuxv1.TabCloseGuard{
					publicationCloseGuard(parent, before),
					publicationCloseGuard(child, before),
				},
			},
		},
	}

	for _, tc := range []struct {
		label  string
		mutate func(*leapmuxv1.LayoutCommand)
	}{
		{label: "forged Workspace", mutate: func(c *leapmuxv1.LayoutCommand) { c.GetCloseTabs().Guards[0].ExpectedWorkspaceId = "forged" }},
		{label: "forged Worker", mutate: func(c *leapmuxv1.LayoutCommand) { c.GetCloseTabs().Guards[1].ExpectedWorkerId = "forged" }},
		{label: "forged parent_rev", mutate: func(c *leapmuxv1.LayoutCommand) { c.GetCloseTabs().Guards[1].ExpectedParentRev = 999 }},
		{label: "forged type", mutate: func(c *leapmuxv1.LayoutCommand) {
			c.GetCloseTabs().Guards[0].Tab.TabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
		}},
		{label: "partial tabs closing parent without child", mutate: func(c *leapmuxv1.LayoutCommand) {
			c.GetCloseTabs().Tabs = c.GetCloseTabs().Tabs[:1]
			c.GetCloseTabs().Guards = c.GetCloseTabs().Guards[:1]
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			cmd := proto.CloneOf(reviewed)
			tc.mutate(cmd)
			result := f.exec(t, f.session(), id.Generate(), cmd)
			require.NotNil(t, result.GetRejected(), result)
			assertSameLayoutState(t, before, f.snapshot(t))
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
			for _, cmd := range []*leapmuxv1.LayoutCommand{
				{Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{child.GetTab()}}}},
				proto.CloneOf(reviewed),
			} {
				result := f.exec(t, caller, id.Generate(), cmd)
				require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, result.GetRejected().GetReason())
			}
			assertSameLayoutState(t, before, f.snapshot(t))
		})
	}

	result := f.exec(t, f.session(), "exact-guard", reviewed)
	require.NotNil(t, result.GetCommitted(), result)
	assert.Empty(t, f.snapshot(t).GetTabs())
}

func TestExecuteLayoutCommandsStructuralCloseRequiresExactNativeAndOrdinaryMembership(t *testing.T) {
	t.Parallel()
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed_%t", mixed), func(t *testing.T) {
			f := newPublicationLifecycleFixture(t)
			ws := f.createWorkspace(t)
			rootRequest := firstLeafAgentPublication(ws, "native-root")
			root := publishFixtureTab(t, f, f.workerToken, rootRequest)
			const windowID, tileID = "transcript-window", "transcript-tile"
			createPublicationWindow(t, f, ws, windowID, tileID)

			closeWindow := &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{
					CloseFloatingWindow: &leapmuxv1.CloseFloatingWindowCommand{
						WindowId: windowID,
						Mode: &leapmuxv1.CloseFloatingWindowCommand_CloseTabs{
							CloseTabs: &leapmuxv1.CloseFloatingWindowTabs{
								EnforceExpectedPhysicalTabs: true,
							},
						},
					},
				},
			}
			emptyReview := proto.CloneOf(closeWindow)

			request := &leapmuxv1.PlaceNativeAgentTabRequest{
				Creation:            firstLeafPublication(ws, "native-view").GetCreation(),
				RootAgentId:         root.GetTab().GetTabId(),
				InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
			}
			request.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
			workerCtx := publicationConnectorContext(t.Context(), f.workerToken)
			native, err := f.client.PlaceNativeAgentTab(workerCtx, request)
			require.NoError(t, err)
			require.NotNil(t, native.GetTab())
			require.Equal(t, tileID, native.GetTileId())

			for _, cmd := range []*leapmuxv1.LayoutCommand{
				cmdSetParent(ws, native.GetTab(), root.GetTab().GetTabId()),
				cmdSetParent(ws, root.GetTab(), native.GetTab().GetTabId()),
				cmdSetParent(ws, &leapmuxv1.TabIdent{TabType: root.GetTab().GetTabType(), TabId: "absent"}, ""),
			} {
				refused := f.exec(t, f.session(), id.Generate(), cmd)
				require.NotNil(t, refused.GetRejected())
			}

			badParent := fixtureChildPublication(ws, "child-of-native", native.GetTab().GetTabId())
			rejected, err := f.client.PublishTab(workerCtx, &leapmuxv1.PublishTabRequest{Publication: badParent})
			require.NoError(t, err)
			require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, rejected.GetRejected().GetReason())

			result := f.exec(t, f.session(), "review-before-arrival", emptyReview)
			require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, result.GetRejected().GetReason())
			assert.Contains(t, snapTabs(f.snapshot(t)), native.GetTab().GetTabId())

			_, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
			closeTabs := closeWindow.GetCloseFloatingWindow().GetCloseTabs()
			closeTabs.ExpectedPhysicalTabs = append(closeTabs.ExpectedPhysicalTabs, native.GetTab())
			if mixed {
				file := firstLeafPublication(ws, "ordinary-file")
				file.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
				ordinary := publishFixtureTab(t, f, otherToken, file)
				closeTabs.ExpectedPhysicalTabs = append(closeTabs.ExpectedPhysicalTabs, ordinary.GetTab())
				closeTabs.TabGuards = []*leapmuxv1.TabCloseGuard{
					publicationCloseGuard(ordinary, f.snapshot(t)),
				}
				for i, target := range []string{root.GetTileId(), tileID} {
					move := f.exec(t, f.session(), id.Generate(), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_MoveTab{
							MoveTab: &leapmuxv1.MoveTabCommand{Tab: ordinary.GetTab(), TargetTileId: target, SourceWorkspaceId: ws, TargetWorkspaceId: ws, SourceTileId: snapTabs(f.snapshot(t))[ordinary.GetTab().GetTabId()].GetTileId()},
						},
					})
					require.NotNil(t, move.GetCommitted(), move)
					if i == 0 {
						rejected := f.exec(t, f.session(), "review-before-move", proto.CloneOf(closeWindow))
						require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, rejected.GetRejected().GetReason())
						assert.Equal(t, target, snapTabs(f.snapshot(t))[ordinary.GetTab().GetTabId()].GetTileId())
					}
				}
			}

			before := f.snapshot(t)
			missingNativeGrant := f.session()
			missingNativeGrant.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ)
			result = f.exec(t, missingNativeGrant, "missing-native-permission", proto.CloneOf(closeWindow))
			require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, result.GetRejected().GetReason())

			foreign := storetest.SeedUser(t, f.base, "narrow-minter-owner")
			minter := storetest.SeedWorker(t, f.base, foreign.ID)
			missingReach := &auth.UserInfo{ID: f.owner, Scopes: authscope.UnscopedGrant(), Credential: auth.DelegationCredential("restricted", minter.ID)}
			result = f.exec(t, missingReach, "missing-native-worker", proto.CloneOf(closeWindow))
			require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, result.GetRejected().GetReason())
			assertSameLayoutState(t, before, f.snapshot(t))

			result = f.exec(t, f.session(), "exact-structural-close", closeWindow)
			require.NotNil(t, result.GetCommitted(), result)
			afterTabs := snapTabs(f.snapshot(t))
			require.Contains(t, afterTabs, root.GetTab().GetTabId())
			require.NotContains(t, afterTabs, native.GetTab().GetTabId())
			require.NotContains(t, afterTabs, "ordinary-file")

			request.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: root.GetTileId()}
			reopened, err := f.client.PlaceNativeAgentTab(workerCtx, request)
			require.NoError(t, err)
			assert.Equal(t, native.GetTab().GetTabId(), reopened.GetTab().GetTabId())
		})
	}
}

func TestParentPlacementSurvivesCrossWorkspaceStructuralMove(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	left := f.createWorkspace(t)
	right := f.createWorkspace(t)

	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(left, "layout-parent"))
	_, otherWorkerToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	const windowID, tileID = "child-window", "child-tile"
	createPublicationWindow(t, f, left, windowID, tileID)
	childReq := firstLeafPublication(left, "layout-child")
	childReq.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
	child := publishFixtureTab(t, f, otherWorkerToken, childReq)

	attached := f.exec(t, f.session(), "attach-child-in-window", cmdSetParent(left, child.GetTab(), parent.GetTab().GetTabId()))
	require.NotNil(t, attached.GetCommitted(), attached)
	row, err := f.base.Layout().GetTab(t.Context(), f.owner, child.GetTab().GetTabId())
	require.NoError(t, err)
	assert.Equal(t, parent.GetTab().GetTabId(), row.ParentTabID)
	assert.Equal(t, uint64(1), row.ParentRev)

	destination := snapWorkspaces(f.snapshot(t))[right].GetRootNodeId()
	// Moving cross-workspace without clear_separated_parents rejects; with clear_separated_parents commits and clears parent.
	rejected := f.exec(t, f.session(), "move-without-clear", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_MoveTab{
			MoveTab: &leapmuxv1.MoveTabCommand{
				Tab:          child.GetTab(),
				TargetTileId: destination, SourceTileId: tileID, SourceWorkspaceId: left, TargetWorkspaceId: right,
			},
		},
	})
	require.NotNil(t, rejected.GetRejected())

	moved := f.exec(t, f.session(), "move-to-right", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_MoveTab{
			MoveTab: &leapmuxv1.MoveTabCommand{
				Tab:          child.GetTab(),
				TargetTileId: destination, SourceTileId: tileID, SourceWorkspaceId: left, TargetWorkspaceId: right,
				ClearSeparatedParents: true,
			},
		},
	})
	require.NotNil(t, moved.GetCommitted(), moved)
	afterRow, err := f.base.Layout().GetTab(t.Context(), f.owner, child.GetTab().GetTabId())
	require.NoError(t, err)
	assert.Equal(t, right, afterRow.WorkspaceID)
	assert.Equal(t, destination, afterRow.TileID)
	assert.Empty(t, afterRow.ParentTabID)
}

func TestExecuteLayoutCommandsConcurrentReparentAdmitsOnlyOneEdge(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	a := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "cycle-a"))
	b := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "cycle-b"))
	var wg sync.WaitGroup
	type submission struct {
		result *leapmuxv1.ExecuteLayoutCommandsResponse
		err    error
	}
	decisions := make(chan submission, 2)
	start := make(chan struct{})
	for _, pair := range [][2]*leapmuxv1.PublishedTab{{a, b}, {b, a}} {
		wg.Go(func() {
			<-start
			outcome, err := f.layoutSvc.ExecuteLayoutCommands(auth.WithUser(t.Context(), f.session()), &leapmuxv1.ExecuteLayoutCommandsRequest{
				ClientId: "test-client:layout",
				Commands: []*leapmuxv1.LayoutCommandEnvelope{{
					IdempotencyKey: id.Generate(),
					Command:        cmdSetParent(ws, pair[0].GetTab(), pair[1].GetTab().GetTabId()),
				}},
			})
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
		res := outcome.result.GetResults()[0]
		if res.GetCommitted() == nil {
			require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, res.GetRejected().GetReason())
		} else {
			committed++
		}
	}
	require.Equal(t, 1, committed)
	tabs := snapTabs(f.snapshot(t))
	require.NotEqual(t, tabs[a.GetTab().GetTabId()].GetParentTabId() == "", tabs[b.GetTab().GetTabId()].GetParentTabId() == "")
}

func TestExecuteLayoutCommandsAPICredentialCanDetachChildrenOfLostWorker(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "api-lost-parent"))
	_, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	child := publishFixtureTab(t, f, otherToken, fixtureChildPublication(ws, "api-surviving-child", parent.GetTab().GetTabId()))

	require.NoError(t, f.base.Workers().MarkDeleted(t.Context(), f.workerID))
	deleted, err := f.base.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	apiUser := &auth.UserInfo{ID: f.owner, Credential: auth.APICredential("cli-api-token"), Scopes: authscope.UnscopedGrant()}
	res := f.exec(t, apiUser, "api-lost-worker-recovery", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{
				Tabs:      []*leapmuxv1.TabIdent{parent.GetTab()},
				Reparents: []*leapmuxv1.SetTabParentCommand{{Tab: child.GetTab(), ParentTabId: ""}},
			},
		},
	})
	require.NotNil(t, res.GetCommitted(), "expected API credential recovery to commit, got: %v", res)
	after := snapTabs(f.snapshot(t))
	assert.NotContains(t, after, parent.GetTab().GetTabId())
	assert.Equal(t, "", after[child.GetTab().GetTabId()].GetParentTabId())
}

func TestExecuteLayoutCommandsLostWorkerRecoveryCanDetachChildOnRetiredWorker(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	parent := publishFixtureTab(t, f, f.workerToken, firstLeafAgentPublication(ws, "same-retired-parent"))
	child := publishFixtureTab(t, f, f.workerToken, fixtureChildPublication(ws, "same-retired-child", parent.GetTab().GetTabId()))

	require.NoError(t, f.base.Workers().MarkDeleted(t.Context(), f.workerID))
	deleted, err := f.base.Cleanup().HardDeleteWorkersBefore(t.Context(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	res := f.exec(t, f.session(), "same-retired-worker-recovery", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{
				Tabs:      []*leapmuxv1.TabIdent{parent.GetTab()},
				Reparents: []*leapmuxv1.SetTabParentCommand{{Tab: child.GetTab(), ParentTabId: ""}},
			},
		},
	})
	require.NotNil(t, res.GetCommitted(), "expected lost-Worker recovery to detach child on retired Worker, got: %v", res)
	after := snapTabs(f.snapshot(t))
	assert.NotContains(t, after, parent.GetTab().GetTabId())
	require.Contains(t, after, child.GetTab().GetTabId())
	assert.Equal(t, "", after[child.GetTab().GetTabId()].GetParentTabId())
}

func assertSameLayoutState(t *testing.T, want, got *leapmuxv1.LayoutStateSnapshot) {
	t.Helper()
	w := proto.CloneOf(want)
	g := proto.CloneOf(got)
	w.Rev = 0
	g.Rev = 0
	assert.True(t, proto.Equal(w, g), "layout state mutated unexpectedly:\nwant: %v\ngot:  %v", w, g)
}
