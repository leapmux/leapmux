package cmd

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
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
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/id"
)

// The tests in this file run the close commands against the real layout engine,
// with a native subagent view that is not beside its root agent.

// commit runs cmds through the engine and requires that each one commits.
func (f tabCloseLayoutFixture) commit(t *testing.T, cmds ...*leapmuxv1.LayoutCommand) {
	t.Helper()
	envelopes := make([]*leapmuxv1.LayoutCommandEnvelope, 0, len(cmds))
	for i, cmd := range cmds {
		envelopes = append(envelopes, &leapmuxv1.LayoutCommandEnvelope{
			ClientSeq: uint64(i + 1), IdempotencyKey: id.Generate(), Command: cmd,
		})
	}
	resp, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner: f.owner, PrincipalID: f.owner.String(), ClientID: id.Generate() + ":layout", Commands: envelopes,
	})
	require.NoError(t, err)
	for _, result := range resp.GetResults() {
		require.NotNil(t, result.GetCommitted(), result.GetRejected().GetMessage())
	}
}

func (f tabCloseLayoutFixture) addWorkspace(t *testing.T, rootNodeID string) string {
	t.Helper()
	workspaceID := id.Generate()
	require.NoError(t, f.store.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: f.owner, Title: "other workspace", RootNodeID: rootNodeID,
	}))
	require.NoError(t, f.store.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID: f.owner, NodeID: rootNodeID, WorkspaceID: workspaceID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	return workspaceID
}

// archive puts workspaceID in the archived section and returns the sections
// that the Hub then lists.
func (f tabCloseLayoutFixture) archive(t *testing.T, workspaceID string) *leapmuxv1.ListSectionsResponse {
	t.Helper()
	const archived = leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED
	sectionID := id.Generate()
	require.NoError(t, f.store.WorkspaceSections().Create(t.Context(), store.CreateWorkspaceSectionParams{
		ID: sectionID, UserID: f.owner, Name: "Archived", Position: "z",
		SectionType: archived, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))
	require.NoError(t, f.store.WorkspaceSectionItems().Set(t.Context(), store.SetWorkspaceSectionItemParams{
		UserID: f.owner, WorkspaceID: workspaceID, SectionID: sectionID, Position: "a",
	}))
	return &leapmuxv1.ListSectionsResponse{
		Sections: []*leapmuxv1.Section{{Id: sectionID, SectionType: archived}},
		Items:    []*leapmuxv1.SectionItem{{WorkspaceId: workspaceID, SectionId: sectionID}},
	}
}

// placeNative opens the transcript view of a native subagent of rootID.
func (f tabCloseLayoutFixture) placeNative(t *testing.T, tabID, rootID, workerID, workspaceID, tileID string) {
	t.Helper()
	creation := f.creation(tabID, "")
	creation.Placement.WorkspaceId = workspaceID
	creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tileID}
	published, err := f.engine.PlaceNativeAgentTab(t.Context(), f.owner, workerID, &leapmuxv1.PlaceNativeAgentTabRequest{
		Creation: creation, RootAgentId: rootID,
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
	}, allowTabCloseFixtureReach)
	require.NoError(t, err)
	require.Equal(t, tabID, published.GetTab().GetTabId())
}

// engineHub serves the live state of the fixture's engine and records each
// layout command that the CLI submits.
func (f tabCloseLayoutFixture) engineHub(t *testing.T, workerIDs ...string) (*recordingHub, *[]*leapmuxv1.LayoutCommand) {
	t.Helper()
	snapshotOf := func(workspaceIDs []string) (*leapmuxv1.LayoutStateSnapshot, error) {
		ctx := auth.WithUser(t.Context(), &auth.UserInfo{
			ID: f.owner, Credential: auth.SessionCredential("close-owner-session"), Scopes: authscope.UnscopedGrant(),
		})
		resp, err := f.service.GetLayoutSnapshot(ctx, &leapmuxv1.GetLayoutSnapshotRequest{WorkspaceIds: workspaceIDs})
		return resp.GetSnapshot(), err
	}
	all, err := snapshotOf(nil)
	require.NoError(t, err)
	var submitted []*leapmuxv1.LayoutCommand
	return &recordingHub{
		layout: all, canonicalPlacement: true, workers: workerRows(workerIDs...),
		layoutOf: snapshotOf,
		onExecuteCommand: func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
			submitted = append(submitted, proto.Clone(env.GetCommand()).(*leapmuxv1.LayoutCommand))
			return f.execute(t, auth.SessionCredential("close-owner-session"), env)
		},
	}, &submitted
}

func pushableCloseWorker(rootID string) *childCloseWorker {
	return &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{{Id: rootID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
		inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
			ShouldPrompt: true, WorkingDir: "/repo",
			Target:   leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH,
			GitState: &leapmuxv1.BranchGitState{CanPush: true},
		},
	}
}

// A push cannot be undone, so the command must know every reason for a refusal
// before it pushes. The snapshot of the tab's own workspace does not hold a view
// in another workspace.
func TestTabClosePushChecksEveryRefusalBeforeThePush(t *testing.T) {
	setup := func(t *testing.T) (f tabCloseLayoutFixture, workerID, rootID, viewID, otherWorkspace string) {
		f = newTabCloseLayoutFixture(t)
		workerID = storetest.SeedWorker(t, f.store, f.owner.String()).ID
		rootID, viewID = fullTestID("push-root"), fullTestID("push-view")
		otherWorkspace = f.addWorkspace(t, "other-root")
		f.publish(t, rootID, workerID, "", leapmuxv1.TabType_TAB_TYPE_AGENT)
		f.placeNative(t, viewID, rootID, workerID, otherWorkspace, "other-root")
		return f, workerID, rootID, viewID, otherWorkspace
	}

	t.Run("a pinned view in another workspace stops the push", func(t *testing.T) {
		f, workerID, rootID, viewID, _ := setup(t)
		f.commit(t, cmdSetTabPinned(leapmuxv1.TabType_TAB_TYPE_AGENT, viewID, true))
		hub, submitted := f.engineHub(t, workerID)
		worker := pushableCloseWorker(rootID)
		harness := startHubChannelHarness(t, hub, worker)

		failure := runControl(t, "tab", "close", "id:"+rootID, "--worktree", "push", "--hub", harness.url).requireFailure(t, cli.CodeConflict)

		assert.Contains(t, failure.Message, viewID)
		assert.Empty(t, worker.recordedPushes())
		assert.Empty(t, *submitted)
	})

	t.Run("an unpinned view in an archived workspace does not block the close", func(t *testing.T) {
		f, workerID, rootID, viewID, otherWorkspace := setup(t)
		sections := f.archive(t, otherWorkspace)
		hub, submitted := f.engineHub(t, workerID)
		hub.sections = sections
		worker := pushableCloseWorker(rootID)
		harness := startHubChannelHarness(t, hub, worker)

		data := runControl(t, "tab", "close", "id:"+rootID, "--worktree", "push", "--hub", harness.url).Data(t)

		assert.Equal(t, "confirmed", data["worktree_push"])
		assert.Len(t, worker.recordedPushes(), 1)
		require.Len(t, *submitted, 1)
		assert.Equal(t, []string{rootID}, tabIDsOf((*submitted)[0].GetCloseTabs().GetTabs()), "the Hub refuses to close %s in an archived workspace", viewID)
	})

	t.Run("an archived workspace stops the push", func(t *testing.T) {
		f, workerID, rootID, _, _ := setup(t)
		sections := f.archive(t, f.workspaceID)
		hub, submitted := f.engineHub(t, workerID)
		hub.sections = sections
		worker := pushableCloseWorker(rootID)
		harness := startHubChannelHarness(t, hub, worker)

		failure := runControl(t, "tab", "close", "id:"+rootID, "--worktree", "push", "--hub", harness.url).requireFailure(t, cli.CodeConflict)

		assert.Contains(t, failure.Message, "is archived; unarchive it first")
		assert.Empty(t, worker.recordedPushes())
		assert.Empty(t, *submitted)
	})
}

func tabIDsOf(idents []*leapmuxv1.TabIdent) []string {
	ids := make([]string, 0, len(idents))
	for _, ident := range idents {
		ids = append(ids, ident.GetTabId())
	}
	return ids
}

// The Hub admits only ordinary descendants beside the physical tabs of a closed
// structure. The Worker retires an off-tile native view with its root agent.
func TestStructuralCloseWithAnOffTileNativeView(t *testing.T) {
	const tile, elsewhere = "tile", "elsewhere"
	for _, tc := range []struct {
		name  string
		build func(t *testing.T, f tabCloseLayoutFixture)
		args  []string
		hints []string
	}{
		{
			name: "tile close",
			build: func(t *testing.T, f tabCloseLayoutFixture) {
				f.commit(t, cmdSplitTile(f.rootNodeID, leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, tile, elsewhere, nil))
			},
			args:  []string{"tile", "close", "id:" + tile, "--with-tabs", "close"},
			hints: []string{keepTabsHint},
		},
		{
			name: "tile remove-grid",
			build: func(t *testing.T, f tabCloseLayoutFixture) {
				f.commit(t,
					cmdSplitTile(f.rootNodeID, leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, "grid", elsewhere, nil),
					cmdMakeGrid("grid", 1, 2, []*leapmuxv1.GridCellSeed{
						{NodeId: tile, Position: "0,0"}, {NodeId: "cell-2", Position: "0,1"},
					}, equalRatios(1), equalRatios(2)),
				)
			},
			args:  []string{"tile", "remove-grid", "id:grid", "--with-tabs", "close"},
			hints: []string{keepTabsHint},
		},
		{
			name: "window close",
			build: func(t *testing.T, f tabCloseLayoutFixture) {
				f.commit(t, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
					AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
						WorkspaceId: f.workspaceID, WindowId: "window", RootNodeId: tile,
						X: 0.1, Y: 0.1, Width: 0.5, Height: 0.5, Opacity: 1,
					},
				}})
			},
			args: []string{"window", "close", "window"},
		},
	} {
		setup := func(t *testing.T) (f tabCloseLayoutFixture, workerID, rootID, viewID string) {
			f = newTabCloseLayoutFixture(t)
			workerID = storetest.SeedWorker(t, f.store, f.owner.String()).ID
			tc.build(t, f)
			viewTile := elsewhere
			if tc.name == "window close" {
				viewTile = f.rootNodeID
			}
			rootID, viewID = fullTestID("structure-root"), fullTestID("structure-view")
			creation := f.creation(rootID, "")
			creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: tile}
			published, err := f.engine.PublishTab(t.Context(), f.owner, workerID, &leapmuxv1.TabPublication{
				TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Creation: creation,
				InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			}, allowTabCloseFixtureReach)
			require.NoError(t, err)
			require.NotNil(t, published.GetPublished(), published)
			f.placeNative(t, viewID, rootID, workerID, f.workspaceID, viewTile)
			return f, workerID, rootID, viewID
		}

		t.Run(tc.name+" commits", func(t *testing.T) {
			f, workerID, rootID, viewID := setup(t)
			hub, submitted := f.engineHub(t, workerID)
			worker := pushableCloseWorker(rootID)
			harness := startHubChannelHarness(t, hub, worker)

			data := runControl(t, append(tc.args, "--hub", harness.url)...).Data(t)

			assert.Equal(t, float64(1), data["tabs_closed"])
			assert.Len(t, *submitted, 1)
			assert.Equal(t, []string{rootID}, worker.closed(), "the Worker retires the view with its root")
			tabs := indexLayoutSnapshot(f.snapshot(t)).Tabs
			assert.NotContains(t, tabs, rootID)
			assert.Contains(t, tabs, viewID, "the Worker, not this command, removes the view")
		})

		t.Run(tc.name+" refuses a pinned view", func(t *testing.T) {
			f, workerID, rootID, viewID := setup(t)
			f.commit(t, cmdSetTabPinned(leapmuxv1.TabType_TAB_TYPE_AGENT, viewID, true))
			hub, submitted := f.engineHub(t, workerID)
			worker := pushableCloseWorker(rootID)
			harness := startHubChannelHarness(t, hub, worker)

			failure := runControl(t, append(tc.args, "--hub", harness.url)...).requireFailure(t, cli.CodeConflict)

			assert.Contains(t, failure.Message, viewID)
			assert.Equal(t, tc.hints, failure.Hints)
			assert.Empty(t, *submitted)
			assert.Empty(t, worker.closed())
		})
	}
}

// The layout knows only the root agent of a native view, not its parent view. The
// Worker reports the views below a closed view, and a pin on one of them must
// refuse the close as well.
func TestNativeViewCloseRefusesAPinnedDescendantThatTheWorkerReports(t *testing.T) {
	for _, tc := range []struct {
		name   string
		closed []string
		pinned []string
	}{
		{name: "one closed view", closed: []string{"parent"}, pinned: []string{"child"}},
		{name: "several closed views", closed: []string{"parent", "sibling"}, pinned: []string{"child"}},
		{name: "several pinned descendants", closed: []string{"parent"}, pinned: []string{"child", "grandchild"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			ids := map[string]string{
				"root": fullTestID("view-root"), "parent": fullTestID("view-parent"), "sibling": fullTestID("view-sibling"),
				"child": fullTestID("view-child"), "grandchild": fullTestID("view-grandchild"),
			}
			f.publish(t, ids["root"], workerID, "", leapmuxv1.TabType_TAB_TYPE_AGENT)
			for _, name := range []string{"parent", "sibling", "child", "grandchild"} {
				f.placeNative(t, ids[name], ids["root"], workerID, f.workspaceID, f.rootNodeID)
			}
			var pinnedIDs []string
			for _, name := range tc.pinned {
				f.commit(t, cmdSetTabPinned(leapmuxv1.TabType_TAB_TYPE_AGENT, ids[name], true))
				pinnedIDs = append(pinnedIDs, ids[name])
			}
			slices.Sort(pinnedIDs)
			hub, submitted := f.engineHub(t, workerID)
			worker := &childCloseWorker{agents: []*leapmuxv1.AgentInfo{
				{Id: ids["root"]},
				{Id: ids["parent"], ParentAgentId: ids["root"]}, {Id: ids["sibling"], ParentAgentId: ids["root"]},
				{Id: ids["child"], ParentAgentId: ids["parent"]}, {Id: ids["grandchild"], ParentAgentId: ids["child"]},
			}}
			harness := startHubChannelHarness(t, hub, worker)
			args := []string{"tab", "close"}
			for _, name := range tc.closed {
				args = append(args, "id:"+ids[name])
			}

			failure := runControl(t, append(args, "--hub", harness.url)...).requireFailure(t, cli.CodeConflict)

			want := fmt.Sprintf(`cannot close pinned tab %s; unpin it first with "leapmux tab unpin %s"`, pinnedIDs[0], pinnedIDs[0])
			if len(pinnedIDs) > 1 {
				want = fmt.Sprintf(`cannot close %d pinned tabs (%s); unpin them first with "leapmux tab unpin <tab>"`, len(pinnedIDs), strings.Join(pinnedIDs, ", "))
			}
			assert.Equal(t, want, failure.Message)
			assert.Empty(t, *submitted)
			assert.Empty(t, worker.closed())
		})
	}
}

// The end of `leapmux shell` closes its tab on the user's behalf. A pin on that
// tab asks to keep it, so it is no failure.
func TestShellCloseRespectsPins(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pinnedChild bool
	}{
		{name: "the shell tab is pinned"},
		{name: "a child of the shell tab is pinned", pinnedChild: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			workerID := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			shell, child := fullTestID("shell-tab"), fullTestID("shell-child")
			f.publish(t, shell, workerID, "", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
			f.publish(t, child, workerID, shell, leapmuxv1.TabType_TAB_TYPE_TERMINAL)
			pinned := shell
			if tc.pinnedChild {
				pinned = child
			}
			f.commit(t, cmdSetTabPinned(leapmuxv1.TabType_TAB_TYPE_TERMINAL, pinned, true))
			hub, submitted := f.engineHub(t, workerID)
			startSpawnIPC(t, hub, &childCloseWorker{})
			peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
			require.NoError(t, err)

			var errOut bytes.Buffer
			workerCalled := false
			closeShellTabBestEffort(peer, f.workspaceID, shell, func(_ context.Context, method string, _, _ proto.Message) error {
				workerCalled = workerCalled || method == leapmuxv1connect.WorkerTabServiceCloseTabProcedure
				return nil
			}, &errOut)

			assert.Empty(t, *submitted)
			assert.False(t, workerCalled)
			if tc.pinnedChild {
				assert.Contains(t, errOut.String(), child)
				assert.Contains(t, errOut.String(), "leapmux tab unpin")
			} else {
				assert.Empty(t, errOut.String())
			}
		})
	}
}
