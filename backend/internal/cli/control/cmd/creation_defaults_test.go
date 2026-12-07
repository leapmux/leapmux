package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestAgentOpenDefaultsToTheCallingTabsPlacement(t *testing.T) {
	worker := &creationPublicationDispatcher{}
	tabID := fullTestID("callingtab")
	workspaceID := fullTestID("workspace")
	state := newStateBuilder().
		workspace(workspaceID, "root").
		splitNode("root", "", "").
		leafNode("first-leaf", "root", "a").
		leafNode("calling-leaf", "root", "b").
		tabOnWorker(tabID, "calling-leaf", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	hub := &recordingHub{workers: workerRows("worker-A"), materialized: state, locateTab: &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		WorkspaceId: workspaceID, TileId: "calling-leaf", WorkerId: "worker-A",
	}}
	startSpawnIPC(t, hub, worker)
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", tabID)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	t.Setenv("LEAPMUX_CONTROL_WORKING_DIR", "/source/checkout")

	result := runControl(t, "agent", "open", "--provider", "claude").Data(t)
	assert.Equal(t, workspaceID, result["workspace_id"])
	assert.Equal(t, "worker-A", result["worker_id"])

	calls := worker.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, calls[0].method)
	request, ok := calls[0].in.(*leapmuxv1.OpenAgentRequest)
	require.True(t, ok)
	assert.Equal(t, "/source/checkout", request.GetWorkingDir())
	placement := request.GetCreation().GetPlacement()
	assert.Equal(t, workspaceID, placement.GetWorkspaceId())
	assert.Equal(t, "calling-leaf", placement.GetTileId())
}

func TestAgentOpenChildUsesTheInitiatingAgentOrTerminal(t *testing.T) {
	for _, caller := range []struct {
		wire string
		kind leapmuxv1.TabType
	}{
		{"agent", leapmuxv1.TabType_TAB_TYPE_AGENT},
		{"terminal", leapmuxv1.TabType_TAB_TYPE_TERMINAL},
	} {
		t.Run(caller.wire, func(t *testing.T) {
			worker := &creationPublicationDispatcher{}
			tabID := fullTestID("calling-tab")
			state := newStateBuilder().workspace("ws", "root-1").leafNode("root-1", "", "m").
				tabOnWorker(tabID, "root-1", "worker-A", caller.kind).st
			state.Tabs[tabID].ParentTabId = &leapmuxv1.LWWString{}
			hub := &recordingHub{workers: workerRows("worker-A"), materialized: state, locateTab: &leapmuxv1.WorkspaceTab{
				Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: caller.kind}, WorkspaceId: "ws", TileId: "root-1", WorkerId: "worker-A",
			}}
			startSpawnIPC(t, hub, worker)
			t.Setenv(controlenv.TabIDVariable, tabID)
			t.Setenv(controlenv.TabTypeVariable, caller.wire)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")
			t.Setenv(controlenv.WorkingDirVariable, "/source/checkout")

			runControl(t, "agent", "open", "--provider", "claude", "--top-level", "--child").requireFailure(t, cli.CodeUsage)
			runControl(t, "agent", "open", "--provider", "claude", "--top-level", "--parent", tabID).requireFailure(t, cli.CodeUsage)
			require.Empty(t, worker.recorded())
			result := runControl(t, "agent", "open", "--provider", "claude", "--child", "--dir", "/review/checkout").Data(t)
			require.Equal(t, tabID, result["parent_tab_id"])
			calls := worker.recorded()
			require.Len(t, calls, 1)
			request, ok := calls[0].in.(*leapmuxv1.OpenAgentRequest)
			require.True(t, ok)
			require.Equal(t, "/review/checkout", request.GetWorkingDir())
			require.Equal(t, tabID, request.GetCreation().GetPlacement().GetParentTabId())
			require.Equal(t, "root-1", request.GetCreation().GetPlacement().GetTileId())
		})
	}
}
