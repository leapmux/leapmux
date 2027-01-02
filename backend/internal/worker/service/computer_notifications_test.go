package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

// The user can work in another workspace, so nobody has a view of the tab open.
func TestAComputerHandoffWithoutAViewNotifiesTheUserUntilTheHandback(t *testing.T) {
	t.Parallel()
	const tabID, message = "comp-handoff", "Enter the code from your phone"
	svc, td, _ := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, tabID, "agent-1")
	// The first request of a tab opens its session, for the user who owns the tab.
	decodeComputerResponse(t, callComputer(td, computerAgentCaller("agent-1"), inspectComputer, computerQuery(tabID, "windows")), &leapmuxv1.InspectComputerResponse{})
	giveComputerControl(t, svc, tabID, agentController, "", false)
	noticed := func(count int) []*leapmuxv1.UserNotification {
		t.Helper()
		require.Eventually(t, func() bool { return len(recordedNotifications(svc)) == count }, 5*time.Second, time.Millisecond)
		return recordedNotifications(svc)
	}

	state := decodeComputerResponse(t, callComputer(td, computerAgentCaller("agent-1"), leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, &leapmuxv1.HandOffComputerRequest{
		TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Reason: message,
	}), &leapmuxv1.ComputerState{})
	assert.Equal(t, message, state.GetHandoffMessage())
	notice := noticed(1)[0]
	assert.Equal(t, "Claude Code asks you to take over a computer", notice.GetTitle())
	assert.Equal(t, message, notice.GetBody())
	assert.Equal(t, "agent-1", notice.GetSourceTabId())
	assert.Equal(t, tabID, notice.GetDestination().GetTab().GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_COMPUTER, notice.GetDestination().GetTab().GetTabType())

	decodeComputerResponse(t, callComputer(td, computerDirectCaller(), setComputerControl, &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Controller: agentController,
	}), &leapmuxv1.ComputerState{})
	noticed(0)
}
