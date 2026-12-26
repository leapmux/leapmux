package cmd

import (
	"context"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

type treeErrorHub struct {
	*recordingHub
	listSectionsErr error
}

func (h *treeErrorHub) CallInner(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error) {
	if procedure == leapmuxv1connect.SectionServiceListSectionsProcedure && h.listSectionsErr != nil {
		return nil, h.listSectionsErr
	}
	return h.recordingHub.CallInner(ctx, userID, procedure, payload)
}

func TestAssembleTreeTabs_ThreeLevelSubagentChainsAndFlatTypes(t *testing.T) {
	agRoot := fullTestID("ag-root")
	agUnopenedMid := fullTestID("ag-mid")
	agUnopenedLeaf := fullTestID("ag-leaf")
	agOpenedGrandchild := fullTestID("ag-grand")
	agOpenedChild := fullTestID("ag-child")
	agCrossWSGrandchild := fullTestID("ag-cross")

	tabs := []*leapmuxv1.WorkspaceTab{
		{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agRoot, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL},
		{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agOpenedChild, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED},
		{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agOpenedGrandchild, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
		{WorkspaceId: "ws-2", TileId: "tile-2", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agCrossWSGrandchild, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
	}
	wdata := workerTabData{
		details: map[string]tabDetail{
			agRoot: {
				Title: "Root", State: "working",
				Agent: &leapmuxv1.AgentInfo{Id: agRoot, Title: "Root", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
			},
			agOpenedChild: {
				Title: "Opened Child", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agOpenedChild, Title: "Opened Child", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
			},
			agUnopenedMid: {
				Title: "Unopened Mid", State: "working",
				Agent: &leapmuxv1.AgentInfo{Id: agUnopenedMid, Title: "Unopened Mid", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
			},
			agUnopenedLeaf: {
				Title: "Unopened Leaf", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agUnopenedLeaf, Title: "Unopened Leaf", ParentAgentId: agUnopenedMid, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
			},
			agOpenedGrandchild: {
				Title: "Opened Grandchild", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agOpenedGrandchild, Title: "Opened Grandchild", ParentAgentId: agUnopenedMid, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
			},
			agCrossWSGrandchild: {
				Title: "Cross Workspace", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agCrossWSGrandchild, Title: "Cross Workspace", ParentAgentId: agUnopenedMid, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
			},
		},
		workerNames: map[string]string{"w-1": "devbox"},
		agentWorker: map[string]string{
			agRoot:              "w-1",
			agOpenedChild:       "w-1",
			agUnopenedMid:       "w-1",
			agUnopenedLeaf:      "w-1",
			agOpenedGrandchild:  "w-1",
			agCrossWSGrandchild: "w-1",
		},
	}

	got := assembleTreeTabs(tabs, wdata, agOpenedGrandchild, false)

	// In ws-1/tile-1, only agRoot is top-level; opened child and opened
	// grandchild under the unopened middle subagent both nest underneath it.
	tile1Tabs := got.tabsByTile[treeTileKey{wsID: "ws-1", tileID: "tile-1"}]
	require.Len(t, tile1Tabs, 1)
	root := tile1Tabs[0]
	assert.Equal(t, agRoot, root.ID)
	assert.Equal(t, "agent", root.Type)
	require.Len(t, root.Children, 2)

	var midNode *treeTab
	for i := range root.Children {
		if root.Children[i].ID == agUnopenedMid {
			midNode = &root.Children[i]
		}
	}
	require.NotNil(t, midNode, "unopened middle subagent must nest under root")
	assert.Equal(t, "ws-1", midNode.WorkspaceID)
	assert.Equal(t, "subagent", midNode.Type)
	require.Len(t, midNode.Children, 2, "both unopened leaf and opened grandchild must nest under unopened middle")

	childByID := map[string]treeTab{}
	for _, c := range midNode.Children {
		childByID[c.ID] = c
	}
	assert.Equal(t, "ws-1", childByID[agUnopenedLeaf].WorkspaceID, "3rd-level unopened subagent must inherit workspace transitively")
	assert.Equal(t, "subagent", childByID[agUnopenedLeaf].Type)
	assert.Equal(t, "ws-1", childByID[agOpenedGrandchild].WorkspaceID)
	assert.Equal(t, "subagent", childByID[agOpenedGrandchild].Type)
	assert.True(t, childByID[agOpenedGrandchild].Here)

	// Cross-workspace grandchild stays top-level in ws-2 as an ordinary agent.
	tile2Tabs := got.tabsByTile[treeTileKey{wsID: "ws-2", tileID: "tile-2"}]
	require.Len(t, tile2Tabs, 1)
	assert.Equal(t, agCrossWSGrandchild, tile2Tabs[0].ID)
	assert.Equal(t, "agent", tile2Tabs[0].Type)

	// Flat rows must also label opened subagents as "subagent" and carry
	// transitively inherited workspace IDs on unopened descendants.
	flatByID := map[string]treeTab{}
	for _, row := range got.flatRows {
		flatByID[row.ID] = row
	}
	assert.Equal(t, "agent", flatByID[agRoot].Type)
	assert.Equal(t, "normal", flatByID[agRoot].AttentionMode)
	assert.Equal(t, "subagent", flatByID[agOpenedChild].Type)
	assert.Equal(t, "muted", flatByID[agOpenedChild].AttentionMode)
	assert.Equal(t, "subagent", flatByID[agOpenedGrandchild].Type)
	assert.Equal(t, "normal", flatByID[agOpenedGrandchild].AttentionMode)
	assert.Equal(t, "subagent", flatByID[agUnopenedMid].Type)
	assert.Equal(t, "normal", flatByID[agUnopenedMid].AttentionMode)
	assert.Equal(t, "ws-1", flatByID[agUnopenedMid].WorkspaceID)
	assert.Equal(t, "subagent", flatByID[agUnopenedLeaf].Type)
	assert.Equal(t, "ws-1", flatByID[agUnopenedLeaf].WorkspaceID)
	assert.Equal(t, "agent", flatByID[agCrossWSGrandchild].Type)
}

func TestTreeCommand_ListSectionsErrorsAndPermissionTolerance(t *testing.T) {
	wsID := fullTestID("ws-sec")

	t.Run("propagates non-permission errors", func(t *testing.T) {
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: wsID, Title: "Main"}},
		}
		startSpawnIPC(t, hub, &phase2bWorkerDispatcher{}, func(r *controlipc.Router) {
			r.Hub = &treeErrorHub{
				recordingHub:    hub,
				listSectionsErr: connect.NewError(connect.CodeUnavailable, "sections store down"),
			}
		})

		f := runControl(t, "tree").requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, f.Message, "sections store down")
	})

	t.Run("tolerates PermissionDenied from a narrow delegation bearer", func(t *testing.T) {
		// recordingHub returns CodePermissionDenied for ListSections when sections is nil.
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: wsID, Title: "Main"}},
			tabs:       []*leapmuxv1.WorkspaceTab{},
		}
		startSpawnIPC(t, hub, &phase2bWorkerDispatcher{})

		data := runControl(t, "tree").Data(t)
		sections, ok := data["sections"].([]any)
		require.True(t, ok)
		require.Len(t, sections, 1)
	})
}

func TestTreeCommand_FlatSkipsGetLayoutSnapshotAndLabelsSubagents(t *testing.T) {
	wsID := fullTestID("ws-flat")
	agParent := fullTestID("ag-p1")
	agChild := fullTestID("ag-c1")
	agUnopened := fullTestID("ag-u1")
	agGrand := fullTestID("ag-g1")

	state := newStateBuilder().
		workspace(wsID, "tile-1").
		leafNode("tile-1", "", "n").
		st
	hub := &recordingHub{
		workspaces: []*leapmuxv1.Workspace{{Id: wsID, Title: "Flat WS"}},
		sections:   &leapmuxv1.ListSectionsResponse{},
		tabs: []*leapmuxv1.WorkspaceTab{
			{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agParent, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agChild, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
		},
		layout: state,
	}
	worker := &phase2bWorkerDispatcher{
		workerName: "devbox",
		agents: []*leapmuxv1.AgentInfo{
			{Id: agParent, Title: "Lead", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			{Id: agChild, Title: "Opened Sub", ParentAgentId: agParent, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: agUnopened, Title: "Unopened Sub", ParentAgentId: agParent, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: agGrand, Title: "Unopened Grand", ParentAgentId: agUnopened, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, hub, worker)

	data := runControl(t, "tree", "--flat").Data(t)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure, "--flat must skip layout snapshot bootstrap")

	rawTabs, ok := data["tabs"].([]any)
	require.True(t, ok)
	byID := map[string]map[string]any{}
	for _, item := range rawTabs {
		row := item.(map[string]any)
		byID[row["id"].(string)] = row
	}
	assert.Equal(t, "agent", byID[agParent]["type"])
	assert.Equal(t, "subagent", byID[agChild]["type"], "opened subagent must be labeled subagent in --flat")
	assert.Equal(t, wsID, byID[agGrand]["workspace_id"], "unopened grandchild must inherit workspace_id in --flat")
}

func TestTreeCommand_WorkspaceFilterListsWorkspacesOnce(t *testing.T) {
	wsOne := fullTestID("ws-one")
	wsTwo := fullTestID("ws-two")
	hub := &recordingHub{
		workspaces: []*leapmuxv1.Workspace{
			{Id: wsOne, Title: "Alpha"},
			{Id: wsTwo, Title: "Beta"},
		},
		sections: &leapmuxv1.ListSectionsResponse{},
		tabs:     []*leapmuxv1.WorkspaceTab{},
	}
	startSpawnIPC(t, hub, &phase2bWorkerDispatcher{})

	data := runControl(t, "tree", "--workspace", "title:Beta", "--flat").Data(t)
	require.Contains(t, data, "tabs")

	listCount := 0
	for _, proc := range hub.called() {
		if proc == leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure {
			listCount++
		}
	}
	assert.Equal(t, 1, listCount, "--workspace must resolve against the already-fetched workspace list")
}

func TestCollectFloatingTiles_WalksNestedSubtreeOnce(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "main-root").
		leafNode("main-root", "", "n").
		splitNode("fw-split", "", "n").
		leafNode("fw-leaf-a", "fw-split", "b").
		leafNode("fw-leaf-b", "fw-split", "n").
		floatingWindow("fw-1", "ws-1", "fw-split", 0, 0, 640, 420, 1).
		floatingWindow("fw-empty", "ws-1", "", 0, 0, 640, 420, 1).
		indexed()

	got := collectFloatingTiles(state)
	var keys []string
	for k := range got {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	assert.Equal(t, []string{"fw-leaf-a", "fw-leaf-b", "fw-split"}, keys)
}

func TestTreeCommand_HidesFinishedUnopenedSubagentsByDefaultAndShowsTaskStatuses(t *testing.T) {
	wsID := fullTestID("ws-sub")
	agRoot := fullTestID("ag-root")
	agRunning := fullTestID("ag-run")
	agPaused := fullTestID("ag-pause")
	agOpenedDone := fullTestID("ag-open")
	agDoneSucceeded := fullTestID("ag-ok")
	agDoneFailed := fullTestID("ag-fail")
	agDoneStopped := fullTestID("ag-stop")
	agDoneInterrupted := fullTestID("ag-int")
	agDoneUnknown := fullTestID("ag-unk")
	agMidDone := fullTestID("ag-mid")
	agGrandRunning := fullTestID("ag-grun")
	agDeepDoneParent := fullTestID("ag-dp")
	agDeepDoneChild := fullTestID("ag-dc")

	state := newStateBuilder().
		workspace(wsID, "tile-1").
		leafNode("tile-1", "", "n").
		st
	hub := &recordingHub{
		workspaces: []*leapmuxv1.Workspace{{Id: wsID, Title: "Main"}},
		sections:   &leapmuxv1.ListSectionsResponse{},
		tabs: []*leapmuxv1.WorkspaceTab{
			{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agRoot, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agOpenedDone, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
		},
		layout: state,
	}
	worker := &phase2bWorkerDispatcher{
		workerName: "devbox",
		agents: []*leapmuxv1.AgentInfo{
			{Id: agRoot, Title: "Lead", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			{Id: agRunning, Title: "Active Sub", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_RUNNING},
			{Id: agPaused, Title: "Paused Sub", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_PAUSED},
			{Id: agOpenedDone, Title: "Opened Done", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_FAILED},
			{Id: agDoneSucceeded, Title: "Hidden Succeeded", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
			{Id: agDoneFailed, Title: "Hidden Failed", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_FAILED},
			{Id: agDoneStopped, Title: "Hidden Stopped", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_STOPPED},
			{Id: agDoneInterrupted, Title: "Hidden Interrupted", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_INTERRUPTED},
			{Id: agDoneUnknown, Title: "Hidden Unknown", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_ENDED_WITH_UNKNOWN_OUTCOME},
			// Finished unopened intermediate with an active grandchild must stay visible.
			{Id: agMidDone, Title: "Mid Finished", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
			{Id: agGrandRunning, Title: "Grand Active", ParentAgentId: agMidDone, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_RUNNING},
			// Finished unopened 2-level subtree with no visible descendant must be hidden (counted as 2).
			{Id: agDeepDoneParent, Title: "Deep Done Parent", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
			{Id: agDeepDoneChild, Title: "Deep Done Child", ParentAgentId: agDeepDoneParent, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
		},
	}
	startSpawnIPC(t, hub, worker)

	// Default tree hides the 7 finished unopened subagents without visible descendants.
	textOut := runControlText(t, "tree")
	require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
	assert.Contains(t, textOut.Stdout, `"Active Sub"`)
	assert.Contains(t, textOut.Stdout, `paused  "Paused Sub"`)
	assert.Contains(t, textOut.Stdout, `failed  "Opened Done"`)
	assert.Contains(t, textOut.Stdout, `succeeded  "Mid Finished"`)
	assert.Contains(t, textOut.Stdout, `"Grand Active"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Succeeded"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Failed"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Stopped"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Interrupted"`)
	assert.NotContains(t, textOut.Stdout, `"Hidden Unknown"`)
	assert.NotContains(t, textOut.Stdout, `"Deep Done Parent"`)
	assert.NotContains(t, textOut.Stdout, `"Deep Done Child"`)
	assert.Contains(t, textOut.Stdout, "Hidden (7 finished subagents; pass --all to show)")

	// JSON exposes hidden_subagents and omits hidden nodes.
	jsonOut := runControl(t, "tree").Data(t)
	assert.EqualValues(t, 7, jsonOut["hidden_subagents"])

	// Quiet mode omits hidden subagents by default and includes them with --all.
	qDefault := runControlText(t, "tree", "-q")
	require.Equal(t, cli.ExitOK, qDefault.Code, qDefault.Stderr)
	assert.Contains(t, qDefault.Stdout, agRunning)
	assert.Contains(t, qDefault.Stdout, agPaused)
	assert.Contains(t, qDefault.Stdout, agOpenedDone)
	assert.Contains(t, qDefault.Stdout, agMidDone)
	assert.Contains(t, qDefault.Stdout, agGrandRunning)
	assert.NotContains(t, qDefault.Stdout, agDoneSucceeded)
	assert.NotContains(t, qDefault.Stdout, agDeepDoneChild)

	qAll := runControlText(t, "tree", "--all", "-q")
	require.Equal(t, cli.ExitOK, qAll.Code, qAll.Stderr)
	assert.Contains(t, qAll.Stdout, agDoneSucceeded)
	assert.Contains(t, qAll.Stdout, agDeepDoneChild)

	// --flat hides finished unopened subagents by default and includes them with --all.
	flatDefault := runControl(t, "tree", "--flat").Data(t)["tabs"].([]any)
	flatDefaultIDs := map[string]string{}
	for _, item := range flatDefault {
		m := item.(map[string]any)
		flatDefaultIDs[m["id"].(string)] = m["state"].(string)
	}
	assert.Equal(t, "working", flatDefaultIDs[agRunning])
	assert.Equal(t, "paused", flatDefaultIDs[agPaused])
	assert.Equal(t, "failed", flatDefaultIDs[agOpenedDone])
	assert.Equal(t, "succeeded", flatDefaultIDs[agMidDone])
	assert.NotContains(t, flatDefaultIDs, agDoneSucceeded)
	assert.NotContains(t, flatDefaultIDs, agDeepDoneParent)

	flatAll := runControl(t, "tree", "--flat", "--all").Data(t)["tabs"].([]any)
	flatAllIDs := map[string]string{}
	for _, item := range flatAll {
		m := item.(map[string]any)
		flatAllIDs[m["id"].(string)] = m["state"].(string)
	}
	assert.Equal(t, "succeeded", flatAllIDs[agDoneSucceeded])
	assert.Equal(t, "failed", flatAllIDs[agDoneFailed])
	assert.Equal(t, "stopped", flatAllIDs[agDoneStopped])
	assert.Equal(t, "interrupted", flatAllIDs[agDoneInterrupted])
	assert.Equal(t, "ended_with_unknown_outcome", flatAllIDs[agDoneUnknown])

	// --all shows all finished subagents with their task statuses and no hidden footer.
	allText := runControlText(t, "tree", "--all")
	require.Equal(t, cli.ExitOK, allText.Code, allText.Stderr)
	assert.Contains(t, allText.Stdout, `succeeded  "Hidden Succeeded"`)
	assert.Contains(t, allText.Stdout, `failed  "Hidden Failed"`)
	assert.Contains(t, allText.Stdout, `stopped  "Hidden Stopped"`)
	assert.Contains(t, allText.Stdout, `interrupted  "Hidden Interrupted"`)
	assert.Contains(t, allText.Stdout, `ended_with_unknown_outcome  "Hidden Unknown"`)
	assert.Contains(t, allText.Stdout, `"Deep Done Child"`)
	assert.NotContains(t, allText.Stdout, "Hidden (")

	allJSON := runControl(t, "tree", "--all").Data(t)
	assert.NotContains(t, allJSON, "hidden_subagents")
}

func TestAssembleTreeTabs_KeepsSelfTabWhenFinishedUnopened(t *testing.T) {
	agRoot := fullTestID("ag-root")
	agSelfDone := fullTestID("ag-self")
	agOtherDone := fullTestID("ag-other")
	agCrossWS := fullTestID("ag-cross")
	agCrossParentDone := fullTestID("ag-cp")

	tabs := []*leapmuxv1.WorkspaceTab{
		{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agRoot, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
		{WorkspaceId: "ws-2", TileId: "tile-2", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agCrossWS, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
	}
	wdata := workerTabData{
		details: map[string]tabDetail{
			agRoot: {
				Title: "Root", State: "working",
				Agent: &leapmuxv1.AgentInfo{Id: agRoot, Title: "Root", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			},
			agSelfDone: {
				Title: "Self Done", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agSelfDone, Title: "Self Done", ParentAgentId: agRoot, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
			},
			agOtherDone: {
				Title: "Other Done", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agOtherDone, Title: "Other Done", ParentAgentId: agRoot, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
			},
			// Finished unopened parent whose only opened child lives in ws-2 (cross-workspace):
			// the child is NOT nested under it in ws-1, so this finished parent stays hidden.
			agCrossParentDone: {
				Title: "Cross Parent Done", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agCrossParentDone, Title: "Cross Parent Done", ParentAgentId: agRoot, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_STOPPED},
			},
			agCrossWS: {
				Title: "Cross WS Child", State: "idle",
				Agent: &leapmuxv1.AgentInfo{Id: agCrossWS, Title: "Cross WS Child", ParentAgentId: agCrossParentDone, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, BackgroundTaskStatus: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
			},
		},
		workerNames: map[string]string{"w-1": "devbox"},
		agentWorker: map[string]string{
			agRoot:            "w-1",
			agSelfDone:        "w-1",
			agOtherDone:       "w-1",
			agCrossParentDone: "w-1",
			agCrossWS:         "w-1",
		},
	}

	got := assembleTreeTabs(tabs, wdata, agSelfDone, false)
	root := got.tabsByTile[treeTileKey{wsID: "ws-1", tileID: "tile-1"}][0]
	require.Len(t, root.Children, 1, "only selfTab should stay visible under root")
	assert.Equal(t, agSelfDone, root.Children[0].ID)
	assert.True(t, root.Children[0].Here)
	assert.Equal(t, "succeeded", root.Children[0].State)
	assert.Equal(t, 2, got.hiddenSubagents, "both agOtherDone and agCrossParentDone must be counted as hidden")

	// Cross-workspace opened child remains visible as a top-level tab in ws-2.
	ws2Tabs := got.tabsByTile[treeTileKey{wsID: "ws-2", tileID: "tile-2"}]
	require.Len(t, ws2Tabs, 1)
	assert.Equal(t, agCrossWS, ws2Tabs[0].ID)
	assert.Equal(t, "succeeded", ws2Tabs[0].State)
}

func TestWorkspaceTreeSummarySeparatesChildTabsFromNativeSubagents(t *testing.T) {
	parent := treeTab{
		ID: "parent", Type: "agent", Children: []treeTab{
			{ID: "file", Type: "file", ParentTabID: "parent"},
			{ID: "terminal", Type: "terminal", ParentTabID: "parent"},
			{ID: "native", Type: "subagent"},
		},
	}
	line := formatTreeTabLine(parent)
	assert.Contains(t, line, "(2 child tabs)")
	assert.Contains(t, line, "(1 subagent)")
}

func TestFilterTreeAttention_PrunesEmptyAndKeepsBlockedChildAncestor(t *testing.T) {
	sections := []treeSection{
		{
			Name: "In progress",
			Workspaces: []treeWorkspace{
				{
					ID: "ws-active", Title: "Active",
					Tiles: []treeTile{
						{
							ID: "tile-1",
							Tabs: []treeTab{
								{
									ID: "root-working", Type: "agent", State: "working",
									Children: []treeTab{
										{ID: "child-waiting", Type: "subagent", State: "waiting_for_user"},
										{ID: "child-idle", Type: "agent", State: "idle"},
									},
								},
								{ID: "idle-agent", Type: "agent", State: "idle"},
								{ID: "exited-term", Type: "terminal", State: "exited"},
							},
						},
						{
							ID: "tile-quiet",
							Tabs: []treeTab{
								{ID: "quiet-term", Type: "terminal", State: "ready"},
							},
						},
					},
				},
				{
					ID: "ws-quiet", Title: "Quiet",
					Tiles: []treeTile{{ID: "tile-q", Tabs: []treeTab{{ID: "q-1", Type: "agent", State: "idle"}}}},
				},
			},
		},
		{
			Name: "Quiet section",
			Workspaces: []treeWorkspace{
				{ID: "ws-empty", Title: "Empty", Tiles: []treeTile{{ID: "tile-e", Tabs: []treeTab{{ID: "e-1", Type: "agent", State: "working"}}}}},
			},
		},
	}
	details := map[string]tabDetail{
		"root-working":  {State: "working", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING}},
		"child-waiting": {State: "waiting_for_user", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1}},
		"child-idle":    {State: "idle", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
		"idle-agent":    {State: "idle", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
		"exited-term":   {State: "exited", Terminal: &leapmuxv1.TerminalInfo{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED}},
		"quiet-term":    {State: "ready", Terminal: &leapmuxv1.TerminalInfo{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY}},
		"q-1":           {State: "idle", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
		"e-1":           {State: "working", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING}},
	}
	pending := map[string][]string{
		"child-waiting": {"req-1"},
	}

	got := filterTreeAttention(sections, details, pending, nil)
	require.Len(t, got, 1, "sections with no attention tabs must be pruned")
	require.Len(t, got[0].Workspaces, 1, "workspaces with no attention tabs must be pruned")
	assert.Equal(t, "ws-active", got[0].Workspaces[0].ID)
	require.Len(t, got[0].Workspaces[0].Tiles, 1, "tiles with no attention tabs must be pruned")
	tabs := got[0].Workspaces[0].Tiles[0].Tabs
	require.Len(t, tabs, 2)
	assert.Equal(t, "root-working", tabs[0].ID, "ancestor of blocked child must be retained for context")
	assert.Empty(t, tabs[0].AttentionReason)
	require.Len(t, tabs[0].Children, 1)
	assert.Equal(t, "child-waiting", tabs[0].Children[0].ID)
	assert.Equal(t, "request", tabs[0].Children[0].AttentionReason)
	assert.Equal(t, "exited-term", tabs[1].ID)
	assert.Equal(t, "exited", tabs[1].AttentionReason)
}

func TestFilterTreeAttention_PersistedAttentionAndAckedSuppression(t *testing.T) {
	t.Parallel()
	sections := []treeSection{
		{
			Name: "Workspaces",
			Workspaces: []treeWorkspace{
				{
					ID: "ws-1", Title: "Main",
					Tiles: []treeTile{
						{
							ID: "tile-1",
							Tabs: []treeTab{
								{
									ID: "root", Type: "agent", State: "working",
									Children: []treeTab{
										{ID: "child-done", Type: "subagent", State: "idle"},
									},
								},
								{ID: "acked-exit", Type: "terminal", State: "exited"},
								{ID: "acked-req", Type: "agent", State: "waiting_for_user"},
							},
						},
						{
							ID: "tile-acked-only",
							Tabs: []treeTab{
								{ID: "acked-fail", Type: "agent", State: "startup_failed"},
							},
						},
					},
				},
			},
		},
	}
	details := map[string]tabDetail{
		"root":       {State: "working", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING}},
		"child-done": {State: "idle", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
		"acked-exit": {State: "exited", Terminal: &leapmuxv1.TerminalInfo{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED}},
		"acked-req":  {State: "waiting_for_user", Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER}},
		"acked-fail": {State: "startup_failed", Agent: &leapmuxv1.AgentInfo{Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED}},
	}
	attention := map[string]*leapmuxv1.TabAttentionState{
		"child-done": {AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
		"acked-exit": {AttentionSeq: 4, AckSeq: 4, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT},
		"acked-req":  {AttentionSeq: 1, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
		"acked-fail": {AttentionSeq: 3, AckSeq: 3, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR},
	}

	got := filterTreeAttention(sections, details, nil, attention)
	require.Len(t, got, 1)
	require.Len(t, got[0].Workspaces, 1)
	require.Len(t, got[0].Workspaces[0].Tiles, 1, "tile holding only an acked startup-failed tab must be pruned")
	tabs := got[0].Workspaces[0].Tiles[0].Tabs
	require.Len(t, tabs, 2, "acked exited terminal must be pruned while ancestor and live waiting agent remain")
	assert.Equal(t, "root", tabs[0].ID)
	assert.Empty(t, tabs[0].AttentionReason)
	require.Len(t, tabs[0].Children, 1)
	assert.Equal(t, "child-done", tabs[0].Children[0].ID)
	assert.Equal(t, "completed", tabs[0].Children[0].AttentionReason)
	assert.Equal(t, "acked-req", tabs[1].ID)
	assert.Equal(t, "request", tabs[1].AttentionReason)
}

type treeAttentionTestWorker struct {
	workerName       string
	agents           []*leapmuxv1.AgentInfo
	terminals        []*leapmuxv1.TerminalInfo
	controlRequests  map[string][]*leapmuxv1.AgentControlRequest
	attentionItems   []*leapmuxv1.TabAttentionState
	listAttentionErr codes.Code

	mu              sync.Mutex
	attentionReqIDs [][]string
}

func (w *treeAttentionTestWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		writeProtoResponse(rw, &leapmuxv1.GetWorkerSystemInfoResponse{Name: w.workerName})
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{Agents: w.agents})
	case leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure:
		var in leapmuxv1.ListControlRequestsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListControlRequestsResponse{Requests: w.controlRequests[in.GetAgentId()]})
	case leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListTerminalsResponse{Terminals: w.terminals})
	case leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure:
		writeProtoResponse(rw, &leapmuxv1.InspectTerminalProcessesResponse{})
	case leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure:
		var in leapmuxv1.ListTabAttentionRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		w.attentionReqIDs = append(w.attentionReqIDs, append([]string(nil), in.GetTabIds()...))
		w.mu.Unlock()
		if w.listAttentionErr != codes.OK {
			_ = rw.SendError(int32(w.listAttentionErr), "list tab attention unavailable")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListTabAttentionResponse{Items: w.attentionItems})
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func TestTreeCommand_AttentionUsesListTabAttentionAndDegradesBestEffort(t *testing.T) {
	t.Run("persisted attention, acked suppression, and empty TabIds for descendants", func(t *testing.T) {
		wsID := fullTestID("ws-att")
		agRoot := fullTestID("ag-root")
		agSubDone := fullTestID("ag-sub-done")
		agWaiting := fullTestID("ag-wait")
		agDelegatedReq := fullTestID("ag-del-req")
		agDelegatedErr := fullTestID("ag-del-err")
		agMutedReq := fullTestID("ag-mut-req")
		agMutedErr := fullTestID("ag-mut-err")
		tmActivity := fullTestID("tm-act")
		tmAckedExit := fullTestID("tm-ack")

		state := newStateBuilder().
			workspace(wsID, "tile-1").
			leafNode("tile-1", "", "n").
			st
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: wsID, Title: "Attention WS"}},
			sections:   &leapmuxv1.ListSectionsResponse{},
			tabs: []*leapmuxv1.WorkspaceTab{
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmActivity, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmAckedExit, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agRoot, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", ParentTabId: agRoot, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, Tab: &leapmuxv1.TabIdent{TabId: agDelegatedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", ParentTabId: agRoot, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, Tab: &leapmuxv1.TabIdent{TabId: agDelegatedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agWaiting, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, Tab: &leapmuxv1.TabIdent{TabId: agMutedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, Tab: &leapmuxv1.TabIdent{TabId: agMutedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			},
			layout: state,
		}
		worker := &treeAttentionTestWorker{
			workerName: "devbox",
			agents: []*leapmuxv1.AgentInfo{
				{Id: agRoot, Title: "Root", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
				// Unopened active/paused subagent (not finished) carrying persisted COMPLETED attention.
				{Id: agSubDone, Title: "Child Done", ParentAgentId: agRoot, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: agWaiting, Title: "Needs Input", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER},
				{Id: agDelegatedReq, Title: "Delegated Req", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1},
				{Id: agDelegatedErr, Title: "Delegated Err", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: agMutedReq, Title: "Muted Req", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1},
				{Id: agMutedErr, Title: "Muted Err", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			},
			terminals: []*leapmuxv1.TerminalInfo{
				{TerminalId: tmActivity, Title: "Active Term", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY},
				{TerminalId: tmAckedExit, Title: "Acked Exit", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
			},
			controlRequests: map[string][]*leapmuxv1.AgentControlRequest{
				agDelegatedReq: {{RequestId: "r-del", ClaimToken: "claim-del12345"}},
				agMutedReq:     {{RequestId: "r-mut", ClaimToken: "claim-mut12345"}},
			},
			attentionItems: []*leapmuxv1.TabAttentionState{
				{Tab: &leapmuxv1.TabIdent{TabId: agSubDone, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
				{Tab: &leapmuxv1.TabIdent{TabId: agWaiting, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 1, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
				{Tab: &leapmuxv1.TabIdent{TabId: agDelegatedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 1, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT},
				{Tab: &leapmuxv1.TabIdent{TabId: agDelegatedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 2, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR},
				{Tab: &leapmuxv1.TabIdent{TabId: agMutedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 1, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT},
				{Tab: &leapmuxv1.TabIdent{TabId: agMutedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 2, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR},
				{Tab: &leapmuxv1.TabIdent{TabId: tmActivity, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, AttentionSeq: 2, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY},
				{Tab: &leapmuxv1.TabIdent{TabId: tmAckedExit, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, AttentionSeq: 4, AckSeq: 4, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT},
			},
		}
		startSpawnIPC(t, hub, worker)

		// Hierarchy mode keeps ancestor agRoot for agSubDone and delegated children,
		// retains tmActivity, agWaiting, and muted tabs, and suppresses tmAckedExit.
		hier := runControl(t, "tree", "--attention").Data(t)
		sections := hier["sections"].([]any)
		require.Len(t, sections, 1)
		ws := sections[0].(map[string]any)["workspaces"].([]any)[0].(map[string]any)
		tile := ws["tiles"].([]any)[0].(map[string]any)
		tileTabs := tile["tabs"].([]any)
		require.Len(t, tileTabs, 5, "acked exited terminal must be omitted while delegated and muted tabs remain visible")

		byID := map[string]map[string]any{}
		for _, raw := range tileTabs {
			row := raw.(map[string]any)
			byID[row["id"].(string)] = row
		}
		assert.NotContains(t, byID, tmAckedExit)
		assert.Equal(t, "activity", byID[tmActivity]["attention_reason"])
		assert.Equal(t, "normal", byID[tmActivity]["attention_mode"])
		assert.Equal(t, "request", byID[agWaiting]["attention_reason"])
		assert.Equal(t, "normal", byID[agWaiting]["attention_mode"])
		assert.Equal(t, "request", byID[agMutedReq]["attention_reason"])
		assert.Equal(t, "muted", byID[agMutedReq]["attention_mode"])
		assert.Equal(t, []any{cli.ShortID("claim-mut12345")}, byID[agMutedReq]["pending_requests"])
		assert.Equal(t, "error", byID[agMutedErr]["attention_reason"])
		assert.Equal(t, "muted", byID[agMutedErr]["attention_mode"])
		require.Contains(t, byID, agRoot)
		children := byID[agRoot]["children"].([]any)
		require.Len(t, children, 3)
		childByID := map[string]map[string]any{}
		for _, raw := range children {
			c := raw.(map[string]any)
			childByID[c["id"].(string)] = c
		}
		assert.Equal(t, "completed", childByID[agSubDone]["attention_reason"])
		assert.Equal(t, "normal", childByID[agSubDone]["attention_mode"])
		assert.Equal(t, "request", childByID[agDelegatedReq]["attention_reason"])
		assert.Equal(t, "delegated", childByID[agDelegatedReq]["attention_mode"])
		assert.Equal(t, []any{cli.ShortID("claim-del12345")}, childByID[agDelegatedReq]["pending_requests"])
		assert.Equal(t, "error", childByID[agDelegatedErr]["attention_reason"])
		assert.Equal(t, "delegated", childByID[agDelegatedErr]["attention_mode"])

		// Flat mode returns only the attention tabs sorted by priority tier.
		flat := runControl(t, "tree", "--attention", "--flat").Data(t)["tabs"].([]any)
		var flatOrder [][3]string
		for _, raw := range flat {
			row := raw.(map[string]any)
			flatOrder = append(flatOrder, [3]string{row["id"].(string), row["attention_reason"].(string), row["attention_mode"].(string)})
		}
		assert.Equal(t, [][3]string{
			{agDelegatedReq, "request", "delegated"},
			{agWaiting, "request", "normal"},
			{agMutedReq, "request", "muted"},
			{agDelegatedErr, "error", "delegated"},
			{agMutedErr, "error", "muted"},
			{agSubDone, "completed", "normal"},
			{tmActivity, "activity", "normal"},
		}, flatOrder)

		worker.mu.Lock()
		require.Len(t, worker.attentionReqIDs, 2)
		for _, ids := range worker.attentionReqIDs {
			assert.Empty(t, ids, "tree includes descendants so ListTabAttention must query with empty TabIds")
		}
		worker.mu.Unlock()
	})

	t.Run("best-effort degradation when ListTabAttention fails", func(t *testing.T) {
		wsID := fullTestID("ws-att-deg")
		agWaiting := fullTestID("ag-wait-deg")
		agIdle := fullTestID("ag-idle-deg")
		tmExited := fullTestID("tm-exit-deg")

		state := newStateBuilder().
			workspace(wsID, "tile-1").
			leafNode("tile-1", "", "n").
			st
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: wsID, Title: "Degraded WS"}},
			sections:   &leapmuxv1.ListSectionsResponse{},
			tabs: []*leapmuxv1.WorkspaceTab{
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmExited, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agIdle, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: wsID, TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agWaiting, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			},
			layout: state,
		}
		worker := &treeAttentionTestWorker{
			workerName:       "devbox",
			listAttentionErr: codes.Unavailable,
			agents: []*leapmuxv1.AgentInfo{
				{Id: agWaiting, Title: "Waiting", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER},
				{Id: agIdle, Title: "Idle", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			},
			terminals: []*leapmuxv1.TerminalInfo{
				{TerminalId: tmExited, Title: "Exited", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
			},
		}
		startSpawnIPC(t, hub, worker)

		hier := runControl(t, "tree", "--attention").Data(t)
		sections := hier["sections"].([]any)
		require.Len(t, sections, 1)
		tileTabs := sections[0].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["tiles"].([]any)[0].(map[string]any)["tabs"].([]any)
		require.Len(t, tileTabs, 2)

		flat := runControl(t, "tree", "--attention", "--flat").Data(t)["tabs"].([]any)
		var flatOrder [][2]string
		for _, raw := range flat {
			row := raw.(map[string]any)
			flatOrder = append(flatOrder, [2]string{row["id"].(string), row["attention_reason"].(string)})
		}
		assert.Equal(t, [][2]string{
			{agWaiting, "request"},
			{tmExited, "exited"},
		}, flatOrder)
	})
}
