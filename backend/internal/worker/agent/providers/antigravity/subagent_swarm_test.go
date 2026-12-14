package antigravity

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The group of the swarm that the test root ("cascade") coordinates.
var testSwarmGroup = swarmGroupKey("cascade")

// swarmStep is a swarm step with the arguments, in the shape that agy 1.5.14
// writes: one agent card for each card, beside the brief.
func swarmStep(status, callID string, args map[string]any, cards ...agentCard) json.RawMessage {
	argumentsJSON, _ := json.Marshal(args)
	return swarmStepWithArguments(status, callID, string(argumentsJSON), cards...)
}

// swarmStepWithArguments is a swarm step whose argumentsJson is the text as
// it stands, readable or not.
func swarmStepWithArguments(status, callID, argumentsJSON string, cards ...agentCard) json.RawMessage {
	step := map[string]any{
		"type": contracts.AntigravityStepTypeGeneric, "status": status,
		"metadata": map[string]any{"toolCall": map[string]any{"id": callID, "name": contracts.AntigravityToolSwarm, "argumentsJson": argumentsJSON}},
	}
	if len(cards) > 0 {
		blocks := []any{}
		for _, card := range cards {
			blocks = append(blocks, map[string]any{"agent": map[string]any{"conversationId": card.ConversationID, "title": card.Title, "subtitle": "gemini-3.8-flash-high"}})
		}
		blocks = append(blocks, map[string]any{"markdown": "> Own src/parser.rs."})
		step["generic"] = map[string]any{"result": map[string]any{"stepRenderInfo": map[string]any{"titlePrefix": "Spawned", "contentBlocks": blocks}}}
	}
	raw, _ := json.Marshal(step)
	return raw
}

func swarmAddStep(status, callID string, cards ...agentCard) json.RawMessage {
	name := ""
	if len(cards) > 0 {
		name = cards[0].Title
	}
	return swarmStep(status, callID, map[string]any{"action": contracts.AntigravitySwarmActionAdd, "name": name, "brief": "Own src/parser.rs."}, cards...)
}

func swarmTitleStep(status, callID, title string) json.RawMessage {
	return swarmStep(status, callID, map[string]any{"action": contracts.AntigravitySwarmActionTitle, "title": title})
}

func swarmKillStep(status, callID string, cards ...agentCard) json.RawMessage {
	return swarmStep(status, callID, map[string]any{"action": contracts.AntigravitySwarmActionKill, "name": cards[0].Title}, cards...)
}

// applySteps feeds the steps to the cascade from index on, in one running
// frame.
func applySteps(t *testing.T, a *Agent, state *cascadeState, index int, steps ...json.RawMessage) {
	t.Helper()
	indices := make([]int, len(steps))
	for position := range steps {
		indices[position] = index + position
	}
	require.NoError(t, a.applyUpdate(state, updateWithSteps(cascadeStatusRunning, indices, steps), false))
}

// openedCascade returns the installed cascade of the child id.
func openedCascade(t *testing.T, a *Agent, id string) *cascadeState {
	t.Helper()
	a.Mu.Lock()
	defer a.Mu.Unlock()
	state := a.cascades[id]
	require.NotNil(t, state, "the cascade %s is installed", id)
	return state
}

var (
	prober  = agentCard{ConversationID: "worker-prober", Title: "prober"}
	checker = agentCard{ConversationID: "worker-checker", Title: "checker"}
	helper  = agentCard{ConversationID: "worker-helper", Title: "helper"}
)

// A swarm add step states its worker only in an agent card. The card opens a
// child agent with a row in the swarm's group, linked to the call that added
// it, or nothing streams the worker and its first command never runs.
func TestAntigravitySwarmAddOpensAGroupedChild(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))

	row, ok := sink.BackgroundTask(prober.ConversationID)
	require.True(t, ok)
	assert.Equal(t, bgtask.KindSubagent, row.Kind)
	assert.Equal(t, "prober", row.Title)
	assert.Equal(t, testSwarmGroup, row.GroupKey)
	assert.Equal(t, "Swarm", row.GroupLabel, "a swarm with no title is headed by its kind")
	span, err := sink.ChildSpawnSpan(row.ChildAgentID)
	require.NoError(t, err)
	assert.Equal(t, "add-call", span)
	worker := openedCascade(t, a, prober.ConversationID)
	assert.Same(t, a.root, worker.parent)
	a.Mu.Lock()
	record := a.root.childKeys[prober.ConversationID]
	assert.Equal(t, childSwarmWorker, record.kind)
	a.Mu.Unlock()
}

// Only a finished title step titles the swarm, and a title of whitespace only
// leaves the heading "Swarm".
func TestAntigravitySwarmTitleBeforeTheFirstWorker(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		titles    []json.RawMessage
		wantLabel string
		relabels  []agenttest.GroupRelabel
	}{
		{
			name:      "finished",
			titles:    []json.RawMessage{swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "the parser rewrite")},
			wantLabel: "the parser rewrite",
			relabels:  []agenttest.GroupRelabel{{GroupKey: testSwarmGroup, Label: "the parser rewrite"}},
		},
		{
			name:      "whitespace only",
			titles:    []json.RawMessage{swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "  \t ")},
			wantLabel: "Swarm",
		},
		{
			// The registry would store a title of invisible characters empty,
			// so it titles nothing, and the group keeps its fallback heading.
			name:      "invisible characters only",
			titles:    []json.RawMessage{swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "\u200b\u2060")},
			wantLabel: "Swarm",
		},
		{
			name: "running, then failed",
			titles: []json.RawMessage{
				swarmTitleStep(contracts.AntigravityStepStatusRunning, "title-call", "the parser rewrite"),
				swarmTitleStep(contracts.AntigravityStepStatusError, "title-call", "the parser rewrite"),
			},
			wantLabel: "Swarm",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			for _, title := range scenario.titles {
				applySteps(t, a, a.root, 0, title)
			}
			applySteps(t, a, a.root, 1, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
			row, ok := sink.BackgroundTask(prober.ConversationID)
			require.True(t, ok)
			assert.Equal(t, scenario.wantLabel, row.GroupLabel)
			assert.Equal(t, scenario.relabels, sink.GroupRelabels())
		})
	}
}

// A title after the workers joined heads the group with one registry write, a
// worker's helper included, and the row of a worker that opens later takes the
// latest title.
func TestAntigravitySwarmTitleRelabelsTheGroup(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	worker := openedCascade(t, a, prober.ConversationID)
	applySteps(t, a, worker, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper))

	applySteps(t, a, a.root, 1, swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "the parser rewrite"))
	applySteps(t, a, a.root, 2, swarmTitleStep(contracts.AntigravityStepStatusDone, "retitle-call", "  the lexer rewrite "))

	assert.Equal(t, []agenttest.GroupRelabel{
		{GroupKey: testSwarmGroup, Label: "the parser rewrite"},
		{GroupKey: testSwarmGroup, Label: "the lexer rewrite"},
	}, sink.GroupRelabels(), "each title relabels the group once")
	applySteps(t, a, a.root, 3, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call-2", checker))
	for _, id := range []string{prober.ConversationID, helper.ConversationID, checker.ConversationID} {
		row, ok := sink.BackgroundTask(id)
		require.True(t, ok)
		assert.Equal(t, "the lexer rewrite", row.GroupLabel, id)
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "the lexer rewrite", a.root.swarmTitle)
	assert.Empty(t, worker.swarmTitle, "only the coordinator holds the title")
}

// A swarm add with n workers states one card for each, and the registry lists
// the workers in card order.
func TestAntigravitySwarmAddOpensEachCardInOrder(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober, checker))
	keys, err := sink.ListBackgroundTaskGroupRowKeys(testSwarmGroup)
	require.NoError(t, err)
	assert.Equal(t, []string{prober.ConversationID, checker.ConversationID}, keys)
	first, _ := sink.BackgroundTask(prober.ConversationID)
	second, _ := sink.BackgroundTask(checker.ConversationID)
	assert.NotEqual(t, first.ChildAgentID, second.ChildAgentID)
}

// A running frame of the add step already states its card, and the finished
// frame repeats it. The worker opens once: the running frame sets it up and
// links its spawn span, and the finished frame calls the sink no more.
func TestAntigravitySwarmAddFramesOpenTheWorkerOnce(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	writer := &selectedChildCreationSink{ProviderServices: a.root.sink}
	a.root.sink = writer
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusRunning, "add-call", prober))
	assert.Equal(t, []string{prober.ConversationID, prober.ConversationID}, writer.calls, "the setup and the spawn span link")
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	assert.Len(t, writer.calls, 2, "the finished frame opens nothing")
	assert.Len(t, sink.BackgroundTasks(), 1)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Len(t, a.cascades, 2)
}

// A worker's turn holds no finish step, unlike a workflow agent's, so its
// row closes as succeeded although it sits in a group.
func TestAntigravitySwarmWorkerTurnWithoutFinishSucceeds(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	worker := openedCascade(t, a, prober.ConversationID)
	require.NoError(t, a.applyUpdate(worker, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "The worker posted its report."),
	}), false))
	require.NoError(t, a.applyUpdate(worker, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
	row, ok := sink.BackgroundTask(prober.ConversationID)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// blockedChildSetupSink holds its first EnsureChildAgent until the test
// releases it, so the setup holds childSetupMu for as long as the test wants.
// A later call, such as the span link of the same frame, passes through.
type blockedChildSetupSink struct {
	agent.ProviderServices
	entered chan struct{}
	release <-chan struct{}
	blocked atomic.Bool
}

func (s *blockedChildSetupSink) EnsureChildAgent(spec agent.ChildAgentSpec) (string, error) {
	if s.blocked.CompareAndSwap(false, true) {
		s.entered <- struct{}{}
		<-s.release
	}
	return s.ProviderServices.EnsureChildAgent(spec)
}

// ensureOneChild copies a record's label, sets the child up, and writes the
// row with the copy, all under childSetupMu. A title or a kill that the
// coordinator applies meanwhile waits for the setup: otherwise the row would
// keep the old label, and a killed helper would stream.
//
// The setup holds the mutex while the test holds it, and the first caller
// that waits for the mutex records what the swarm looked like then. Only a
// title or a kill that waits for the setup leaves the swarm untouched at that
// moment: one that skipped the mutex has already acted, and the coordinator's
// frame waits later, when it links its children's spans.
func TestAntigravitySwarmTitleAndKillWaitForAChildSetup(t *testing.T) {
	for _, scenario := range []struct {
		name string
		step json.RawMessage
		// untouched reports, under a.Mu, that the title or the kill has not
		// acted yet.
		untouched func(a *Agent, sink *agenttest.Sink, worker *cascadeState) bool
		check     func(t *testing.T, a *Agent, sink *agenttest.Sink, worker *cascadeState)
	}{
		{
			name: "title",
			step: swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "the parser rewrite"),
			untouched: func(_ *Agent, sink *agenttest.Sink, _ *cascadeState) bool {
				return len(sink.GroupRelabels()) == 0
			},
			check: func(t *testing.T, _ *Agent, sink *agenttest.Sink, _ *cascadeState) {
				row, ok := sink.BackgroundTask(helper.ConversationID)
				require.True(t, ok)
				assert.Equal(t, "the parser rewrite", row.GroupLabel)
			},
		},
		{
			name: "kill",
			step: swarmKillStep(contracts.AntigravityStepStatusDone, "kill-call", helper),
			untouched: func(a *Agent, _ *agenttest.Sink, worker *cascadeState) bool {
				a.Mu.Lock()
				defer a.Mu.Unlock()
				return !worker.childKeys[helper.ConversationID].killed
			},
			check: func(t *testing.T, a *Agent, sink *agenttest.Sink, worker *cascadeState) {
				row, ok := sink.BackgroundTask(helper.ConversationID)
				require.True(t, ok)
				assert.Equal(t, bgtask.StatusStopped, row.Status)
				helperState := openedCascade(t, a, helper.ConversationID)
				a.Mu.Lock()
				defer a.Mu.Unlock()
				assert.True(t, helperState.closed, "the killed helper holds no stream")
				assert.True(t, worker.childKeys[helper.ConversationID].killed)
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
			worker := openedCascade(t, a, prober.ConversationID)
			release, unblock := newTestGate(t)
			writer := &blockedChildSetupSink{ProviderServices: worker.sink, entered: make(chan struct{}, 1), release: release}
			worker.sink = writer
			setupDone := make(chan error, 1)
			go func() {
				setupDone <- a.applyUpdate(worker, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
					swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper),
				}), false)
			}()
			receiveTestValue(t, writer.entered)
			firstWait := make(chan bool, 1)
			hook := func() {
				select {
				case firstWait <- scenario.untouched(a, sink, worker):
				default:
				}
			}
			a.childSetupMu.onWait.Store(&hook)
			coordinatorDone := make(chan error, 1)
			go func() {
				coordinatorDone <- a.applyUpdate(a.root, updateWithSteps(cascadeStatusRunning, []int{1}, []json.RawMessage{scenario.step}), false)
			}()

			assert.True(t, receiveTestValue(t, firstWait), "the %s waits for the child setup before it acts", scenario.name)
			unblock()
			require.NoError(t, receiveTestValue(t, setupDone))
			require.NoError(t, receiveTestValue(t, coordinatorDone))
			scenario.check(t, a, sink, worker)
		})
	}
}

// A finished kill retires each worker that its cards state:
//
//   - An idle worker closes at once and keeps a finished row.
//   - A worker in a turn retires at its idle frame, which closes its row as
//     stopped.
//   - An idle worker whose row is still open, as one that stated no frame yet,
//     has its row closed as stopped.
func TestAntigravitySwarmKillRetiresTheWorker(t *testing.T) {
	canceled := json.RawMessage(`{"terminationReason":"` + executorTerminationUserCanceled + `","executionId":"worker-turn"}`)
	for _, scenario := range []struct {
		name    string
		prepare func(t *testing.T, a *Agent, worker *cascadeState)
		finish  func(t *testing.T, a *Agent, worker *cascadeState)
		status  bgtask.Status
	}{
		{
			name: "idle, finished",
			prepare: func(t *testing.T, a *Agent, worker *cascadeState) {
				require.NoError(t, a.applyUpdate(worker, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true}, false))
			},
			status: bgtask.StatusSucceeded,
		},
		{
			name: "in a turn",
			prepare: func(_ *testing.T, a *Agent, worker *cascadeState) {
				a.beginTurn(worker)
			},
			finish: func(t *testing.T, a *Agent, worker *cascadeState) {
				a.Mu.Lock()
				assert.False(t, worker.closed, "a worker in a turn retires at its idle frame")
				assert.True(t, worker.retireAtIdle)
				a.Mu.Unlock()
				require.NoError(t, a.applyUpdate(worker, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true, ExecutorMetadata: canceled}, false))
			},
			status: bgtask.StatusStopped,
		},
		{
			name:    "idle, with no frame",
			prepare: func(*testing.T, *Agent, *cascadeState) {},
			status:  bgtask.StatusStopped,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
			worker := openedCascade(t, a, prober.ConversationID)
			scenario.prepare(t, a, worker)
			applySteps(t, a, a.root, 1, swarmKillStep(contracts.AntigravityStepStatusDone, "kill-call", prober))
			if scenario.finish != nil {
				scenario.finish(t, a, worker)
			}
			row, ok := sink.BackgroundTask(prober.ConversationID)
			require.True(t, ok)
			assert.Equal(t, scenario.status, row.Status)
			assert.Len(t, sink.BackgroundTasks(), 1, "a kill card opens nothing")
			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.True(t, worker.closed)
			assert.True(t, a.root.childKeys[prober.ConversationID].killed)
			assert.Len(t, a.root.childKeys, 1)
		})
	}
}

// A kill that has not finished, or that the language server canceled, ended
// no worker.
func TestAntigravitySwarmUnfinishedKillRetiresNothing(t *testing.T) {
	for _, status := range []string{contracts.AntigravityStepStatusRunning, contracts.AntigravityStepStatusCanceled} {
		t.Run(status, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
			worker := openedCascade(t, a, prober.ConversationID)
			applySteps(t, a, a.root, 1, swarmKillStep(status, "kill-call", prober))
			row, _ := sink.BackgroundTask(prober.ConversationID)
			assert.Equal(t, bgtask.StatusRunning, row.Status)
			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.False(t, worker.closed)
			assert.False(t, a.root.childKeys[prober.ConversationID].killed)
		})
	}
}

// A helper that a worker added is the worker's child. The coordinator's kill
// finds it there, and links nothing of its own.
func TestAntigravitySwarmKillOfAWorkersHelper(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	coordinatorWriter := &selectedChildCreationSink{ProviderServices: a.root.sink}
	a.root.sink = coordinatorWriter
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	worker := openedCascade(t, a, prober.ConversationID)
	workerWriter := &selectedChildCreationSink{ProviderServices: worker.sink}
	worker.sink = workerWriter
	applySteps(t, a, worker, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper))
	helperState := openedCascade(t, a, helper.ConversationID)
	callsBefore := len(coordinatorWriter.calls) + len(workerWriter.calls)

	applySteps(t, a, a.root, 1, swarmKillStep(contracts.AntigravityStepStatusDone, "kill-call", helper))

	assert.Equal(t, callsBefore, len(coordinatorWriter.calls)+len(workerWriter.calls), "the kill opens no child")
	row, _ := sink.BackgroundTask(helper.ConversationID)
	assert.Equal(t, bgtask.StatusStopped, row.Status)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.True(t, helperState.closed)
	assert.False(t, worker.closed, "the kill of the helper leaves its parent")
	assert.NotContains(t, a.root.childKeys, helper.ConversationID)
}

// A worker killed before it opened never opens.
func TestAntigravitySwarmKillBeforeTheWorkerOpens(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	a.Mu.Lock()
	a.root.childKeys[prober.ConversationID] = &childKey{role: "prober", kind: childSwarmWorker, groupKey: testSwarmGroup}
	a.Mu.Unlock()
	applySteps(t, a, a.root, 0, swarmKillStep(contracts.AntigravityStepStatusDone, "kill-call", prober))
	a.ensureChildren(a.root)
	assert.Empty(t, sink.BackgroundTasks())
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.True(t, a.root.childKeys[prober.ConversationID].killed)
	assert.Nil(t, a.root.childKeys[prober.ConversationID].state)
	assert.NotContains(t, a.cascades, prober.ConversationID)
}

// A worker that the coordinator killed mid-turn can add a helper in its last
// frame. The helper outlives the worker, so it opens before the worker
// retires.
func TestAntigravitySwarmKilledWorkerOpensItsLastHelper(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	worker := openedCascade(t, a, prober.ConversationID)
	a.beginTurn(worker)
	applySteps(t, a, a.root, 1, swarmKillStep(contracts.AntigravityStepStatusDone, "kill-call", prober))
	last := updateWithSteps(cascadeStatusIdle, []int{0}, []json.RawMessage{
		swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper),
	})
	last.ExecutorMetadata = json.RawMessage(`{"terminationReason":"` + executorTerminationUserCanceled + `","executionId":"worker-turn"}`)
	require.NoError(t, a.applyUpdate(worker, last, false))

	helperState := openedCascade(t, a, helper.ConversationID)
	_, ok := sink.BackgroundTask(helper.ConversationID)
	assert.True(t, ok)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.True(t, worker.closed)
	assert.False(t, helperState.closed, "the helper streams")
	assert.Same(t, worker, helperState.parent)
}

// turnEndSink runs atTurnEnd once, right after the cascade publishes the end
// of its turn: the cascade is idle, and its frame has not yet opened the
// children that it registered.
type turnEndSink struct {
	agent.ProviderServices
	atTurnEnd func()
}

func (s *turnEndSink) SetTurnState(state agent.TurnState, seq uint64) {
	s.ProviderServices.SetTurnState(state, seq)
	if hook := s.atTurnEnd; hook != nil && !state.Active {
		s.atTurnEnd = nil
		hook()
	}
}

// The coordinator's kill can also land after the worker's last frame ended
// its turn and before that frame opened the children that it registered. The
// kill then retires the idle worker at once, and the worker still opens the
// helper of its last frame.
func TestAntigravitySwarmKillAfterTheWorkersTurnEndOpensItsLastHelper(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	worker := openedCascade(t, a, prober.ConversationID)
	a.beginTurn(worker)
	killed := false
	worker.sink = &turnEndSink{ProviderServices: worker.sink, atTurnEnd: func() {
		applySteps(t, a, a.root, 1, swarmKillStep(contracts.AntigravityStepStatusDone, "kill-call", prober))
		killed = true
	}}
	require.NoError(t, a.applyUpdate(worker, updateWithSteps(cascadeStatusIdle, []int{0}, []json.RawMessage{
		swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper),
	}), false))
	require.True(t, killed, "the kill landed at the worker's turn end")

	helperState := openedCascade(t, a, helper.ConversationID)
	row, ok := sink.BackgroundTask(helper.ConversationID)
	require.True(t, ok)
	assert.Equal(t, testSwarmGroup, row.GroupKey)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.True(t, worker.closed, "the kill retired the idle worker")
	assert.True(t, a.root.childKeys[prober.ConversationID].killed)
	assert.False(t, helperState.closed, "the helper streams")
	assert.Same(t, worker, helperState.parent)
}

// A parent whose stream failed opens none of the children that it registered,
// unlike a parent that retired: nothing follows the failed parent's work.
func TestAntigravitySwarmFailedWorkerOpensNoHelper(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	worker := openedCascade(t, a, prober.ConversationID)
	a.Mu.Lock()
	worker.childKeys[helper.ConversationID] = &childKey{role: "helper", kind: childSwarmWorker, groupKey: testSwarmGroup}
	a.Mu.Unlock()
	a.fatalCascade(worker, errors.New("the worker stream was lost"))

	a.ensureChildren(worker)

	_, ok := sink.BackgroundTask(helper.ConversationID)
	assert.False(t, ok, "the failed worker opens no row for its helper")
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.NotContains(t, a.cascades, helper.ConversationID)
}

// No card, and no unreadable swarm step, registers a child.
func TestAntigravitySwarmStepsThatRegisterNothing(t *testing.T) {
	for _, scenario := range []struct {
		name string
		step json.RawMessage
	}{
		{name: "the cascade's own card", step: swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", agentCard{ConversationID: "cascade", Title: "self"})},
		{name: "a status", step: swarmStep(contracts.AntigravityStepStatusDone, "status-call", map[string]any{"action": "status"})},
		{name: "unreadable arguments", step: swarmStepWithArguments(contracts.AntigravityStepStatusDone, "add-call", "not json", prober)},
		{name: "an action that is not a string", step: swarmStep(contracts.AntigravityStepStatusDone, "add-call", map[string]any{"action": 7}, prober)},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			applySteps(t, a, a.root, 0, scenario.step)
			assert.Empty(t, sink.BackgroundTasks())
			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.Empty(t, a.root.childKeys)
		})
	}
}

// A worker can add a helper. The helper is the worker's child, and it joins
// the coordinator's swarm under the coordinator's title.
func TestAntigravitySwarmWorkerAddsAHelperToItsSwarm(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	applySteps(t, a, a.root, 0,
		swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "the parser rewrite"),
		swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober),
	)
	worker := openedCascade(t, a, prober.ConversationID)
	applySteps(t, a, worker, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper))

	row, ok := sink.BackgroundTask(helper.ConversationID)
	require.True(t, ok)
	assert.Equal(t, testSwarmGroup, row.GroupKey)
	assert.Equal(t, "the parser rewrite", row.GroupLabel)
	span, err := sink.Child(worker.childAgentID).ChildSpawnSpan(row.ChildAgentID)
	require.NoError(t, err)
	assert.Equal(t, "helper-call", span)
	helperState := openedCascade(t, a, helper.ConversationID)
	assert.Same(t, worker, helperState.parent)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.NotContains(t, a.root.childKeys, helper.ConversationID)
}

// summaryServer is a language server after a restart: it answers a step read
// of any cascade with no steps, and the cascade summaries from summaries. The
// first summaryFailures summary reads fail.
type summaryServer struct {
	t               *testing.T
	summaries       string
	summaryFailures int
	failStepReads   map[string]bool
	// onLoad, when set, runs at each load, before the server answers it.
	onLoad func()

	mu    sync.Mutex
	calls []string
}

func (s *summaryServer) handle(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if !assert.NoError(s.t, err) {
		return
	}
	switch r.URL.Path {
	case languageServerService + "GetCascadeTrajectorySteps":
		var request struct {
			CascadeID  string `json:"cascadeId"`
			StepOffset int    `json:"stepOffset"`
		}
		assert.NoError(s.t, json.Unmarshal(body, &request))
		assert.Equal(s.t, pastEveryStep, request.StepOffset, "the load reads no step")
		s.record("steps " + request.CascadeID)
		if s.onLoad != nil {
			s.onLoad()
		}
		if s.failStepReads[request.CascadeID] {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"not loaded"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	case languageServerService + "GetAllCascadeTrajectories":
		s.record("summaries")
		s.mu.Lock()
		fail := s.summaryFailures > 0
		if fail {
			s.summaryFailures--
		}
		s.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"busy"}`))
			return
		}
		_, _ = w.Write([]byte(s.summaries))
	default:
		s.t.Errorf("unexpected native method: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *summaryServer) record(call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
}

func (s *summaryServer) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// cascadeSummaryJSON is one summary in the shape of GetAllCascadeTrajectories
// on agy 1.5.14. An empty typeName states no subagent spec.
func cascadeSummaryJSON(parent, typeName string, killed bool) map[string]any {
	metadata := map[string]any{"rootConversationId": "cascade", "createdAt": "2026-12-03T11:02:24.708256Z"}
	if parent != "" {
		metadata["parentConversationId"] = parent
	}
	if typeName != "" {
		metadata["subagentSpec"] = map[string]any{"typeName": typeName, "role": "Swarm Worker (probe)"}
	}
	return map[string]any{
		"status": cascadeStatusIdle, "stepCount": 3, "trajectoryMetadata": metadata, "killed": killed,
	}
}

// The stored swarm of the resume scenario: worker A with helper A1, worker K
// that a kill ended mid-turn with a live helper K1, a child of the root that
// is no worker, and a worker of another root.
const restartSwarmTitle = "the parser rewrite"

func restartSummaries(t *testing.T) string {
	return restartSummariesKilled(t, false)
}

// restartSummariesKilled is restartSummaries; with killAll, a kill ended every
// worker of the swarm.
func restartSummariesKilled(t *testing.T, killAll bool) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"trajectorySummaries": map[string]any{
		"cascade":      cascadeSummaryJSON("", "", false),
		"worker-a":     cascadeSummaryJSON("cascade", antigravitySwarmWorkerType, killAll),
		"worker-a1":    cascadeSummaryJSON("worker-a", antigravitySwarmWorkerType, killAll),
		"worker-k":     cascadeSummaryJSON("cascade", antigravitySwarmWorkerType, true),
		"worker-k1":    cascadeSummaryJSON("worker-k", antigravitySwarmWorkerType, killAll),
		"subagent-n":   cascadeSummaryJSON("cascade", "research", false),
		"other-root":   cascadeSummaryJSON("", "", false),
		"worker-other": cascadeSummaryJSON("other-root", antigravitySwarmWorkerType, false),
		"unreadable":   "not a summary",
	}})
	require.NoError(t, err)
	return string(raw)
}

// registerStoredSwarm records the rows that a Worker before the restart
// wrote for the stored swarm and for the other children of the scenario.
func registerStoredSwarm(t *testing.T, a *Agent, sink *agenttest.Sink) {
	t.Helper()
	for _, key := range []string{"worker-a", "worker-a1", "worker-k", "worker-k1"} {
		registerStoredChild(t, a, sink, key, bgtask.StatusSucceeded)
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: key, Kind: bgtask.KindSubagent, GroupKey: testSwarmGroup, GroupLabel: restartSwarmTitle, Status: bgtask.StatusSucceeded}))
	}
	registerStoredChild(t, a, sink, "subagent-n", bgtask.StatusSucceeded)
	registerStoredChild(t, a, sink, "worker-other", bgtask.StatusSucceeded)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "worker-other", Kind: bgtask.KindSubagent, GroupKey: swarmGroupKey("other-root"), GroupLabel: "Another swarm", Status: bgtask.StatusSucceeded}))
}

// assertStoredSwarmLoaded checks that the resume loaded each of the four
// stored workers of the scenario once, in any order, because the loads run at
// once, and then read the summaries once, after every load.
func assertStoredSwarmLoaded(t *testing.T, recorded []string, message string) {
	t.Helper()
	require.NotEmpty(t, recorded, message)
	assert.Equal(t, "summaries", recorded[len(recorded)-1], message)
	assert.ElementsMatch(t, []string{"steps worker-a", "steps worker-a1", "steps worker-k", "steps worker-k1"}, recorded[:len(recorded)-1], message)
}

// resumeWithSwarm builds an agent whose root resumed a session with the
// stored swarm, served by the summary server.
func resumeWithSwarm(t *testing.T, server *summaryServer, configure func(*agenttest.Sink)) (*Agent, *agenttest.Sink) {
	t.Helper()
	a, sink := testAgent(t)
	a.streamCancel()
	if configure != nil {
		configure(sink)
	}
	server.t = t
	if server.summaries == "" {
		server.summaries = restartSummaries(t)
	}
	a.rpc = testAntigravityRPC(t, server.handle)
	resumeRoot(a, 0)
	registerStoredSwarm(t, a, sink)
	return a, sink
}

// A restart stops every worker, a fresh language server lists none of them,
// and the resumed root's stream states none. The registry states the swarm's
// workers, a read of each loads it, and the summaries then state each one's
// parent and whether a kill ended it.
func TestAntigravityResumeAdoptsTheStoredSwarm(t *testing.T) {
	server := &summaryServer{}
	a, sink := resumeWithSwarm(t, server, nil)
	a.adoptStoredSwarmWorkers(t.Context(), a.root)

	assertStoredSwarmLoaded(t, server.recorded(), "the swarm's workers load before the summaries, and nothing else loads")
	a.Mu.Lock()
	assert.Equal(t, restartSwarmTitle, a.root.swarmTitle)
	parents := map[string]string{"worker-a": "cascade", "worker-a1": "worker-a", "worker-k": "cascade", "worker-k1": "worker-k"}
	for id, parent := range parents {
		state := a.cascades[id]
		if !assert.NotNil(t, state, id) {
			continue
		}
		assert.Equal(t, parent, state.parent.id, id)
		record := state.parent.childKeys[id]
		assert.Equal(t, childSwarmWorker, record.kind, id)
		assert.Equal(t, testSwarmGroup, record.groupKey, id)
		row, _ := sink.BackgroundTask(id)
		assert.Equal(t, restartSwarmTitle, row.GroupLabel, "%s keeps the title that its row stores", id)
	}
	assert.NotContains(t, a.cascades, "subagent-n")
	assert.NotContains(t, a.cascades, "worker-other")
	killed := a.cascades["worker-k"]
	require.NotNil(t, killed)
	assert.True(t, killed.closed, "the killed worker retires")
	assert.True(t, a.root.childKeys["worker-k"].killed)
	assert.False(t, a.cascades["worker-k1"].closed, "the live helper of the killed worker streams")
	assert.False(t, a.cascades["worker-a"].closed)
	a.Mu.Unlock()
	for id := range parents {
		row, ok := sink.BackgroundTask(id)
		require.True(t, ok)
		assert.Equal(t, restartSwarmTitle, row.GroupLabel, id)
	}

	applySteps(t, a, a.root, 0, swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "the lexer rewrite"))
	for id := range parents {
		row, _ := sink.BackgroundTask(id)
		assert.Equal(t, "the lexer rewrite", row.GroupLabel, id)
	}
	other, _ := sink.BackgroundTask("worker-other")
	assert.Equal(t, "Another swarm", other.GroupLabel)
}

// A resume that adopts no worker still reads the swarm's title back. Here a
// kill ended every worker, and the registry links none of them to a
// transcript: each row of the group keeps only its label.
func TestAntigravityResumeWithNoAdoptedWorkerKeepsTheTitle(t *testing.T) {
	server := &summaryServer{t: t, summaries: restartSummariesKilled(t, true)}
	a, sink := testAgent(t)
	a.streamCancel()
	a.rpc = testAntigravityRPC(t, server.handle)
	resumeRoot(a, 0)
	keys := []string{"worker-a", "worker-a1", "worker-k", "worker-k1"}
	for _, key := range keys {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleTaskOutcome, RowKey: key, Kind: bgtask.KindSubagent, Title: key,
			GroupKey: testSwarmGroup, GroupLabel: restartSwarmTitle, Status: bgtask.StatusStopped,
		}))
		_, _, found, err := sink.LookupBackgroundTask(key)
		require.NoError(t, err)
		require.True(t, found, "fixture check: the row of %s exists", key)
	}

	a.adoptStoredSwarmWorkers(t.Context(), a.root)

	assertStoredSwarmLoaded(t, server.recorded(), "the resume loads the swarm's workers and reads the summaries")
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, restartSwarmTitle, a.root.swarmTitle)
	assert.Len(t, a.cascades, 1, "a worker that the registry links to no transcript is not adopted, nor are its helpers")
	assert.Empty(t, a.root.childKeys)
}

// A title that the resume cannot read stays unset, and the adopted rows keep
// their stored label. A worker that joins before the next title step stores no
// label, so the next resume still reads the stored title.
func TestAntigravityResumeWithAnUnreadableTitle(t *testing.T) {
	server := &summaryServer{}
	unreadable := errors.New("the registry is locked")
	a, sink := resumeWithSwarm(t, server, func(sink *agenttest.Sink) {
		sink.GroupLabelErr = unreadable
	})
	a.adoptStoredSwarmWorkers(t.Context(), a.root)
	a.Mu.Lock()
	assert.Empty(t, a.root.swarmTitle)
	assert.True(t, a.root.swarmTitleUnread)
	for _, id := range []string{"worker-a", "worker-a1", "worker-k", "worker-k1"} {
		assert.Contains(t, a.cascades, id)
	}
	a.Mu.Unlock()
	for _, id := range []string{"worker-a", "worker-a1", "worker-k", "worker-k1"} {
		row, _ := sink.BackgroundTask(id)
		assert.Equal(t, restartSwarmTitle, row.GroupLabel, "%s keeps its stored label", id)
	}

	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))

	row, ok := sink.BackgroundTask(prober.ConversationID)
	require.True(t, ok)
	assert.Equal(t, testSwarmGroup, row.GroupKey)
	assert.Empty(t, row.GroupLabel, "a worker that joins while the title is unread states no label")
	// The next resume reads a registry that answers again.
	sink.GroupLabelErr = nil
	label, found, err := sink.LookupBackgroundTaskGroupLabel(testSwarmGroup)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, restartSwarmTitle, label, "the next resume reads the stored title past the new row")
}

// The summary read retries after a wait on the agent's clock that grows by
// 100 ms with each retry, and a resume never fails for it.
func TestAntigravityResumeRetriesTheSummaries(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		failures int
		waits    []time.Duration
		adopts   bool
	}{
		{name: "a second read succeeds", failures: 1, waits: []time.Duration{100 * time.Millisecond}, adopts: true},
		{name: "every read fails", failures: 3, waits: []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}, adopts: false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := &summaryServer{summaryFailures: scenario.failures}
			a, _ := resumeWithSwarm(t, server, nil)
			clock := testutil.NewQuartzMock(t)
			a.clock = clock
			newTimer, _ := testutil.NewTimerTraps(t, clock, antigravityStreamReconnectTimerTag)
			ctx := testutil.DeadlineContext(t)
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.adoptStoredSwarmWorkers(t.Context(), a.root)
			}()
			var waits []time.Duration
			for range scenario.waits {
				delay := testutil.WaitForTimer(t, ctx, newTimer)
				waits = append(waits, delay)
				clock.Advance(delay).MustWait(ctx)
			}
			receiveTestValue(t, done)

			assert.Equal(t, scenario.waits, waits)
			reads := 0
			for _, call := range server.recorded() {
				if call == "summaries" {
					reads++
				}
			}
			// A read that succeeds ends the attempts; three failed reads end them too.
			assert.Equal(t, min(scenario.failures+1, languageServerReadAttempts), reads)
			a.Mu.Lock()
			defer a.Mu.Unlock()
			if scenario.adopts {
				assert.Contains(t, a.cascades, "worker-a")
			} else {
				assert.Len(t, a.cascades, 1, "a resume with no summaries adopts nothing")
			}
		})
	}
}

// A resume that stops while it waits to read the summaries again ends at
// once, and adopts nothing.
func TestAntigravityResumeStopsDuringTheSummaryRetry(t *testing.T) {
	server := &summaryServer{summaryFailures: languageServerReadAttempts}
	a, _ := resumeWithSwarm(t, server, nil)
	clock := testutil.NewQuartzMock(t)
	a.clock = clock
	newTimer, stopTimer := testutil.NewTimerTraps(t, clock, antigravityStreamReconnectTimerTag)
	ctx := testutil.DeadlineContext(t)
	resumeCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.adoptStoredSwarmWorkers(resumeCtx, a.root)
	}()
	testutil.WaitForTimer(t, ctx, newTimer)
	cancel()
	stopTimer.MustWait(ctx).MustRelease(ctx)
	receiveTestValue(t, done)

	reads := 0
	for _, call := range server.recorded() {
		if call == "summaries" {
			reads++
		}
	}
	assert.Equal(t, 1, reads, "no read follows the stop")
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Len(t, a.cascades, 1)
}

// The resume loads the stored workers at once, up to storedCascadeLoads at a
// time, so the agent does not wait for one load after another.
func TestAntigravityResumeLoadsTheWorkersAtOnce(t *testing.T) {
	require.Equal(t, 4, storedCascadeLoads, "the scenario stores as many workers as load at once")
	server := &summaryServer{}
	a, _ := resumeWithSwarm(t, server, nil)
	// The gate comes after the server, so its cleanup releases a held load
	// before the server's cleanup waits for every request to end.
	release, unblock := newTestGate(t)
	allLoading := make(chan struct{})
	var loading atomic.Int32
	server.onLoad = func() {
		if loading.Add(1) == storedCascadeLoads {
			close(allLoading)
		}
		<-release
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.adoptStoredSwarmWorkers(t.Context(), a.root)
	}()
	receiveTestValue(t, allLoading)
	unblock()
	receiveTestValue(t, done)

	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Contains(t, a.cascades, "worker-a")
}

// swarmWorkerTree maps each cascade to the workers that the summaries state as
// its own, in ID order. A summary of another subagent type, or with no
// parent, adds nothing.
func TestSwarmWorkerTree(t *testing.T) {
	worker := func(parent string) cascadeSummary {
		return cascadeSummary{ParentID: parent, TypeName: antigravitySwarmWorkerType}
	}
	tree := swarmWorkerTree(map[string]cascadeSummary{
		"root":      {},
		"worker-b":  worker("root"),
		"worker-a":  worker("root"),
		"helper-a1": worker("worker-a"),
		"research":  {ParentID: "root", TypeName: "research"},
		"orphan":    worker(""),
	})
	assert.Equal(t, map[string][]string{
		"root":     {"worker-a", "worker-b"},
		"worker-a": {"helper-a1"},
	}, tree)
	assert.Empty(t, swarmWorkerTree(nil))
}

// With no listing of the swarm's workers, nothing loads and nothing is read.
func TestAntigravityResumeWithoutTheSwarmRows(t *testing.T) {
	t.Run("the listing fails", func(t *testing.T) {
		server := &summaryServer{}
		a, _ := resumeWithSwarm(t, server, func(sink *agenttest.Sink) {
			sink.GroupRowKeysErr = errors.New("the registry is locked")
		})
		a.adoptStoredSwarmWorkers(t.Context(), a.root)
		assert.Empty(t, server.recorded())
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Len(t, a.cascades, 1)
	})
	t.Run("the swarm has no row", func(t *testing.T) {
		server := &summaryServer{t: t, summaries: restartSummaries(t)}
		a, _ := testAgent(t)
		a.streamCancel()
		a.rpc = testAntigravityRPC(t, server.handle)
		resumeRoot(a, 0)
		a.adoptStoredSwarmWorkers(t.Context(), a.root)
		assert.Empty(t, server.recorded())
		a.Mu.Lock()
		defer a.Mu.Unlock()
		assert.Empty(t, a.root.swarmTitle)
		assert.Len(t, a.cascades, 1)
	})
}

// A worker that fails to load leaves the others to adopt.
func TestAntigravityResumeGoesOnPastAFailedLoad(t *testing.T) {
	server := &summaryServer{failStepReads: map[string]bool{"worker-a1": true}}
	a, _ := resumeWithSwarm(t, server, nil)
	a.adoptStoredSwarmWorkers(t.Context(), a.root)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	for _, id := range []string{"worker-a", "worker-a1", "worker-k", "worker-k1"} {
		assert.Contains(t, a.cascades, id)
	}
}

// Input to the tab of a stored worker that the resume did not adopt adopts it
// as a plain child of the root. Its row keeps the stored group and label, and
// a helper that it adds joins the root's swarm (swarmCoordinatorLocked).
func TestAntigravityInputAdoptsAStoredWorkerIntoItsSwarm(t *testing.T) {
	server := &summaryServer{summaryFailures: languageServerReadAttempts}
	a, sink := resumeWithSwarm(t, server, nil)
	a.installRegisteredChild("worker-a")

	worker := openedCascade(t, a, "worker-a")
	row, _ := sink.BackgroundTask("worker-a")
	assert.Equal(t, testSwarmGroup, row.GroupKey, "the adopted row keeps its stored group")
	assert.Equal(t, restartSwarmTitle, row.GroupLabel, "the adopted row keeps its stored label")

	applySteps(t, a, worker, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper))
	helperRow, ok := sink.BackgroundTask(helper.ConversationID)
	require.True(t, ok)
	assert.Equal(t, testSwarmGroup, helperRow.GroupKey, "the helper joins the swarm of the root")
}

// A stored worker that another path installed before the resume walked the
// swarm, such as the root's message, joins the swarm as it stands, and the
// walk still adopts its stored helper.
func TestAntigravityResumeReachesTheHelperOfAWorkerOpenedFirst(t *testing.T) {
	a, _ := resumeWithSwarm(t, &summaryServer{}, nil)
	record := a.adoptRegisteredChild(a.root, "worker-a", time.Time{})
	require.NotNil(t, record)
	a.ensureOneChild(a.root, "worker-a", record)
	openedCascade(t, a, "worker-a")

	a.adoptStoredSwarmWorkers(t.Context(), a.root)

	helperState := openedCascade(t, a, "worker-a1")
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "worker-a", helperState.parent.id)
	assert.Equal(t, childSwarmWorker, record.kind)
	assert.Equal(t, testSwarmGroup, record.groupKey)
}

// A title that the registry refuses changes neither the stored rows nor the
// label of a worker that joins later, so the group keeps one label. The next
// title step titles the whole group.
func TestAntigravitySwarmTitleThatTheRegistryRefusesChangesNothing(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	sink.GroupRelabelErr = errors.New("the registry is locked")
	applySteps(t, a, a.root, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call", prober))
	applySteps(t, a, a.root, 1, swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call", "the parser rewrite"))
	applySteps(t, a, a.root, 2, swarmAddStep(contracts.AntigravityStepStatusDone, "add-call-2", checker))

	for _, card := range []agentCard{prober, checker} {
		row, ok := sink.BackgroundTask(card.ConversationID)
		require.True(t, ok)
		assert.Equal(t, "Swarm", row.GroupLabel, "%s keeps the one label of the group", card.Title)
	}
	a.Mu.Lock()
	assert.Empty(t, a.root.swarmTitle)
	a.Mu.Unlock()

	sink.GroupRelabelErr = nil
	applySteps(t, a, a.root, 3, swarmTitleStep(contracts.AntigravityStepStatusDone, "title-call-2", "the parser rewrite"))
	for _, card := range []agentCard{prober, checker} {
		row, _ := sink.BackgroundTask(card.ConversationID)
		assert.Equal(t, "the parser rewrite", row.GroupLabel)
	}
}

// A workflow agent that states no frame before its workflow ends has no idle
// frame to come, so the end of the workflow closes its row: as stopped for a
// canceled workflow, and with an unknown outcome otherwise.
func TestAntigravityWorkflowEndClosesTheRowOfAnAgentWithNoFrame(t *testing.T) {
	for _, scenario := range []struct {
		stepStatus string
		rowStatus  bgtask.Status
	}{
		{stepStatus: contracts.AntigravityStepStatusDone, rowStatus: bgtask.StatusEndedWithUnknownOutcome},
		{stepStatus: contracts.AntigravityStepStatusCanceled, rowStatus: bgtask.StatusStopped},
	} {
		t.Run(scenario.stepStatus, func(t *testing.T) {
			a, sink := testAgent(t)
			a.streamCancel()
			card := agentCard{ConversationID: "workflow-agent", Title: "Verify G01"}
			applySteps(t, a, a.root, 0, workflowStep(contracts.AntigravityStepStatusRunning, "workflow-call", "Verify", card))
			agentState := openedCascade(t, a, card.ConversationID)
			row, _ := sink.BackgroundTask(card.ConversationID)
			require.Equal(t, bgtask.StatusRunning, row.Status)

			applySteps(t, a, a.root, 0, workflowStep(scenario.stepStatus, "workflow-call", "Verify", card))

			row, _ = sink.BackgroundTask(card.ConversationID)
			assert.Equal(t, scenario.rowStatus, row.Status)
			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.True(t, agentState.closed)
		})
	}
}

// A killed record waits for no open, so the registry adopts nothing for it.
func TestAntigravityAdoptionSkipsAKilledChild(t *testing.T) {
	a, sink := testAgent(t)
	a.streamCancel()
	registerStoredChild(t, a, sink, prober.ConversationID, bgtask.StatusSucceeded)
	a.Mu.Lock()
	a.root.childKeys[prober.ConversationID] = &childKey{role: "prober", kind: childSwarmWorker, killed: true}
	a.Mu.Unlock()

	assert.Nil(t, a.adoptRegisteredChild(a.root, prober.ConversationID, time.Time{}))
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.NotContains(t, a.cascades, prober.ConversationID)
}

// A stored worker that the root's message revives, after a resume that adopted
// nothing, is a plain child of the root in this process. A helper that it adds
// still joins the root's swarm, the one group that the next resume lists: agy
// lets only the top-level conversation coordinate a swarm.
func TestAntigravityMessageRevivedWorkerAddsAHelperToTheRootSwarm(t *testing.T) {
	a, sink := resumeWithSwarm(t, &summaryServer{summaryFailures: languageServerReadAttempts}, nil)
	a.adoptStoredSwarmWorkers(t.Context(), a.root)
	a.Mu.Lock()
	_, adopted := a.cascades["worker-a"]
	a.Mu.Unlock()
	require.False(t, adopted, "the resume adopts nothing when the summaries fail")

	applySteps(t, a, a.root, 0, sendMessageStep(contracts.AntigravityStepStatusDone, "worker-a", "worker-a", ""))
	worker := openedCascade(t, a, "worker-a")
	applySteps(t, a, worker, 0, swarmAddStep(contracts.AntigravityStepStatusDone, "helper-call", helper))

	row, ok := sink.BackgroundTask(helper.ConversationID)
	require.True(t, ok)
	assert.Equal(t, testSwarmGroup, row.GroupKey, "the helper joins the swarm of the root")
}
