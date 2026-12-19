package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func childLifecycleTestAgent(t *testing.T) (*Agent, *agenttest.Sink, *cascadeState) {
	t.Helper()
	a, sink := testAgent(t)
	child := newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, false)
	child.parent = a.root
	child.childAgentID = "child-agent"
	child.rowOpen = true
	a.cascades[child.id] = child
	child.connectedOnce.Do(func() { close(child.connected) })
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: child.id, ChildAgentID: child.childAgentID, Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning,
	}))
	return a, sink, child
}

func TestAntigravityNativeChildWakeRevivesCompletedRow(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	require.Equal(t, bgtask.StatusSucceeded, row.Status)
	require.False(t, row.EndedAt.IsZero())
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
	row, _ = sink.BackgroundTask(child.id)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.True(t, row.EndedAt.IsZero())
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
	require.NoError(t, a.endTurn(child, agent.MessageCompletionError))
	row, _ = sink.BackgroundTask(child.id)
	assert.Equal(t, bgtask.StatusFailed, row.Status)
	assert.False(t, row.EndedAt.IsZero())
}

func TestAntigravityChildSendReceiptCannotReviveCompletedTurn(t *testing.T) {
	for _, priorRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "first run", true: "later run"}[priorRun], func(t *testing.T) {
			a, sink, child := childLifecycleTestAgent(t)
			if priorRun {
				require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
				require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
			}
			entered := make(chan struct{})
			release, unblock := newTestGate(t)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
				close(entered)
				<-release
				_, _ = w.Write([]byte(`{}`))
			})
			done := make(chan error, 1)
			go func() {
				done <- agenttest.SendChildInput(a, child.id, agent.ChildInput{Content: "finish before the receipt"})
			}()
			receiveTestValue(t, entered)
			require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
			require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
			unblock()
			require.NoError(t, receiveTestValue(t, done))
			row, ok := sink.BackgroundTask(child.id)
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusSucceeded, row.Status)
			assert.False(t, row.EndedAt.IsZero())
			assert.Equal(t, agent.TurnState{}, a.ActiveChildTurnState(child.id))
		})
	}
}

func TestAntigravityInterruptedChildCanCompleteItsNextTurn(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
	require.NoError(t, a.InterruptChild(child.id, agent.StopContext{}))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	require.Equal(t, bgtask.StatusStopped, row.Status)
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
	row, _ = sink.BackgroundTask(child.id)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	assert.False(t, row.EndedAt.IsZero())
}

type delayedChildCreationSink struct {
	agent.ProviderServices
	childSinkCalls atomic.Int32
	entered        chan struct{}
	release        <-chan struct{}
}

type selectedChildCreationSink struct {
	agent.ProviderServices
	calls        []string
	beforeEnsure func(agent.ChildAgentSpec) error
}

func (s *selectedChildCreationSink) EnsureChildAgent(spec agent.ChildAgentSpec) (string, error) {
	s.calls = append(s.calls, spec.ProviderChildKey)
	if s.beforeEnsure != nil {
		if err := s.beforeEnsure(spec); err != nil {
			return "", err
		}
	}
	return s.ProviderServices.EnsureChildAgent(spec)
}

func TestAntigravityChildSetupPreservesSnapshotRecords(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(map[bool]string{false: "refused peer", true: "replaced record"}[replace], func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			a.root.childKeys["first"] = &childKey{role: "First child"}
			a.root.childKeys["second"] = &childKey{role: "Second child"}
			writer := &selectedChildCreationSink{ProviderServices: a.sink}
			a.root.sink = writer
			var selected, other string
			writer.beforeEnsure = func(spec agent.ChildAgentSpec) error {
				if len(writer.calls) != 1 {
					return nil
				}
				selected = spec.ProviderChildKey
				other = "first"
				if selected == other {
					other = "second"
				}
				a.Mu.Lock()
				if replace {
					a.root.childKeys = map[string]*childKey{selected: {role: "Replacement child"}}
				} else {
					a.root.childKeys[other].refused = true
				}
				a.Mu.Unlock()
				return errors.New("temporary child registration failure")
			}
			a.ensureChildren(a.root)
			a.streamWG.Wait()
			require.Equal(t, []string{selected}, writer.calls, "one pass must not reselect a failed or replaced record")
			assert.Nil(t, a.root.childKeys[selected].state)
			assert.NotContains(t, a.cascades, selected)
			assert.Empty(t, sink.BackgroundTasks())
			writer.calls = nil
			writer.beforeEnsure = nil
			if !replace {
				a.root.childKeys[other].refused = false
			}
			a.ensureChildren(a.root)
			a.streamWG.Wait()
			expected := []string{selected}
			if !replace {
				expected = append(expected, other)
			}
			assert.ElementsMatch(t, expected, writer.calls)
			for _, id := range expected {
				require.NotNil(t, a.root.childKeys[id].state)
				assert.Same(t, a.root.childKeys[id].state, a.cascades[id])
				_, ok := sink.BackgroundTask(id)
				assert.True(t, ok)
			}
		})
	}
}

func (s *delayedChildCreationSink) ChildSink(id string) agent.ProviderServices {
	s.childSinkCalls.Add(1)
	return s.ProviderServices.ChildSink(id)
}

func (s *delayedChildCreationSink) EnsureChildAgent(spec agent.ChildAgentSpec) (string, error) {
	s.entered <- struct{}{}
	<-s.release
	childID, err := s.ProviderServices.EnsureChildAgent(spec)
	if err != nil {
		return "", err
	}
	// The production sink creates this row inside EnsureChildAgent.
	if err := s.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: spec.ProviderChildKey, ChildAgentID: childID, Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning,
	}); err != nil {
		return "", err
	}
	return childID, nil
}

func TestAntigravityChildSetupCannotEnterReplacementGeneration(t *testing.T) {
	a, sink := testAgent(t)
	release, unblock := newTestGate(t)
	writer := &delayedChildCreationSink{ProviderServices: a.sink, entered: make(chan struct{}, 1), release: release}
	a.sink, a.root.sink = writer, writer
	retired := a.root
	retired.childKeys["late-child"] = &childKey{role: "Retired child"}
	done := make(chan struct{})
	go func() {
		a.ensureChildren(retired)
		close(done)
	}()
	receiveTestValue(t, writer.entered)
	a.Mu.Lock()
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	unblock()
	receiveTestValue(t, done)
	a.streamWG.Wait()
	a.Mu.Lock()
	assert.NotContains(t, a.cascades, "late-child")
	assert.Equal(t, "replacement", a.root.id)
	a.Mu.Unlock()
	assert.Zero(t, writer.childSinkCalls.Load(), "a retired setup must not create a child sink")
	row, ok := sink.BackgroundTask("late-child")
	require.True(t, ok, "the delayed sink created the old row before returning")
	assert.True(t, row.Status.IsFinished(), "a late-created row must not remain running")
	assert.False(t, row.EndedAt.IsZero())
}

type delayedChildUpsertSink struct {
	agent.ProviderServices
	entered chan struct{}
	release <-chan struct{}
}

func (s *delayedChildUpsertSink) UpsertBackgroundTask(value bgtask.Upsert) error {
	s.entered <- struct{}{}
	<-s.release
	return s.ProviderServices.UpsertBackgroundTask(value)
}
func TestAntigravityLateChildUpsertFinishesRetiredRow(t *testing.T) {
	a, sink := testAgent(t)
	release, unblock := newTestGate(t)
	writer := &delayedChildUpsertSink{ProviderServices: a.sink, entered: make(chan struct{}, 1), release: release}
	a.sink = writer
	retired := a.root
	retired.childKeys["late-child"] = &childKey{role: "Retired child"}
	done := make(chan struct{})
	go func() { a.ensureChildren(retired); close(done) }()
	receiveTestValue(t, writer.entered)
	a.Mu.Lock()
	child := a.cascades["late-child"]
	require.NotNil(t, child)
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	a.closeChildRow(child, bgtask.StatusStopped)
	unblock()
	receiveTestValue(t, done)
	row, ok := sink.BackgroundTask("late-child")
	require.True(t, ok)
	assert.True(t, row.Status.IsFinished())
	assert.False(t, row.EndedAt.IsZero())
}
func TestAntigravityStoredChildInitializationUsesRetiredContext(t *testing.T) {
	a, sink := testAgent(t)
	entered := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	var requests atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.ReadAll(r.Body)
		entered <- struct{}{}
		<-r.Context().Done()
		canceled <- struct{}{}
	})
	parent := a.root
	parent.childKeys["stored-child"] = &childKey{stored: true}
	a.ensureChildren(parent)
	receiveTestValue(t, entered)
	a.Mu.Lock()
	cancel := a.streamCancel
	a.generation++
	a.streamCtx, a.streamCancel = context.WithCancel(context.Background())
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	cancel()
	receiveTestValue(t, canceled)
	done := make(chan struct{})
	go func() { a.streamWG.Wait(); close(done) }()
	receiveTestValue(t, done)
	assert.Equal(t, int32(1), requests.Load())
	assert.Empty(t, transcriptMessages(sink.Child(parent.childKeys["stored-child"].state.childAgentID)))
}

func TestAntigravityChildInputEchoOwnership(t *testing.T) {
	for _, steer := range []bool{false, true} {
		t.Run(map[bool]string{false: "send", true: "steer"}[steer], func(t *testing.T) {
			a, sink, child := childLifecycleTestAgent(t)
			if steer {
				a.beginTurn(child)
			}
			var tags []string
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Tags []string `json:"tags"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				tags = request.Tags
				assert.Contains(t, tags, "leapmux:queue-input")
				raw, _ := json.Marshal(map[string]any{"type": "CORTEX_STEP_TYPE_USER_INPUT", "status": "CORTEX_STEP_STATUS_DONE", "userInput": map[string]any{"userResponse": "same text", "tags": tags}})
				assert.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{raw}), false))
				_, _ = w.Write([]byte(`{}`))
			})
			if steer {
				_, err := a.SteerChildInput(child.id, agent.SteerRequest{Content: "same text"})
				require.NoError(t, err)
			} else {
				require.NoError(t, agenttest.SendChildInput(a, child.id, agent.ChildInput{Content: "same text"}))
			}
			assert.Empty(t, transcriptMessages(sink.Child(child.childAgentID)))
			native := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","userInput":{"userResponse":"same text"}}`)
			for _, index := range []int{1, 1, 2} {
				require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{index}, []json.RawMessage{native}), false))
			}
			assert.Len(t, transcriptMessages(sink.Child(child.childAgentID)), 2)
		})
	}
}
func TestAntigravityVisibleNativeAgentMessagesPersist(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	for index, hidden := range []bool{false, true} {
		raw, _ := json.Marshal(map[string]any{"type": "CORTEX_STEP_TYPE_SYSTEM_MESSAGE", "status": "CORTEX_STEP_STATUS_DONE", "systemMessage": map[string]any{"agentMessage": map[string]any{"id": "message", "sender": "parent", "recipient": "child", "content": "native message", "hideFromUser": hidden}}})
		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{index}, []json.RawMessage{raw}), false))
	}
	messages := transcriptMessages(sink.Child(child.childAgentID))
	require.Len(t, messages, 1)
	assert.Contains(t, string(messages[0].Content), "native message")
	assert.Contains(t, string(messages[0].Content), "parent")
}

func TestAntigravityRetiredFrameStopsAfterDelayedBackgroundWrite(t *testing.T) {
	a, sink := testAgent(t)
	release, unblock := newTestGate(t)
	writer := &delayedChildUpsertSink{ProviderServices: a.sink, entered: make(chan struct{}, 1), release: release}
	retired := a.root
	retired.sink = writer
	var update agentStateUpdate
	require.NoError(t, json.Unmarshal([]byte(`{"status":"CASCADE_RUN_STATUS_RUNNING","backgroundTasksUpdate":{"indices":[0],"totalLength":1,"backgroundTasks":[{"taskSnapshot":{"taskId":"old-shell","stepIndex":2}}]},"contextWindowUsage":{"maxContextTokens":987654,"estimatedTokensUsed":123}}`), &update))
	done := make(chan error, 1)
	go func() { done <- a.applyUpdate(retired, update, false) }()
	receiveTestValue(t, writer.entered)
	a.Mu.Lock()
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	a.closeBackgroundTasks(retired, bgtask.StatusStopped)
	unblock()
	require.NoError(t, receiveTestValue(t, done))
	row, ok := sink.BackgroundTask("old-shell")
	require.True(t, ok)
	assert.True(t, row.Status.IsFinished())
	assert.Empty(t, sink.SessionInfos(), "no later metadata stage may publish after retirement")
}
func TestAntigravityRetiredRootCannotStopReplacement(t *testing.T) {
	a, _ := testAgent(t)
	exited := make(chan struct{})
	close(exited)
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context(), ProcessDone: exited})
	retired := a.root
	a.Mu.Lock()
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	a.stop(retired, false)
	assert.False(t, a.IsStopped())
	assert.Equal(t, "replacement", a.root.id)
	assert.NoError(t, a.streamCtx.Err())
}
func TestAntigravityPendingResetKeepsWorkerOwnership(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	a.sessionSwitching = true
	a.fatalCascade(child, errors.New("native stream failed while starting a cascade"))
	assert.True(t, child.closed)
	assert.Error(t, child.connectErr)
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, row.Status)
}

func TestAntigravityClearCannotInstallAfterConcurrentStop(t *testing.T) {
	a, _ := testAgent(t)
	exited := make(chan struct{})
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context(), ProcessDone: exited})
	stoppedIDs := make(chan string, 2)
	release, unblock := newTestGate(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"replacement"}`))
		case languageServerService + "StreamAgentStateUpdates":
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case languageServerService + "CancelCascadeInvocation":
			_, _ = w.Write([]byte(`{}`))
		case languageServerService + "ForceStopCascadeTree":
			var request struct {
				ConversationID string `json:"conversationId"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			stoppedIDs <- request.ConversationID
			if request.ConversationID == "cascade" {
				<-release
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native method: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	done := make(chan error, 1)
	go func() { _, err := a.ClearContext(); done <- err }()
	assert.Equal(t, "cascade", receiveTestValue(t, stoppedIDs))
	close(exited)
	a.Stop()
	unblock()
	assert.Error(t, receiveTestValue(t, done))
	assert.Equal(t, "replacement", receiveTestValue(t, stoppedIDs))
	assert.Equal(t, "cascade", a.root.id)
	assert.True(t, a.IsStopped())
}

func TestAntigravityReopenCannotResetANewerAttempt(t *testing.T) {
	a, _, child := childLifecycleTestAgent(t)
	completed := make(chan struct{})
	close(completed)
	child.closed = true
	child.streamDone = make(chan struct{})
	connected := child.connected
	a.Mu.Lock()
	reopened, err := a.reopenChildLocked(child, completed)
	a.Mu.Unlock()
	assert.ErrorIs(t, err, agent.ErrChildRouteNotReady)
	assert.False(t, reopened)
	assert.Equal(t, connected, child.connected)
	assert.True(t, child.closed)
}

func TestAntigravityClearTimeoutCompensatesRetiredSetup(t *testing.T) {
	for _, kind := range []string{"child", "shell"} {
		t.Run(kind, func(t *testing.T) {
			a, sink := testAgent(t)
			clock := testutil.NewQuartzMock(t)
			a.clock = clock
			newTimer, stopTimer := testutil.NewTimerTraps(t, clock, antigravityClearTimerTag)
			entered := make(chan struct{}, 1)
			release, unblock := newTestGate(t)
			replacementStream := make(chan struct{}, 1)
			canceledIDs := make(chan string, 4)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if !assert.NoError(t, err) {
					return
				}
				switch r.URL.Path {
				case languageServerService + "StartCascade":
					_, _ = w.Write([]byte(`{"cascadeId":"replacement"}`))
				case languageServerService + "GetSlashCommands", languageServerService + "ForceStopCascadeTree":
					_, _ = w.Write([]byte(`{}`))
				case languageServerService + "CancelCascadeInvocation":
					var request struct {
						CascadeID string `json:"cascadeId"`
					}
					assert.NoError(t, json.Unmarshal(body, &request))
					canceledIDs <- request.CascadeID
					_, _ = w.Write([]byte(`{}`))
				case languageServerService + "StreamAgentStateUpdates":
					_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)))
					w.(http.Flusher).Flush()
					replacementStream <- struct{}{}
					<-r.Context().Done()
				default:
					t.Errorf("unexpected native method: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			retired := a.root
			oldGroup := a.streamWG
			rowKey := "late-" + kind
			var work func(context.Context, *cascadeState)
			if kind == "child" {
				retired.sink = &delayedChildCreationSink{ProviderServices: a.sink, entered: entered, release: release}
				retired.childKeys[rowKey] = &childKey{role: "Retired child"}
				work = func(_ context.Context, state *cascadeState) { a.ensureChildren(state) }
			} else {
				retired.sink = &delayedChildUpsertSink{ProviderServices: a.sink, entered: entered, release: release}
				var update agentStateUpdate
				require.NoError(t, json.Unmarshal([]byte(`{"status":"CASCADE_RUN_STATUS_RUNNING","backgroundTasksUpdate":{"indices":[0],"totalLength":1,"backgroundTasks":[{"taskSnapshot":{"taskId":"late-shell","stepIndex":2}}]},"contextWindowUsage":{"maxContextTokens":777}}`), &update))
				work = func(_ context.Context, state *cascadeState) { assert.NoError(t, a.applyUpdate(state, update, false)) }
			}
			t.Cleanup(func() {
				unblock()
				stopTestStreams(a, oldGroup)
			})
			a.startCascadeWorker(retired, work)
			receiveTestValue(t, entered)
			if kind == "shell" {
				a.Mu.Lock()
				assert.Equal(t, cascadeTurnActive, retired.turnPhase, "RUNNING must be visible before the first blocking effect")
				a.Mu.Unlock()
			}
			cleared := make(chan error, 1)
			go func() { _, err := a.ClearContext(); cleared <- err }()
			ctx := testutil.DeadlineContext(t)
			delay := testutil.WaitForTimer(t, ctx, newTimer)
			testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)
			require.NoError(t, receiveTestValue(t, cleared))
			receiveTestValue(t, replacementStream)
			expected := []string{retired.id}
			if kind == "child" {
				expected = append(expected, rowKey)
			}
			var canceled []string
			for len(canceledIDs) > 0 {
				canceled = append(canceled, <-canceledIDs)
			}
			assert.ElementsMatch(t, expected, canceled)
			unblock()
			finished := make(chan struct{})
			go func() { oldGroup.Wait(); close(finished) }()
			receiveTestValue(t, finished)
			a.Mu.Lock()
			assert.Equal(t, "replacement", a.root.id)
			assert.NotContains(t, a.cascades, rowKey)
			assert.NoError(t, a.streamCtx.Err())
			a.Mu.Unlock()
			row, ok := sink.BackgroundTask(rowKey)
			require.True(t, ok)
			assert.True(t, row.Status.IsFinished())
			assert.False(t, row.EndedAt.IsZero())
			for _, info := range sink.SessionInfos() {
				if usage, ok := info["context_usage"].(map[string]any); ok {
					assert.NotContains(t, usage, "context_window", "the retired frame must not publish its context window")
				}
			}
		})
	}
}
func TestAntigravityConcurrentChildReopenStartsOneAttempt(t *testing.T) {
	a, _, child := childLifecycleTestAgent(t)
	child.closed = true
	child.streamDone = make(chan struct{})
	close(child.streamDone)
	var counts, streams, sends atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if r.URL.Path == languageServerService+"SendUserCascadeMessage" {
			sends.Add(1)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		var request struct {
			InitialStepsPageBounds struct {
				StartIndex int `json:"startIndex"`
			} `json:"initialStepsPageBounds"`
		}
		if !assert.GreaterOrEqual(t, len(body), 5) || !assert.NoError(t, json.Unmarshal(body[5:], &request)) {
			return
		}
		if request.InitialStepsPageBounds.StartIndex == pastEveryStep {
			counts.Add(1)
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":0}}}}`)))
			return
		}
		streams.Add(1)
		_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	t.Cleanup(func() { a.streamCancel(); a.streamWG.Wait() })
	rootStarted := make(chan struct{})
	a.startCascadeWorker(a.root, func(ctx context.Context, _ *cascadeState) { close(rootStarted); <-ctx.Done() })
	receiveTestValue(t, rootStarted)
	start := make(chan struct{})
	results := make(chan error, 8)
	var ready sync.WaitGroup
	ready.Add(8)
	for range 8 {
		go func() {
			ready.Done()
			<-start
			results <- agenttest.SendChildInput(a, child.id, agent.ChildInput{Content: "continue once"})
		}()
	}
	ready.Wait()
	close(start)
	successes := 0
	for range 8 {
		err := receiveTestValue(t, results)
		if err == nil {
			successes++
		} else {
			assert.True(t, errors.Is(err, agent.ErrAgentBusy) || errors.Is(err, agent.ErrChildRouteNotReady), "a competing send must receive a retryable admission refusal: %v", err)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, int32(0), counts.Load())
	assert.Equal(t, int32(1), streams.Load())
	assert.Equal(t, int32(1), sends.Load())
}
func TestAntigravityChildReopenWaitHonorsCancellation(t *testing.T) {
	a, _, child := childLifecycleTestAgent(t)
	child.closed = true
	child.streamDone = make(chan struct{})
	connected := child.connected
	a.streamCancel()
	assert.ErrorIs(t, agenttest.SendChildInput(a, child.id, agent.ChildInput{Content: "do not send"}), agent.ErrChildRouteNotReady)
	assert.Equal(t, connected, child.connected)
	assert.True(t, child.closed)
}

func TestAntigravityClearClosesRemovedShellDuringReconciliation(t *testing.T) {
	a, sink := testAgent(t)
	entered := make(chan struct{}, 1)
	replacementStream := make(chan struct{}, 1)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case languageServerService + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"replacement"}`))
		case languageServerService + "GetCascadeTrajectorySteps":
			entered <- struct{}{}
			<-r.Context().Done()
		case languageServerService + "StreamAgentStateUpdates":
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)))
			w.(http.Flusher).Flush()
			replacementStream <- struct{}{}
			<-r.Context().Done()
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	oldGroup := a.streamWG
	t.Cleanup(func() { stopTestStreams(a, oldGroup) })
	retired := a.root
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "removed-shell", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	retired.background["removed-shell"] = backgroundTask{rowKey: "removed-shell", stepIndex: 2, slot: 0}
	retired.steps[2] = &stepState{status: "CORTEX_STEP_STATUS_RUNNING"}
	a.beginTurn(retired)
	a.startCascadeWorker(retired, func(_ context.Context, state *cascadeState) {
		assert.NoError(t, a.applyBackgroundTasks(state, nil, true))
	})
	receiveTestValue(t, entered)
	_, err := a.ClearContext()
	require.NoError(t, err)
	receiveTestValue(t, replacementStream)
	assert.Empty(t, retired.background)
	assert.Empty(t, retired.closingBackground)
	row, ok := sink.BackgroundTask("removed-shell")
	require.True(t, ok)
	assert.True(t, row.Status.IsFinished())
	assert.False(t, row.EndedAt.IsZero())
}

type retryBackgroundCloseSink struct {
	agent.ProviderServices
	failNext atomic.Bool
	refuse   atomic.Bool
	closed   chan struct{}
}

func (s *retryBackgroundCloseSink) CloseBackgroundTask(key string, status bgtask.Status) error {
	if s.refuse.Load() || s.failNext.Swap(false) {
		return errors.New("registry storage is unavailable")
	}
	if err := s.ProviderServices.CloseBackgroundTask(key, status); err != nil {
		return err
	}
	s.closed <- struct{}{}
	return nil
}
func TestAntigravityBackgroundCloseRecoversWithoutAnotherFrame(t *testing.T) {
	for _, kind := range []string{"shell", "child"} {
		t.Run(kind, func(t *testing.T) {
			clock := testutil.NewQuartzMock(t)
			sink := &agenttest.Sink{}
			queue := sink.OutputQueue()
			queue.ConfigureRetry(t.Context(), clock, nil)
			t.Cleanup(queue.StopRetries)
			newTimer, stopTimer := testutil.NewTimerTraps(t, clock, agent.OutputRetryTimerTag)
			writer := &retryBackgroundCloseSink{ProviderServices: agent.NewProviderServices(sink), closed: make(chan struct{}, 1)}
			writer.failNext.Store(true)
			a := newAgentState(writer, antigravityRPC{}, t.TempDir(), clock)
			t.Cleanup(a.streamCancel)
			a.installRoot("cascade", false)
			task := backgroundTask{rowKey: kind, stepIndex: 2}
			if kind == "shell" {
				require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: task.rowKey, Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
				a.finishBackgroundStep(a.root, task, antigravityStep{Type: "CORTEX_STEP_TYPE_RUN_COMMAND", Status: "CORTEX_STEP_STATUS_DONE"})
			} else {
				require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
					Role:   bgtask.RoleChildTask,
					RowKey: task.rowKey, ChildAgentID: "child-agent", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning}))
				child := newCascadeState(kind, a.sink.ChildSink("child-agent"), a.generation, false)
				child.parent = a.root
				child.rowOpen = true
				a.closeChildRow(child, bgtask.StatusSucceeded)
			}
			require.True(t, queue.HasPending(), "the Worker queue must retain a failed registry close")
			ctx := testutil.DeadlineContext(t)
			delay := testutil.WaitForTimer(t, ctx, newTimer)
			testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)
			receiveTestValue(t, writer.closed)
			queue.StopRetries()
			assert.False(t, queue.HasPending())
			row, ok := sink.BackgroundTask(task.rowKey)
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusSucceeded, row.Status)
			assert.False(t, row.EndedAt.IsZero())
		})
	}
}
func TestAntigravityChildReviveFollowsRetainedClose(t *testing.T) {
	sink := &agenttest.Sink{}
	writer := &retryBackgroundCloseSink{ProviderServices: agent.NewProviderServices(sink), closed: make(chan struct{}, 1)}
	writer.refuse.Store(true)
	a := newAgentState(writer, antigravityRPC{}, t.TempDir(), nil)
	t.Cleanup(a.streamCancel)
	a.installRoot("cascade", false)
	child := newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, false)
	child.parent = a.root
	a.cascades[child.id] = child
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role:   bgtask.RoleChildTask,
		RowKey: child.id, ChildAgentID: "child-agent", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning}))
	queue := sink.OutputQueue()
	queue.Append(agent.OutputWrite{Label: "close the previous child turn", Run: func() error { return writer.CloseBackgroundTask(child.id, bgtask.StatusSucceeded) }})
	require.Error(t, queue.Flush())
	a.beginTurn(child)
	writer.refuse.Store(false)
	require.NoError(t, queue.Flush())
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.True(t, row.EndedAt.IsZero())
}

func installClearTestRPC(t *testing.T, a *Agent) (chan string, chan struct{}) {
	t.Helper()
	canceled := make(chan string, 16)
	opened := make(chan struct{}, 1)
	var subscriptions atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		switch r.URL.Path {
		case languageServerService + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"replacement"}`))
		case languageServerService + "GetSlashCommands", languageServerService + "ForceStopCascadeTree":
			_, _ = w.Write([]byte(`{}`))
		case languageServerService + "CancelCascadeInvocation":
			var request struct {
				CascadeID string `json:"cascadeId"`
			}
			assert.NoError(t, json.Unmarshal(body, &request))
			canceled <- request.CascadeID
			_, _ = w.Write([]byte(`{}`))
		case languageServerService + "StreamAgentStateUpdates":
			if !assert.Equal(t, int32(1), subscriptions.Add(1), "the clear handoff must use the verified subscription") {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)))
			w.(http.Flusher).Flush()
			opened <- struct{}{}
			<-r.Context().Done()
		case languageServerService + "SendUserCascadeMessage":
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native method: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	oldGroup := a.streamWG
	t.Cleanup(func() { stopTestStreams(a, oldGroup) })
	return canceled, opened
}
func TestAntigravityClearCancelsAcceptedInputBeforeRunning(t *testing.T) {
	a, _ := testAgent(t)
	canceled, opened := installClearTestRPC(t, a)
	require.NoError(t, agenttest.SendInput(a, "accepted before a stream update", nil))
	a.Mu.Lock()
	assert.Equal(t, cascadeTurnIdle, a.root.turnPhase)
	assert.True(t, a.root.sendInFlight)
	a.Mu.Unlock()
	_, err := a.ClearContext()
	require.NoError(t, err)
	receiveTestValue(t, opened)
	require.NoError(t, a.waitForRoot(t.Context(), a.root, 30*time.Second))
	require.Len(t, canceled, 1)
	assert.Equal(t, "cascade", <-canceled)
}
func TestAntigravityClearCancelsKnownOwnedIDsOnce(t *testing.T) {
	a, _, child := childLifecycleTestAgent(t)
	a.root.childKeys[child.id] = &childKey{state: child}
	a.root.childKeys["idle-history"] = &childKey{stored: true, idle: true}
	a.root.childKeys["refused"] = &childKey{refused: true}
	a.beginTurn(child)
	canceled, opened := installClearTestRPC(t, a)
	_, err := a.ClearContext()
	require.NoError(t, err)
	receiveTestValue(t, opened)
	var ids []string
	for len(canceled) > 0 {
		ids = append(ids, <-canceled)
	}
	assert.ElementsMatch(t, []string{"cascade", child.id, "idle-history"}, ids)
}

func TestAntigravityStartupWaitsForStoredChildBaselines(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "child", true: "nested child"}[nested], func(t *testing.T) {
			a, _ := testAgent(t)
			root := a.root
			root.stored = true
			pendingID := "child"
			if nested {
				pendingID = "grandchild"
			}
			entered := make(chan struct{}, 1)
			release, unblock := newTestGate(t)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if !assert.NoError(t, err) || !assert.GreaterOrEqual(t, len(body), 5) {
					return
				}
				var request struct {
					ConversationID         string `json:"conversationId"`
					InitialStepsPageBounds struct {
						StartIndex int `json:"startIndex"`
					} `json:"initialStepsPageBounds"`
				}
				if !assert.NoError(t, json.Unmarshal(body[5:], &request)) {
					return
				}
				raw := `{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`
				if request.InitialStepsPageBounds.StartIndex == pastEveryStep {
					if request.ConversationID == pendingID {
						entered <- struct{}{}
						<-release
					}
					raw = `{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":2}}}}`
					_, _ = w.Write(encodeSingleFrame([]byte(raw)))
					return
				}
				if request.ConversationID == root.id {
					raw = `{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true,"subtrajectoryUpdates":{"child":{"status":"CASCADE_RUN_STATUS_IDLE"}}}}`
				} else if request.ConversationID == "child" && nested {
					raw = `{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true,"subtrajectoryUpdates":{"grandchild":{"status":"CASCADE_RUN_STATUS_IDLE"}}}}`
				}
				_, _ = w.Write(encodeSingleFrame([]byte(raw)))
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			})
			t.Cleanup(func() { unblock(); a.streamCancel(); a.streamWG.Wait() })
			a.startCascadeStream(root)
			receiveTestValue(t, entered)
			receiveTestValue(t, root.connected)
			a.Mu.Lock()
			child := a.cascades["child"]
			a.Mu.Unlock()
			if nested {
				receiveTestValue(t, child.connected)
			}
			a.Mu.Lock()
			pending, err := a.pendingStartupCascadeLocked(root)
			a.Mu.Unlock()
			require.NoError(t, err)
			require.NotNil(t, pending)
			assert.Equal(t, pendingID, pending.id, "startup must wait for the stored descendant's replay boundary")
			unblock()
			require.NoError(t, a.waitForRoot(t.Context(), root, 30*time.Second))
		})
	}
}
func TestAntigravityStartupReportsChildInitializationFailure(t *testing.T) {
	a, _ := testAgent(t)
	a.root.connectedOnce.Do(func() { close(a.root.connected) })
	child := newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, true)
	child.parent = a.root
	cause := errors.New("native child history is unavailable")
	child.connectErr = cause
	child.closed = true
	child.connectedOnce.Do(func() { close(child.connected) })
	a.cascades[child.id] = child
	a.root.childKeys[child.id] = &childKey{stored: true, state: child}
	assert.ErrorIs(t, a.waitForRoot(t.Context(), a.root, 30*time.Second), cause)
}
func TestAntigravityReopenPreservesEstablishedReplayBoundary(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	a.closeChildRow(child, bgtask.StatusFailed)
	child.closed = true
	child.stored = true
	child.seenUpdate = true
	child.seededCount = 2
	child.streamDone = make(chan struct{})
	close(child.streamDone)
	var recounts atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		if r.URL.Path == languageServerService+"SendUserCascadeMessage" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		var request struct {
			InitialStepsPageBounds struct {
				StartIndex int `json:"startIndex"`
			} `json:"initialStepsPageBounds"`
		}
		if !assert.GreaterOrEqual(t, len(body), 5) || !assert.NoError(t, json.Unmarshal(body[5:], &request)) {
			return
		}
		if request.InitialStepsPageBounds.StartIndex == pastEveryStep {
			recounts.Add(1)
			_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":4}}}}`)))
			return
		}
		raw := []byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true}}`)
		if request.InitialStepsPageBounds.StartIndex <= 2 {
			raw = []byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE","fullyIdle":true,"mainTrajectoryUpdate":{"stepsUpdate":{"indices":[2,3],"totalLength":4,"steps":[{"type":"CORTEX_STEP_TYPE_SYSTEM_MESSAGE","status":"CORTEX_STEP_STATUS_DONE","systemMessage":{"agentMessage":{"content":"new native peer task"}}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"modifiedResponse":"new child answer"}}]}}}}`)
		}
		_, _ = w.Write(encodeSingleFrame(raw))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	t.Cleanup(func() { a.streamCancel(); a.streamWG.Wait() })
	require.NoError(t, agenttest.SendChildInput(a, child.id, agent.ChildInput{Content: "continue after the peer reply"}))
	assert.Equal(t, int32(0), recounts.Load())
	messages := transcriptMessages(sink.Child(child.childAgentID))
	require.Len(t, messages, 2)
	assert.Contains(t, string(messages[0].Content), "new native peer task")
	assert.Contains(t, string(messages[1].Content), "new child answer")
}
func TestAntigravityFatalChildCancelsNativeWork(t *testing.T) {
	for _, active := range []bool{false, true} {
		t.Run(map[bool]string{false: "idle cache", true: "active turn"}[active], func(t *testing.T) {
			a, _, child := childLifecycleTestAgent(t)
			if active {
				a.beginTurn(child)
			} else {
				a.closeChildRow(child, bgtask.StatusSucceeded)
			}
			canceled := make(chan string, 1)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, languageServerService+"CancelCascadeInvocation", r.URL.Path)
				var request struct {
					CascadeID string `json:"cascadeId"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				canceled <- request.CascadeID
				_, _ = w.Write([]byte(`{}`))
			})
			a.fatalCascade(child, errors.New("native child stream cannot be decoded"))
			require.Len(t, canceled, 1)
			assert.Equal(t, child.id, <-canceled)
			assert.False(t, a.root.closed)
			assert.False(t, a.IsStopped())
			assert.NoError(t, a.streamCtx.Err())
		})
	}
}

func TestAntigravityInterruptChildIdleAndCancelRollback(t *testing.T) {
	t.Parallel()

	t.Run("idle child interrupt closes open tool without latching interrupted onto next turn", func(t *testing.T) {
		t.Parallel()
		a, sink, child := childLifecycleTestAgent(t)
		rpc, _ := fakeAntigravityRPC(t)
		a.rpc = rpc
		childSink := sink.Child(child.childAgentID)
		cmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"cmd-child-idle"}},"runCommand":{"command":"sleep 30"}}`)
		require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{cmd}), false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
		require.Equal(t, cascadeTurnIdle, child.turnPhase)
		require.Empty(t, childSink.ClosedSpans())

		var preserved bool
		require.NoError(t, a.InterruptChild(child.id, agent.StopContext{}.WithPreserveOpenSpans(func() { preserved = true })))
		assert.False(t, child.interrupted, "idle child interrupt must not latch interrupted onto next turn")
		assert.False(t, preserved)
		assert.Contains(t, childSink.ClosedSpans(), "cmd-child-idle")
		assert.Contains(t, childSink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, childSink.ProgressUpdates(), agent.ResetProgress())

		// Next turn on child must complete normally, not as stopped/interrupted.
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning}, false))
		require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
		row, ok := sink.BackgroundTask(child.id)
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	})

	t.Run("idle child interrupt with background task preserves open spans and resets model progress only", func(t *testing.T) {
		t.Parallel()
		a, sink, child := childLifecycleTestAgent(t)
		rpc, _ := fakeAntigravityRPC(t)
		a.rpc = rpc
		childSink := sink.Child(child.childAgentID)
		child.background["child-bg"] = backgroundTask{rowKey: "child-bg", stepIndex: 4}

		var preserved bool
		require.NoError(t, a.InterruptChild(child.id, agent.StopContext{}.WithPreserveOpenSpans(func() { preserved = true })))
		assert.False(t, child.interrupted)
		assert.True(t, preserved)
		assert.NotContains(t, childSink.TurnLifecycle(), "reset_spans")
		assert.NotContains(t, childSink.ProgressUpdates(), agent.ResetProgress())
		assert.Contains(t, childSink.ProgressUpdates(), agent.ResetModelProgress())
	})

	t.Run("failed active child cancel rolls back interrupted flag and respects interruptGen", func(t *testing.T) {
		t.Parallel()
		a, _, child := childLifecycleTestAgent(t)
		var calls atomic.Int32
		firstEntered := make(chan struct{})
		releaseFirst, unblockFirst := newTestGate(t)
		a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, languageServerService+"CancelCascadeInvocation", r.URL.Path)
			if calls.Add(1) == 1 {
				close(firstEntered)
				<-releaseFirst
				http.Error(w, "stale child cancel failed", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		})
		a.beginTurn(child)

		firstErr := make(chan error, 1)
		go func() {
			firstErr <- a.InterruptChild(child.id, agent.StopContext{})
		}()
		receiveTestValue(t, firstEntered)

		require.NoError(t, a.InterruptChild(child.id, agent.StopContext{}))
		unblockFirst()
		require.Error(t, receiveTestValue(t, firstErr))

		a.Mu.Lock()
		interrupted := child.interrupted
		gen := child.interruptGen
		a.Mu.Unlock()
		assert.True(t, interrupted, "stale failed cancel must not roll back a newer child cancel")
		assert.Equal(t, uint64(2), gen)

		// Single failed cancel on a fresh active turn rolls back interrupted to false.
		a2, _, child2 := childLifecycleTestAgent(t)
		a2.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "cancel failed", http.StatusInternalServerError)
		})
		a2.beginTurn(child2)
		require.Error(t, a2.InterruptChild(child2.id, agent.StopContext{}))
		a2.Mu.Lock()
		interrupted2 := child2.interrupted
		a2.Mu.Unlock()
		assert.False(t, interrupted2, "failed active child cancel must roll back child.interrupted")
	})
}

// commandStep is a run_command step of the execution executionID.
func commandStep(status, executionID string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":%q,"metadata":{"executionId":%q,"toolCall":{"id":"command-%s","name":"run_command"}},"runCommand":{"commandLine":"rg -n tabActive"}}`,
		status, executionID, executionID))
}

// commandUpdate is a frame of the cascade status that states one command step
// at index, in the step status, of the execution executionID.
func commandUpdate(cascadeStatus string, index int, stepStatus, executionID string) agentStateUpdate {
	return updateWithSteps(cascadeStatus, []int{index}, []json.RawMessage{commandStep(stepStatus, executionID)})
}

// terminationMetadata is the executor metadata that states the end of the
// execution executionID for the reason that the language server states.
func terminationMetadata(reason, executionID string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"terminationReason":%q,"executionId":%q,"lastStepIdx":0}`, reason, executionID))
}

// idleAfter is the idle frame that ends the execution executionID for the
// reason that the language server states.
func idleAfter(reason, executionID string) agentStateUpdate {
	return agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true, ExecutorMetadata: terminationMetadata(reason, executionID)}
}

// The language server cancels a child cascade itself when the parent kills
// the workflow that started it, or when a stop of the parent cancels the
// tree. The child's row must close as stopped, not as succeeded.
func TestAntigravityChildCanceledByTheRuntimeClosesAsStopped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		frames func() []agentStateUpdate
		status bgtask.Status
	}{
		{
			name: "canceled in the idle frame",
			frames: func() []agentStateUpdate {
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusWaiting, "run-1"),
					func() agentStateUpdate {
						update := idleAfter(executorTerminationUserCanceled, "run-1")
						update.MainTrajectory = commandUpdate("", 0, contracts.AntigravityStepStatusCanceled, "run-1").MainTrajectory
						return update
					}(),
				}
			},
			status: bgtask.StatusStopped,
		},
		{
			name: "canceled before the idle frame",
			frames: func() []agentStateUpdate {
				canceled := commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusCanceled, "run-1")
				canceled.ExecutorMetadata = terminationMetadata(executorTerminationUserCanceled, "run-1")
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusRunning, "run-1"),
					canceled,
					{Status: cascadeStatusIdle, FullyIdle: true},
				}
			},
			status: bgtask.StatusStopped,
		},
		{
			name: "finished normally",
			frames: func() []agentStateUpdate {
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusDone, "run-1"),
					idleAfter("EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL", "run-1"),
				}
			},
			status: bgtask.StatusSucceeded,
		},
		{
			// A cancellation of an earlier execution says nothing about the
			// turn that ends now.
			name: "canceled in another execution",
			frames: func() []agentStateUpdate {
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusDone, "run-2"),
					idleAfter(executorTerminationUserCanceled, "run-1"),
				}
			},
			status: bgtask.StatusSucceeded,
		},
		{
			name: "canceled with no execution",
			frames: func() []agentStateUpdate {
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusDone, "run-1"),
					idleAfter(executorTerminationUserCanceled, ""),
				}
			},
			status: bgtask.StatusSucceeded,
		},
		{
			name: "executor metadata that LeapMux cannot read",
			frames: func() []agentStateUpdate {
				idle := agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true, ExecutorMetadata: json.RawMessage(`{"terminationReason":5,"executionId":["run-1"]}`)}
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusDone, "run-1"),
					idle,
				}
			},
			status: bgtask.StatusSucceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink, child := childLifecycleTestAgent(t)
			for _, frame := range tc.frames() {
				require.NoError(t, a.applyUpdate(child, frame, false))
			}
			row, ok := sink.BackgroundTask(child.id)
			require.True(t, ok)
			assert.Equal(t, tc.status, row.Status)
			assert.False(t, row.EndedAt.IsZero(), "the idle frame closes the row")
			a.Mu.Lock()
			interrupted := child.interrupted
			a.Mu.Unlock()
			assert.False(t, interrupted, "the closed turn leaves no interruption behind")
		})
	}
}

// After a canceled turn, a new turn of the child that ends normally closes as
// succeeded again.
func TestAntigravityChildTurnAfterACancellationSucceeds(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	require.NoError(t, a.applyUpdate(child, commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusRunning, "run-1"), false))
	require.NoError(t, a.applyUpdate(child, idleAfter(executorTerminationUserCanceled, "run-1"), false))
	row, _ := sink.BackgroundTask(child.id)
	require.Equal(t, bgtask.StatusStopped, row.Status)

	require.NoError(t, a.applyUpdate(child, commandUpdate(cascadeStatusRunning, 1, contracts.AntigravityStepStatusDone, "run-2"), false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
	row, _ = sink.BackgroundTask(child.id)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status, "the stale cancellation of run-1 does not reach run-2")
}

// A turn can continue in a new execution after an earlier one ended, as after
// a steer. A cancellation of the earlier execution does not mark the turn
// that the later execution ended.
func TestAntigravityCancellationOfAnEarlierExecutionOfTheTurnIsIgnored(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	canceled := commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusCanceled, "run-1")
	canceled.ExecutorMetadata = terminationMetadata(executorTerminationUserCanceled, "run-1")
	require.NoError(t, a.applyUpdate(child, canceled, false))
	require.NoError(t, a.applyUpdate(child, commandUpdate(cascadeStatusRunning, 1, contracts.AntigravityStepStatusDone, "run-2"), false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestReadExecutorTermination(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want executorTermination
		ok   bool
	}{
		{name: "no metadata", raw: ``},
		{name: "null metadata", raw: `null`},
		{name: "no termination yet", raw: `{"numGeneratorInvocations":1,"lastStepIdx":3}`},
		{name: "a reason of another type", raw: `{"terminationReason":5,"executionId":"run-1"}`},
		{name: "metadata that is not an object", raw: `"canceled"`},
		{
			name: "a canceled execution",
			raw:  `{"terminationReason":"EXECUTOR_TERMINATION_REASON_USER_CANCELED","executionId":"run-1","cascadeConfig":{"plannerConfig":{}}}`,
			want: executorTermination{Reason: executorTerminationUserCanceled, ExecutionID: "run-1"},
			ok:   true,
		},
		{
			name: "a reason with no execution",
			raw:  `{"terminationReason":"EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL"}`,
			want: executorTermination{Reason: "EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL"},
			ok:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := readExecutorTermination(json.RawMessage(tc.raw))
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The latest termination that the language server states wins: a later
// termination of the same execution for another reason withdraws an earlier
// cancellation.
func TestAntigravityLaterTerminationReplacesACancellation(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	require.NoError(t, a.applyUpdate(child, commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusDone, "run-1"), false))
	require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusRunning, ExecutorMetadata: terminationMetadata(executorTerminationUserCanceled, "run-1")}, false))
	require.NoError(t, a.applyUpdate(child, idleAfter("EXECUTOR_TERMINATION_REASON_NO_TOOL_CALL", "run-1"), false))
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// The language server repeats the executor metadata of the latest execution
// on later frames, such as the full state that a reconnect sends. A repeated
// cancellation of a turn that already ended must not mark a step that the
// cascade persists while it is idle.
func TestAntigravityRepeatedCancellationLeavesNoInterruptionBehind(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	require.NoError(t, a.applyUpdate(child, commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusRunning, "run-1"), false))
	require.NoError(t, a.applyUpdate(child, idleAfter(executorTerminationUserCanceled, "run-1"), false))
	row, ok := sink.BackgroundTask(child.id)
	require.True(t, ok)
	require.Equal(t, bgtask.StatusStopped, row.Status)

	require.NoError(t, a.applyUpdate(child, idleAfter(executorTerminationUserCanceled, "run-1"), false))
	require.NoError(t, a.applyUpdate(child, commandUpdate("", 1, contracts.AntigravityStepStatusDone, "run-1"), false))
	a.Mu.Lock()
	interrupted := child.interrupted
	a.Mu.Unlock()
	assert.False(t, interrupted, "an idle cascade holds no interruption")
	message, ok := messageWithKey(sink.Child(child.childAgentID), stepMessageKey(child.id, 1))
	require.True(t, ok, "the step that finished while idle is persisted")
	assert.Equal(t, agent.MessageCompletionComplete, message.Completion)
}

// A root whose last turn the language server canceled can still finish a
// background step while it is idle. A repeated cancellation frame must not
// mark that step as interrupted.
func TestAntigravityRepeatedCancellationLeavesABackgroundStepComplete(t *testing.T) {
	a, sink := testAgent(t)
	running := commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusRunning, "run-1")
	running.BackgroundTasks = shellTaskPatch(t, "cascade/task-0", 0)
	feedUpdate(t, a, running)
	feedUpdate(t, a, idleAfter(executorTerminationUserCanceled, "run-1"))
	feedUpdate(t, a, idleAfter(executorTerminationUserCanceled, "run-1"))
	finished := commandUpdate("", 0, contracts.AntigravityStepStatusDone, "run-1")
	finished.BackgroundTasks = &backgroundTasksPatch{TotalLength: 0}
	feedUpdate(t, a, finished)
	message, ok := messageWithKey(sink, stepMessageKey("cascade", 0))
	require.True(t, ok, "the finished background step is persisted")
	assert.Equal(t, agent.MessageCompletionComplete, message.Completion)
}

// A turn can end canceled before the language server states any step of the
// canceled execution, as when the parent kills a workflow whose agent has not
// started its first step yet. No step contradicts the cancellation, so the
// child's row closes as stopped.
func TestAntigravityCancellationWithoutAStepOfTheExecutionClosesAsStopped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		frames func(child *cascadeState) []agentStateUpdate
	}{
		{
			name: "no step in the turn",
			frames: func(*cascadeState) []agentStateUpdate {
				return []agentStateUpdate{{Status: cascadeStatusRunning}, idleAfter(executorTerminationUserCanceled, "run-1")}
			},
		},
		{
			name: "every step below the resume point",
			frames: func(child *cascadeState) []agentStateUpdate {
				child.seededCount = 1
				return []agentStateUpdate{
					commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusRunning, "run-1"),
					idleAfter(executorTerminationUserCanceled, "run-1"),
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink, child := childLifecycleTestAgent(t)
			for _, frame := range tc.frames(child) {
				require.NoError(t, a.applyUpdate(child, frame, false))
			}
			row, ok := sink.BackgroundTask(child.id)
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusStopped, row.Status)
		})
	}
}

// messageWithKey returns the last message that the sink recorded for the
// idempotency key.
func messageWithKey(sink *agenttest.Sink, key string) (agenttest.Message, bool) {
	messages := sink.Messages()
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].IdempotencyKey == key {
			return messages[index], true
		}
	}
	return agenttest.Message{}, false
}

// shellTaskPatch is a background-task patch that lists one run_command task
// of the step at stepIndex.
func shellTaskPatch(t *testing.T, taskID string, stepIndex int) *backgroundTasksPatch {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"indices": []int{0}, "totalLength": 1,
		"backgroundTasks": []any{map[string]any{"taskSnapshot": map[string]any{
			"taskId": taskID, "toolName": contracts.AntigravityToolRunCommand, "description": "sleep 30",
			"stepIndex": stepIndex, "logUri": "file:///tmp/" + stepMessageKey("task", stepIndex) + ".log",
		}}},
	})
	require.NoError(t, err)
	var patch backgroundTasksPatch
	require.NoError(t, json.Unmarshal(raw, &patch))
	return &patch
}

// stopTestStreams ends the agent's current streams and waits for them, and
// then waits for each stream group that the agent retired before. Register it
// after the test language server (testAntigravityRPC): cleanups run last
// first, and the server's close waits for each stream handler that is still
// open.
func stopTestStreams(a *Agent, retired ...*sync.WaitGroup) {
	a.Mu.Lock()
	cancel, group := a.streamCancel, a.streamWG
	a.Mu.Unlock()
	cancel()
	group.Wait()
	for _, wait := range retired {
		wait.Wait()
	}
}
