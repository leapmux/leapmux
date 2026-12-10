package cmd

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/userid"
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
		{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agRoot, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
		{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "w-1", Tab: &leapmuxv1.TabIdent{TabId: agOpenedChild, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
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
	assert.Equal(t, "subagent", flatByID[agOpenedChild].Type)
	assert.Equal(t, "subagent", flatByID[agOpenedGrandchild].Type)
	assert.Equal(t, "subagent", flatByID[agUnopenedMid].Type)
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

func TestTreeCommand_FlatSkipsGetMaterializedAndLabelsSubagents(t *testing.T) {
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
		materialized: state,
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
	assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTGetMaterializedProcedure, "--flat must skip CRDT bootstrap")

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
		st
	state.FloatingWindows = map[string]*leapmuxv1.FloatingWindowRecord{
		"fw-1": {
			WindowId:    "fw-1",
			WorkspaceId: &leapmuxv1.LWWString{Value: "ws-1"},
			RootNodeId:  "fw-split",
		},
		"fw-dead": {
			WindowId:    "fw-dead",
			WorkspaceId: &leapmuxv1.LWWString{Value: "ws-1"},
			RootNodeId:  "main-root",
			TombstoneAt: &leapmuxv1.HLC{Physical: 1, Logical: 0, ClientId: "x"},
		},
	}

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
		materialized: state,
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

	got := filterTreeAttention(sections, details, pending)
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
