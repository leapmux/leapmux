package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestListAgents_ReportsChildBackgroundTaskStatusAndEvictionFallback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)

	rootID := "root-bgtask"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            rootID,
		WorkingDir:    "/tmp",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	// Start with an active root process so running/pending children report WORKING.
	processAlive := true
	svc.Output.processRunning = func(id string) bool { return id == rootID && processAlive }
	sink := newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)

	type childCase struct {
		key      string
		status   bgtask.Status
		wantAct  leapmuxv1.AgentActivityState
		wantTask leapmuxv1.BackgroundTaskStatus
	}
	cases := []childCase{
		{key: "child-pending", status: bgtask.StatusPending, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_PENDING},
		{key: "child-running", status: bgtask.StatusRunning, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_RUNNING},
		{key: "child-paused", status: bgtask.StatusPaused, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_PAUSED},
		{key: "child-succeeded", status: bgtask.StatusSucceeded, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_SUCCEEDED},
		{key: "child-failed", status: bgtask.StatusFailed, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_FAILED},
		{key: "child-stopped", status: bgtask.StatusStopped, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_STOPPED},
		{key: "child-interrupted", status: bgtask.StatusInterrupted, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_INTERRUPTED},
		{key: "child-unknown", status: bgtask.StatusEndedWithUnknownOutcome, wantAct: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, wantTask: leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_ENDED_WITH_UNKNOWN_OUTCOME},
	}

	childIDByKey := make(map[string]string, len(cases))
	for _, tc := range cases {
		childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole:     bgtask.RoleChildTask,
			ProviderChildKey: tc.key,
			Title:            tc.key,
		})
		require.NoError(t, err)
		childIDByKey[tc.key] = childID
		switch {
		case tc.status.IsFinished():
			require.NoError(t, sink.CloseBackgroundTask(tc.key, tc.status))
		case tc.status != bgtask.StatusRunning:
			require.NoError(t, sink.UpdateBackgroundTaskStatus(tc.key, tc.status, ""))
		}
	}

	// Evict child-succeeded past the bgtask.MaxTasks display cap so ListAgents
	// must read its status from SQLite via the storedChildActivity fallback.
	evictedChildID := childIDByKey["child-succeeded"]
	for i := range bgtask.MaxTasks + 5 {
		key := fmt.Sprintf("filler-sub-%d", i)
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: key,
			Kind:   bgtask.KindSubagent,
			Title:  key,
			Status: bgtask.StatusRunning,
		}))
		require.NoError(t, sink.CloseBackgroundTask(key, bgtask.StatusSucceeded))
	}
	require.False(t, hasRegistryRowFor(svc.Output.backgroundTaskRows(rootID), evictedChildID),
		"evicted child must be absent from the display cache to exercise the DB fallback")

	// Also add a child with no canonical background-task row.
	orphanChildID := "child-no-row"
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID:            orphanChildID,
		ParentAgentID: sqlString(rootID),
		WorkingDir:    "/tmp",
		Title:         "No Task Row",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	// And a child with an outcome-only row (SUCCEEDED) separate from its
	// canonical ChildActivity row (RUNNING): canonical status must win.
	splitChildID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildActivity,
		ProviderChildKey: "split-canonical",
		Title:            "Split Child",
	})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:       "split-outcome",
		Role:         bgtask.RoleTaskOutcome,
		Kind:         bgtask.KindSubagent,
		ChildAgentID: splitChildID,
		Title:        "Split Outcome",
		Status:       bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("split-outcome", bgtask.StatusSucceeded))

	listByID := func() map[string]*leapmuxv1.AgentInfo {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{
			TabIds:             []string{rootID},
			IncludeDescendants: true,
		}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.ListAgentsResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		byID := make(map[string]*leapmuxv1.AgentInfo, len(resp.GetAgents()))
		for _, a := range resp.GetAgents() {
			byID[a.GetId()] = a
		}
		return byID
	}

	got := listByID()
	require.Contains(t, got, rootID)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_UNSPECIFIED, got[rootID].GetBackgroundTaskStatus(),
		"root agents must always report UNSPECIFIED background_task_status")

	for _, tc := range cases {
		info := got[childIDByKey[tc.key]]
		require.NotNil(t, info, "missing child %s", tc.key)
		assert.Equal(t, tc.wantAct, info.GetActivityState(), "activity state for %s", tc.key)
		assert.Equal(t, tc.wantTask, info.GetBackgroundTaskStatus(), "task status for %s", tc.key)
	}

	require.Contains(t, got, orphanChildID)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_UNSPECIFIED, got[orphanChildID].GetBackgroundTaskStatus())

	require.Contains(t, got, splitChildID)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, got[splitChildID].GetActivityState())
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_RUNNING, got[splitChildID].GetBackgroundTaskStatus(),
		"canonical ChildActivity status must not be shadowed by a finished TaskOutcome row")

	// When the root process is inactive, finished children must still report
	// their persisted BackgroundTaskStatus so tree filtering keeps hiding them.
	processAlive = false
	gotInactive := listByID()
	for _, tc := range cases {
		info := gotInactive[childIDByKey[tc.key]]
		require.NotNil(t, info, "missing child %s while inactive", tc.key)
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, info.GetActivityState(),
			"inactive process must report IDLE activity for %s", tc.key)
		assert.Equal(t, tc.wantTask, info.GetBackgroundTaskStatus(),
			"inactive process must still report BackgroundTaskStatus for %s", tc.key)
	}
}
