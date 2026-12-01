package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

func TestInspectAgentActivityReportsOnlyRequestedTabs(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	for _, id := range []string{"first", "second", "outside"} {
		createAgentForPath(t, svc, id, t.TempDir())
	}
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceInspectAgentActivityProcedure, &leapmuxv1.InspectAgentActivityRequest{
		TabIds: []string{"first", "", "absent", "first", "second"},
	}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)

	var response leapmuxv1.InspectAgentActivityResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	require.Len(t, response.GetAgents(), 2)
	ids := make([]string, 0, 2)
	for _, row := range response.GetAgents() {
		ids = append(ids, row.GetTabId())
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, row.GetActivityState())
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, row.GetPublishedActivityState())
	}
	assert.ElementsMatch(t, []string{"first", "second"}, ids)
	require.Len(t, response.GetVerdicts(), 3)
	assert.Equal(t, "absent", response.GetVerdicts()[1].GetTabId())
	assert.Equal(t, leapmuxv1.TabHydrationStatus_TAB_HYDRATION_STATUS_ABSENT, response.GetVerdicts()[1].GetStatus())
}
