package service

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/require"
)

func TestAgentLaunchStatusUsesTheExactAdmittedTypeAndWorker(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := svc.RegisteredBy().String()
	key := creationKey{owner: owner, tabID: "attempt"}
	check := func(expected leapmuxv1.AgentLaunchStatus) {
		t.Helper()
		status, err := svc.agentLaunchStatus(t.Context(), owner, key.tabID)
		require.NoError(t, err)
		require.Equal(t, expected, status.GetStatus())
	}
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	setFlight := func(kind leapmuxv1.TabType, worker string) {
		svc.creations.mu.Lock()
		svc.creations.flights[key] = &creationFlight{tabType: kind, workerID: worker, done: make(chan struct{})}
		svc.creations.mu.Unlock()
	}
	defer func() {
		svc.creations.mu.Lock()
		delete(svc.creations.flights, key)
		svc.creations.mu.Unlock()
	}()
	setFlight(leapmuxv1.TabType_TAB_TYPE_TERMINAL, svc.WorkerID)
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	setFlight(leapmuxv1.TabType_TAB_TYPE_AGENT, "another-worker")
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	setFlight(leapmuxv1.TabType_TAB_TYPE_AGENT, svc.WorkerID)
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_PENDING)
	other, err := svc.agentLaunchStatus(t.Context(), "another-owner", key.tabID)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN, other.GetStatus())
}
