package antigravity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wakeupOrderSink wraps agenttest.Sink to record the exact ordering of
// SetTurnState, UpsertBackgroundTask, CloseBackgroundTask, and
// ReviveBackgroundTask calls so tests can prove there is no window where both
// ActiveTurn and ActiveBackgroundWork drop to false before a reactive wakeup.
type wakeupOrderSink struct {
	*agenttest.Sink
	mu     sync.Mutex
	events []string
}

func newWakeupOrderSink() *wakeupOrderSink {
	return &wakeupOrderSink{Sink: &agenttest.Sink{Plugin: Registration().Plugin}}
}

func (s *wakeupOrderSink) record(event string) {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
}

func (s *wakeupOrderSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.events))
	copy(out, s.events)
	return out
}

func (s *wakeupOrderSink) SetTurnState(state agent.TurnState, seq uint64) {
	s.record(fmt.Sprintf("turn:%t", state.Active))
	s.Sink.SetTurnState(state, seq)
}

func (s *wakeupOrderSink) UpsertBackgroundTask(task bgtask.Upsert) error {
	s.record(fmt.Sprintf("bg_upsert:%s:%v", task.RowKey, task.Status))
	return s.Sink.UpsertBackgroundTask(task)
}

func (s *wakeupOrderSink) CloseBackgroundTask(rowKey string, status bgtask.Status) error {
	s.record(fmt.Sprintf("bg_close:%s:%v", rowKey, status))
	return s.Sink.CloseBackgroundTask(rowKey, status)
}

func (s *wakeupOrderSink) ReviveBackgroundTask(rowKey string) error {
	s.record(fmt.Sprintf("bg_revive:%s", rowKey))
	return s.Sink.ReviveBackgroundTask(rowKey)
}

func TestAntigravityBackgroundCommandCompletionHoldsRowUntilWakeupTurnStarts(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	// Initial idle connect frame establishes the live stream.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	// Turn 1 starts a run_command that transitions to a background task.
	runningCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-bg","name":"run_command"}},"generic":{"args":{"CommandLine":"task test"}}}`)
	startUpdate := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
	startUpdate.BackgroundTasks = shellTaskPatch(t, "cascade/task-0", 0)
	feedUpdate(t, a, startUpdate)

	// Turn 1 ends while the background command is still running (fullyIdle=false).
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
	assert.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	row, ok := recorder.BackgroundTask("cascade/task-0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	// Background command finishes (step DONE) while status is still IDLE and fullyIdle=false.
	// The transcript step persists and closes its span, but the background-task row stays
	// RUNNING until the reactive wakeup starts.
	doneCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-bg","name":"run_command"}},"runCommand":{"commandLine":"task test","exitCode":0}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:    cascadeStatusIdle,
		FullyIdle: false,
		MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{doneCmd}, TotalLength: 1,
		}},
	})
	assert.Contains(t, recorder.ClosedSpans(), "call-bg")
	row, ok = recorder.BackgroundTask("cascade/task-0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status, "row must stay RUNNING while awaiting reactive wakeup")

	// backgroundTasksUpdate removes the finished task while still IDLE and fullyIdle=false.
	// The row must still stay RUNNING and preserve StatusSucceeded (not UnknownOutcome).
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       false,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
	})
	row, ok = recorder.BackgroundTask("cascade/task-0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status, "removing backgroundTasksUpdate before wakeup must keep row RUNNING")

	// Reactive wakeup starts: ActiveTurn=true must be published BEFORE CloseBackgroundTask runs.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	row, ok = recorder.BackgroundTask("cascade/task-0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)

	// Wakeup turn ends with fullyIdle=true.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	events := recorder.snapshot()
	assert.Equal(t, []string{
		"turn:true",
		fmt.Sprintf("bg_upsert:cascade/task-0:%v", bgtask.StatusRunning),
		"turn:false",
		"turn:true",
		fmt.Sprintf("bg_close:cascade/task-0:%v", bgtask.StatusSucceeded),
		"turn:false",
	}, events)
}

func TestAntigravityKilledBackgroundCommandFlushesOnFullyIdle(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	runningCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-kill","name":"run_command"}}}`)
	startUpdate := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
	startUpdate.BackgroundTasks = shellTaskPatch(t, "cascade/task-kill", 0)
	feedUpdate(t, a, startUpdate)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})

	canceledCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","metadata":{"toolCall":{"id":"call-kill","name":"run_command"}}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       false,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{canceledCmd}, TotalLength: 1,
		}},
	})
	row, ok := recorder.BackgroundTask("cascade/task-kill")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	// Once the server finishes canceling and reports fullyIdle=true, the close flushes.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	row, ok = recorder.BackgroundTask("cascade/task-kill")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusStopped, row.Status)
}

func TestAntigravityKilledBackgroundCommandPreservesStoppedAcrossSplitFrames(t *testing.T) {
	t.Parallel()

	t.Run("step canceled then bgs removal with fullyIdle=true preserves StatusStopped", func(t *testing.T) {
		t.Parallel()
		recorder := newWakeupOrderSink()
		a := testAgentOn(t, recorder)

		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
		runningCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-kill-1","name":"run_command"}}}`)
		startUpdate := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
		startUpdate.BackgroundTasks = shellTaskPatch(t, "cascade/task-kill-1", 0)
		feedUpdate(t, a, startUpdate)
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})

		// Frame 1: step cancels while still idle and !fullyIdle (no bgs removal yet).
		canceledCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","metadata":{"toolCall":{"id":"call-kill-1","name":"run_command"}}}`)
		feedUpdate(t, a, agentStateUpdate{
			Status:    cascadeStatusIdle,
			FullyIdle: false,
			MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
				Indices: []int{0}, Steps: []json.RawMessage{canceledCmd}, TotalLength: 1,
			}},
		})
		row, ok := recorder.BackgroundTask("cascade/task-kill-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row.Status)

		// Frame 2: bgs removal arrives together with fullyIdle=true.
		feedUpdate(t, a, agentStateUpdate{
			Status:          cascadeStatusIdle,
			FullyIdle:       true,
			BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		})
		row, ok = recorder.BackgroundTask("cascade/task-kill-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusStopped, row.Status)
	})

	t.Run("bgs removal before step canceled upgrades deferred UnknownOutcome to StatusStopped", func(t *testing.T) {
		t.Parallel()
		recorder := newWakeupOrderSink()
		a := testAgentOn(t, recorder)

		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
		runningCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-kill-2","name":"run_command"}}}`)
		startUpdate := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
		startUpdate.BackgroundTasks = shellTaskPatch(t, "cascade/task-kill-2", 0)
		feedUpdate(t, a, startUpdate)
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})

		// Frame 1: bgs removal arrives before step 0 updates (RPC returns no step).
		feedUpdate(t, a, agentStateUpdate{
			Status:          cascadeStatusIdle,
			FullyIdle:       false,
			BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		})
		// Frame 2: step 0 cancels while still !fullyIdle -> upgrades deferred status to StatusStopped.
		canceledCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","metadata":{"toolCall":{"id":"call-kill-2","name":"run_command"}}}`)
		feedUpdate(t, a, agentStateUpdate{
			Status:    cascadeStatusIdle,
			FullyIdle: false,
			MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
				Indices: []int{0}, Steps: []json.RawMessage{canceledCmd}, TotalLength: 1,
			}},
		})
		// Frame 3: fullyIdle=true flushes StatusStopped.
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
		row, ok := recorder.BackgroundTask("cascade/task-kill-2")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusStopped, row.Status)
	})
}

func TestAntigravityDaemonCommandClosesImmediatelyWhenFullyIdle(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	runningDaemon := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-daemon","name":"run_command"}}}`)
	startUpdate := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningDaemon})
	startUpdate.BackgroundTasks = shellTaskPatch(t, "cascade/task-daemon", 0)
	feedUpdate(t, a, startUpdate)

	// A daemon task reports fullyIdle=true when turn 1 ends because it never wakes the cascade.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	assert.Equal(t, cascadeTurnIdle, a.root.turnPhase)

	doneDaemon := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-daemon","name":"run_command"}},"runCommand":{"exitCode":0}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       true,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{doneDaemon}, TotalLength: 1,
		}},
	})
	row, ok := recorder.BackgroundTask("cascade/task-daemon")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestAntigravitySubagentCompletionDefersCloseUntilParentWakesOrFullyIdle(t *testing.T) {
	t.Parallel()

	setupParentAndChild := func(t *testing.T) (*Agent, *wakeupOrderSink, *cascadeState) {
		t.Helper()
		recorder := newWakeupOrderSink()
		a := testAgentOn(t, recorder)
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})

		childID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "child", AgentSessionID: "child", Title: "Helper",
		})
		require.NoError(t, err)
		child := newCascadeState("child", a.sink.ChildSink(childID), a.generation, false)
		child.parent = a.root
		child.childAgentID = childID
		child.rowOpen = true
		a.Mu.Lock()
		a.root.childKeys["child"] = &childKey{role: "Helper", state: child}
		a.cascades["child"] = child
		a.Mu.Unlock()
		require.NoError(t, a.sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: "child", ChildAgentID: childID, Kind: bgtask.KindSubagent, Title: "Helper", Status: bgtask.StatusRunning,
		}))

		// Parent ends turn 1 while child runs (fullyIdle=false).
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
		require.Equal(t, cascadeTurnIdle, a.root.turnPhase)
		return a, recorder, child
	}

	t.Run("parent reactive wakeup publishes ActiveTurn before closing child row", func(t *testing.T) {
		t.Parallel()
		a, recorder, child := setupParentAndChild(t)

		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			plannerStep(contracts.AntigravityStepStatusDone, "child done"),
		}), false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))

		// Child's own turn ended, but its registry row on the parent stays RUNNING until parent wakes.
		assert.Equal(t, cascadeTurnIdle, child.turnPhase)
		row, ok := recorder.BackgroundTask("child")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row.Status)

		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
		row, ok = recorder.BackgroundTask("child")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)

		events := recorder.snapshot()
		assert.Equal(t, []string{
			"turn:true",
			fmt.Sprintf("bg_upsert:child:%v", bgtask.StatusRunning),
			"turn:false",
			"turn:true",
			fmt.Sprintf("bg_close:child:%v", bgtask.StatusSucceeded),
		}, events)
	})

	t.Run("parent reaching fullyIdle without wakeup flushes child row close", func(t *testing.T) {
		t.Parallel()
		a, recorder, child := setupParentAndChild(t)

		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			plannerStep(contracts.AntigravityStepStatusDone, "worker quiet"),
		}), false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
		row, ok := recorder.BackgroundTask("child")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row.Status)

		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
		row, ok = recorder.BackgroundTask("child")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	})

	t.Run("reviving child before parent wakes cancels deferred close without close or revive churn", func(t *testing.T) {
		t.Parallel()
		a, recorder, child := setupParentAndChild(t)

		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
			plannerStep(contracts.AntigravityStepStatusDone, "first pass"),
		}), false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))

		// Child wakes again before parent reaches RUNNING or fullyIdle=true.
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
		assert.True(t, child.rowOpen)

		// Parent waking now must NOT close the running child's row.
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
		row, ok := recorder.BackgroundTask("child")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row.Status)
		for _, event := range recorder.snapshot() {
			assert.NotContains(t, event, "bg_close:child")
			assert.NotContains(t, event, "bg_revive:child")
		}
	})
}

func TestAntigravityIdleWithoutBackgroundHoldWaitsForFullyIdleBeforeEndingTurn(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "waiting for pre-queued wakeup"),
	}))

	// IDLE with fullyIdle=false and zero open background tasks or children must keep
	// ActiveTurn=true across the short window before the reactive wakeup runs.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
	assert.Equal(t, cascadeTurnActive, a.root.turnPhase)
	assert.Equal(t, []string{"turn:true"}, recorder.snapshot())

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "wakeup complete"),
	}))
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	assert.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	assert.Equal(t, []string{"turn:true", "turn:false"}, recorder.snapshot())
}

func TestAntigravitySameFrameSubagentAndIdleOpensChildRowBeforeTurnEnd(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", connectJSONContentType)
		_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_RUNNING"}}`)))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	t.Cleanup(func() { a.streamCancel(); a.streamWG.Wait() })

	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})

	invokeStep := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-sub","name":"invoke_subagent"}},"invokeSubagent":{"subagents":[{"role":"Worker"}],"results":[{"conversationId":"child-same-frame"}]}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:    cascadeStatusIdle,
		FullyIdle: false,
		MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{invokeStep}, TotalLength: 1,
		}},
	})

	events := recorder.snapshot()
	upsertIdx, turnEndIdx := -1, -1
	wantUpsert := fmt.Sprintf("bg_upsert:child-same-frame:%v", bgtask.StatusRunning)
	for i, event := range events {
		if event == wantUpsert && upsertIdx < 0 {
			upsertIdx = i
		}
		if event == "turn:false" && turnEndIdx < 0 {
			turnEndIdx = i
		}
	}
	require.NotEqual(t, -1, upsertIdx, "child row must be upserted: %v", events)
	require.NotEqual(t, -1, turnEndIdx, "parent turn must end: %v", events)
	assert.Less(t, upsertIdx, turnEndIdx, "child row must open before parent releases ActiveTurn")
}

func TestAntigravityTeardownFlushesDeferredBackgroundClosesWithRecordedStatus(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	var patch backgroundTasksPatch
	require.NoError(t, json.Unmarshal([]byte(`{
		"indices":[0,1],"totalLength":2,
		"backgroundTasks":[
			{"taskSnapshot":{"taskId":"cascade/done-task","stepIndex":0,"toolName":"run_command","description":"cmd 0"}},
			{"taskSnapshot":{"taskId":"cascade/open-task","stepIndex":1,"toolName":"run_command","description":"cmd 1"}}
		]
	}`), &patch))
	step0 := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"c0","name":"run_command"}}}`)
	step1 := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"c1","name":"run_command"}}}`)
	start := updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{step0, step1})
	start.BackgroundTasks = &patch
	feedUpdate(t, a, start)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})

	// Step 0 finishes while still idle and !fullyIdle -> close deferred with StatusSucceeded.
	step0Done := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"c0","name":"run_command"}},"runCommand":{"exitCode":0}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:    cascadeStatusIdle,
		FullyIdle: false,
		MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{step0Done}, TotalLength: 2,
		}},
	})

	// Teardown stops the cascade before any wakeup arrives.
	a.finishCascades([]*cascadeState{a.root}, agent.MessageCompletionInterrupted, bgtask.StatusStopped)

	doneRow, ok := recorder.BackgroundTask("cascade/done-task")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, doneRow.Status, "deferred completed task keeps its recorded outcome on teardown")
	openRow, ok := recorder.BackgroundTask("cascade/open-task")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusStopped, openRow.Status, "unfinished task closes with teardown status")
}

func TestAntigravityInterruptWhileIdleWithDeferredBackgroundCloseCancelsCascade(t *testing.T) {
	t.Parallel()
	a, sink, requests := rpcTestAgent(t)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	runningCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-int","name":"run_command"}}}`)
	start := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
	start.BackgroundTasks = shellTaskPatch(t, "cascade/task-int", 0)
	feedUpdate(t, a, start)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})

	// Task finishes and leaves backgroundTasksUpdate before the reactive wakeup runs.
	doneCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-int","name":"run_command"}},"runCommand":{"exitCode":0}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       false,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{doneCmd}, TotalLength: 1,
		}},
	})
	require.Empty(t, a.root.background)
	require.Contains(t, a.root.deferredBackgroundCloses, "cascade/task-int")

	require.NoError(t, a.Interrupt(agent.StopContext{}))
	calls := requests("CancelCascadeInvocation")
	require.Len(t, calls, 1)
	assert.Equal(t, "cascade", calls[0]["cascadeId"])
	assert.Equal(t, true, calls[0]["killBackgroundTasks"])
	row, ok := sink.BackgroundTask("cascade/task-int")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status, "native completion or fullyIdle closes the deferred row")
}

func TestAntigravityGrandchildCompletionDefersCloseOnIdleRoot(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})

	childID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "child", AgentSessionID: "child", Title: "Lead",
	})
	require.NoError(t, err)
	child := newCascadeState("child", a.sink.ChildSink(childID), a.generation, false)
	child.parent = a.root
	child.childAgentID = childID
	child.rowOpen = true
	require.NoError(t, a.sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "child", ChildAgentID: childID, Kind: bgtask.KindSubagent, Title: "Lead", Status: bgtask.StatusRunning,
	}))

	grandID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "grandchild", AgentSessionID: "grandchild", Title: "Leaf",
	})
	require.NoError(t, err)
	grand := newCascadeState("grandchild", a.sink.ChildSink(grandID), a.generation, false)
	grand.parent = child
	grand.childAgentID = grandID
	grand.rowOpen = true
	require.NoError(t, a.sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "grandchild", ChildAgentID: grandID, Kind: bgtask.KindSubagent, Title: "Leaf", Status: bgtask.StatusRunning,
	}))

	a.Mu.Lock()
	a.root.childKeys["child"] = &childKey{role: "Lead", state: child}
	child.childKeys["grandchild"] = &childKey{role: "Leaf", state: grand}
	a.cascades["child"] = child
	a.cascades["grandchild"] = grand
	a.Mu.Unlock()

	// Root ends turn while child is still active (fullyIdle=false on root).
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
	require.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))

	// Grandchild completes while its direct parent is RUNNING and the root is IDLE + !fullyIdle.
	require.NoError(t, a.applyUpdate(grand, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "leaf done"),
	}), false))
	require.NoError(t, a.applyUpdate(grand, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))

	// Grandchild row defers on the idle root ancestor until root wakes.
	row, ok := recorder.BackgroundTask("grandchild")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Contains(t, a.root.deferredBackgroundCloses, "grandchild")

	// Root wakes -> publishes ActiveTurn=true before flushing grandchild's deferred close.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	row, ok = recorder.BackgroundTask("grandchild")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	events := recorder.snapshot()
	turnWakeIdx := -1
	grandCloseIdx := -1
	for i, event := range events {
		if event == "turn:true" {
			turnWakeIdx = i
		}
		if event == fmt.Sprintf("bg_close:grandchild:%v", bgtask.StatusSucceeded) {
			grandCloseIdx = i
		}
	}
	require.NotEqual(t, -1, grandCloseIdx)
	assert.Less(t, turnWakeIdx, grandCloseIdx)
}
