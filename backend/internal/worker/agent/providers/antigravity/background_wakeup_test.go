package antigravity

import (
	"encoding/json"
	"errors"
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

// wakeupOrderSink wraps agenttest.Sink to record the exact ordering of root
// SetTurnState publications and successful background-task mutations.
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
	s.record(fmt.Sprintf("turn:%t:%t", state.Active, state.WakeupPending))
	s.Sink.SetTurnState(state, seq)
}

func (s *wakeupOrderSink) UpsertBackgroundTask(task bgtask.Upsert) error {
	if err := s.Sink.UpsertBackgroundTask(task); err != nil {
		return err
	}
	s.record(fmt.Sprintf("bg_upsert:%s:%v", task.RowKey, task.Status))
	return nil
}

func (s *wakeupOrderSink) CloseBackgroundTask(rowKey string, status bgtask.Status) error {
	if err := s.Sink.CloseBackgroundTask(rowKey, status); err != nil {
		return err
	}
	s.record(fmt.Sprintf("bg_close:%s:%v", rowKey, status))
	return nil
}

func (s *wakeupOrderSink) ReviveBackgroundTask(rowKey string) error {
	if err := s.Sink.ReviveBackgroundTask(rowKey); err != nil {
		return err
	}
	s.record(fmt.Sprintf("bg_revive:%s", rowKey))
	return nil
}

func startRunningBackgroundShell(t *testing.T, a *Agent, callID, taskID string, endFullyIdle bool) {
	t.Helper()
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	runningCmd := json.RawMessage(fmt.Sprintf(
		`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":%q,"name":"run_command"}},"generic":{"args":{"CommandLine":"task test"}}}`,
		callID,
	))
	startUpdate := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
	startUpdate.BackgroundTasks = shellTaskPatch(t, taskID, 0)
	feedUpdate(t, a, startUpdate)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: endFullyIdle})
}

func attachRunningChild(t *testing.T, a *Agent, parent *cascadeState, id, role string) *cascadeState {
	t.Helper()
	childID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: id, AgentSessionID: id, Title: role,
	})
	require.NoError(t, err)
	child := newCascadeState(id, a.sink.ChildSink(childID), a.generation, false)
	child.parent = parent
	child.childAgentID = childID
	child.rowOpen = true
	a.Mu.Lock()
	parent.childKeys[id] = &childKey{role: role, state: child}
	a.cascades[id] = child
	a.Mu.Unlock()
	require.NoError(t, a.sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: id, ChildAgentID: childID, Kind: bgtask.KindSubagent, Title: role, Status: bgtask.StatusRunning,
	}))
	return child
}

func TestAntigravityBackgroundCommandCompletionHoldsWakeupPendingUntilWakeupTurn(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	startRunningBackgroundShell(t, a, "call-bg", "cascade/task-0", false)
	assert.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	assert.True(t, a.root.wakeupPending)

	// Background command finishes while status is still IDLE and fullyIdle=false.
	// The row closes immediately with its truthful status while TurnState keeps
	// WakeupPending=true across the pre-wakeup gap.
	doneCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-bg","name":"run_command"}},"runCommand":{"commandLine":"task test","exitCode":0}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       false,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{doneCmd}, TotalLength: 1,
		}},
	})
	assert.Contains(t, recorder.ClosedSpans(), "call-bg")
	row, ok := recorder.BackgroundTask("cascade/task-0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	assert.True(t, a.root.wakeupPending)

	// Reactive wakeup atomically replaces WakeupPending=true with Active=true.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	assert.False(t, a.root.wakeupPending)

	// Wakeup turn ends with fullyIdle=true.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	assert.False(t, a.root.wakeupPending)

	assert.Equal(t, []string{
		"turn:true:false",
		fmt.Sprintf("bg_upsert:cascade/task-0:%v", bgtask.StatusRunning),
		"turn:false:true",
		fmt.Sprintf("bg_close:cascade/task-0:%v", bgtask.StatusSucceeded),
		"turn:true:false",
		"turn:false:false",
	}, recorder.snapshot())
}

func TestAntigravityKilledBackgroundCommandClearsWakeupPendingOnFullyIdle(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	startRunningBackgroundShell(t, a, "call-kill", "cascade/task-kill", false)
	canceledCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","metadata":{"toolCall":{"id":"call-kill","name":"run_command"}}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       false,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{canceledCmd}, TotalLength: 1,
		}},
	})
	row, ok := recorder.BackgroundTask("cascade/task-kill")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusStopped, row.Status)
	assert.True(t, a.root.wakeupPending)

	// Once the server finishes canceling and reports fullyIdle=true, WakeupPending clears.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	assert.False(t, a.root.wakeupPending)
	assert.Equal(t, []string{
		"turn:true:false",
		fmt.Sprintf("bg_upsert:cascade/task-kill:%v", bgtask.StatusRunning),
		"turn:false:true",
		fmt.Sprintf("bg_close:cascade/task-kill:%v", bgtask.StatusStopped),
		"turn:false:false",
	}, recorder.snapshot())
}

func TestAntigravitySplitFrameRemovalRefinesUnknownOutcomeAcrossAllStates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		removalStatus  string
		removalIdle    bool
		finalStepJSON  string
		wantFinalState bgtask.Status
	}{
		{
			name:           "idle !fullyIdle cancel refines unknown outcome to stopped",
			removalStatus:  cascadeStatusIdle,
			removalIdle:    false,
			finalStepJSON:  `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_CANCELED","metadata":{"toolCall":{"id":"call-split","name":"run_command"}}}`,
			wantFinalState: bgtask.StatusStopped,
		},
		{
			name:           "active turn removal then DONE refines unknown outcome to succeeded",
			removalStatus:  cascadeStatusRunning,
			removalIdle:    false,
			finalStepJSON:  `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-split","name":"run_command"}},"runCommand":{"exitCode":0}}`,
			wantFinalState: bgtask.StatusSucceeded,
		},
		{
			name:           "daemon fullyIdle removal then DONE refines unknown outcome to succeeded",
			removalStatus:  cascadeStatusIdle,
			removalIdle:    true,
			finalStepJSON:  `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-split","name":"run_command"}},"runCommand":{"exitCode":0}}`,
			wantFinalState: bgtask.StatusSucceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			recorder := newWakeupOrderSink()
			a := testAgentOn(t, recorder)

			if tc.removalStatus == cascadeStatusRunning {
				runningCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"call-split","name":"run_command"}}}`)
				start := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{runningCmd})
				start.BackgroundTasks = shellTaskPatch(t, "cascade/task-split", 0)
				feedUpdate(t, a, start)
			} else {
				startRunningBackgroundShell(t, a, "call-split", "cascade/task-split", tc.removalIdle)
			}

			// Frame 1: bgs removal arrives before step 0 updates (RPC returns no step).
			feedUpdate(t, a, agentStateUpdate{
				Status:          tc.removalStatus,
				FullyIdle:       tc.removalIdle,
				BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
			})
			row, ok := recorder.BackgroundTask("cascade/task-split")
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, row.Status)

			// Frame 2: final step arrives and refines StatusEndedWithUnknownOutcome.
			feedUpdate(t, a, agentStateUpdate{
				Status:    tc.removalStatus,
				FullyIdle: tc.removalIdle,
				MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{
					Indices: []int{0}, Steps: []json.RawMessage{json.RawMessage(tc.finalStepJSON)}, TotalLength: 1,
				}},
			})
			row, ok = recorder.BackgroundTask("cascade/task-split")
			require.True(t, ok)
			assert.Equal(t, tc.wantFinalState, row.Status)
		})
	}
}

func TestAntigravityFinishRemovedBackgroundTasksClosesOnceWhenRPCReturnsDoneStep(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)
	doneStep := `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-rpc","name":"run_command"}},"runCommand":{"exitCode":0}}`
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == languageServerService+"GetCascadeTrajectorySteps" {
			_, _ = w.Write([]byte(`{"steps":[` + doneStep + `]}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})

	startRunningBackgroundShell(t, a, "call-rpc", "cascade/task-rpc", true)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       true,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
	})

	closeCount := 0
	for _, event := range recorder.snapshot() {
		if event == fmt.Sprintf("bg_close:cascade/task-rpc:%v", bgtask.StatusSucceeded) {
			closeCount++
		}
	}
	assert.Equal(t, 1, closeCount, "RPC-fetched completed step must close the background task exactly once")
}

func TestAntigravityReconnectReconcilesClosingBackgroundAfterStepPersistError(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)
	startRunningBackgroundShell(t, a, "call-err", "cascade/task-err", true)

	// Force a non-retained step-persistence error after applyBackgroundTasksPatch
	// moves the task into closingBackground, simulating a stream error before
	// finishRemovedBackgroundTasks runs.
	orderedSink := a.root.sink
	a.root.sink = agent.NewProviderServices(recorder)
	recorder.PersistErr = errors.New("unretained persist failure")
	err := a.applyUpdate(a.root, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       true,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{
			Indices: []int{1}, Steps: []json.RawMessage{json.RawMessage("{invalid")}, TotalLength: 2,
		}},
	}, false)
	require.Error(t, err)
	require.Contains(t, a.root.closingBackground, "cascade/task-err")

	// Reconnect (firstOnAttempt=true) reconciles the stranded closingBackground task.
	recorder.PersistErr = nil
	a.root.sink = orderedSink
	require.NoError(t, a.applyUpdate(a.root, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       true,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
	}, true))
	assert.Empty(t, a.root.closingBackground)
	row, ok := recorder.BackgroundTask("cascade/task-err")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, row.Status)
}

func TestAntigravitySubagentCompletionClosesRowImmediatelyWhileParentHoldsWakeupPending(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	child := attachRunningChild(t, a, a.root, "child", "Helper")

	// Parent ends turn 1 while child runs (fullyIdle=false).
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
	require.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	assert.True(t, a.root.wakeupPending)

	// Child finishes with fullyIdle=true: child row closes immediately and truthfully,
	// while parent keeps WakeupPending=true until parent wakes.
	require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "child done"),
	}), false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))

	row, ok := recorder.BackgroundTask("child")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	assert.True(t, a.root.wakeupPending)

	// Parent wakes -> atomically clears WakeupPending and sets Active=true.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	assert.False(t, a.root.wakeupPending)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	assert.Equal(t, []string{
		"turn:true:false",
		fmt.Sprintf("bg_upsert:child:%v", bgtask.StatusRunning),
		"turn:false:true",
		fmt.Sprintf("bg_close:child:%v", bgtask.StatusSucceeded),
		"turn:true:false",
		"turn:false:false",
	}, recorder.snapshot())
}

func TestAntigravityChildWithOwnBackgroundShellKeepsRowOpenUntilChildFullyIdle(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	child := attachRunningChild(t, a, a.root, "child", "Worker")

	require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "waiting on child shell"),
	}), false))
	// Child ends turn 1 with fullyIdle=false because it owns an async shell task.
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false}, false))
	assert.Equal(t, cascadeTurnIdle, child.turnPhase)
	assert.True(t, child.wakeupPending)
	row, ok := recorder.BackgroundTask("child")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status, "child tab stays working while child itself awaits wakeup")

	// Child receives fullyIdle=true delta (with omitted status) -> clears WakeupPending and closes child row.
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: "", FullyIdle: true}, false))
	assert.False(t, child.wakeupPending)
	row, ok = recorder.BackgroundTask("child")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestAntigravityIdleWithoutBackgroundRowEndsTurnAndClearsInterruptedWithWakeupPending(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "waiting for timer"),
	}))
	a.Mu.Lock()
	a.root.interrupted = true
	a.root.canceledExecutionID = "exec-1"
	a.Mu.Unlock()

	// IDLE with fullyIdle=false and zero background tasks still ends the foreground turn
	// cleanly (clearing interrupted/canceledExecutionID) while publishing WakeupPending=true.
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
	assert.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	assert.True(t, a.root.wakeupPending)
	assert.False(t, a.root.interrupted)
	assert.Empty(t, a.root.canceledExecutionID)

	// Delta frame with omitted status ("") and FullyIdle=true clears WakeupPending.
	feedUpdate(t, a, agentStateUpdate{Status: "", FullyIdle: true})
	assert.False(t, a.root.wakeupPending)
	assert.Equal(t, []string{
		"turn:true:false",
		"turn:false:true",
		"turn:false:false",
	}, recorder.snapshot())
}

func TestAntigravityInterruptWhileIdleWithWakeupPendingCancelsCascade(t *testing.T) {
	t.Parallel()
	a, _, requests := rpcTestAgent(t)
	startRunningBackgroundShell(t, a, "call-int", "cascade/task-int", false)

	doneCmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-int","name":"run_command"}},"runCommand":{"exitCode":0}}`)
	feedUpdate(t, a, agentStateUpdate{
		Status:          cascadeStatusIdle,
		FullyIdle:       false,
		BackgroundTasks: &backgroundTasksPatch{TotalLength: 0},
		MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{doneCmd}, TotalLength: 1,
		}},
	})
	require.Empty(t, a.root.background)
	require.True(t, a.root.wakeupPending)

	require.NoError(t, a.Interrupt(agent.StopContext{}))
	calls := requests("CancelCascadeInvocation")
	require.Len(t, calls, 1)
	assert.Equal(t, "cascade", calls[0]["cascadeId"])
	assert.Equal(t, true, calls[0]["killBackgroundTasks"])
}

func TestAntigravityTeardownClearsIdleWakeupPendingAndClosesTasksDeterministically(t *testing.T) {
	t.Parallel()
	recorder := newWakeupOrderSink()
	a := testAgentOn(t, recorder)

	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	var patch backgroundTasksPatch
	require.NoError(t, json.Unmarshal([]byte(`{
		"indices":[0,1],"totalLength":2,
		"backgroundTasks":[
			{"taskSnapshot":{"taskId":"cascade/task-b","stepIndex":0,"toolName":"run_command","description":"cmd b"}},
			{"taskSnapshot":{"taskId":"cascade/task-a","stepIndex":1,"toolName":"run_command","description":"cmd a"}}
		]
	}`), &patch))
	step0 := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"c0","name":"run_command"}}}`)
	step1 := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"c1","name":"run_command"}}}`)
	start := updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{step0, step1})
	start.BackgroundTasks = &patch
	feedUpdate(t, a, start)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
	require.True(t, a.root.wakeupPending)

	a.finishCascades([]*cascadeState{a.root}, agent.MessageCompletionInterrupted, bgtask.StatusStopped)
	assert.False(t, a.root.wakeupPending)

	events := recorder.snapshot()
	closeAIdx, closeBIdx, clearWakeupIdx := -1, -1, -1
	for i, event := range events {
		switch event {
		case fmt.Sprintf("bg_close:cascade/task-a:%v", bgtask.StatusStopped):
			closeAIdx = i
		case fmt.Sprintf("bg_close:cascade/task-b:%v", bgtask.StatusStopped):
			closeBIdx = i
		case "turn:false:false":
			clearWakeupIdx = i
		}
	}
	require.NotEqual(t, -1, closeAIdx)
	require.NotEqual(t, -1, closeBIdx)
	require.NotEqual(t, -1, clearWakeupIdx)
	assert.Less(t, closeAIdx, closeBIdx, "teardown closes background tasks in deterministic rowKey order")
}

func TestAntigravityRetiredCascadeStillOpensChildrenRegisteredInLastFrame(t *testing.T) {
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
	worker := attachRunningChild(t, a, a.root, "worker", "Worker")
	a.Mu.Lock()
	worker.retireAtIdle = true
	a.Mu.Unlock()

	// Worker retires on its idle frame while also registering a helper child in the same frame.
	invokeStep := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_INVOKE_SUBAGENT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"call-helper","name":"invoke_subagent"}},"invokeSubagent":{"subagents":[{"role":"Helper"}],"results":[{"conversationId":"helper-child"}]}}`)
	require.NoError(t, a.applyUpdate(worker, agentStateUpdate{
		Status:    cascadeStatusIdle,
		FullyIdle: true,
		MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{
			Indices: []int{0}, Steps: []json.RawMessage{invokeStep}, TotalLength: 1,
		}},
	}, false))
	assert.True(t, worker.closed)
	row, ok := recorder.BackgroundTask("helper-child")
	require.True(t, ok, "helper registered in worker's final frame must still open after worker retires")
	assert.Equal(t, bgtask.StatusRunning, row.Status)
}
