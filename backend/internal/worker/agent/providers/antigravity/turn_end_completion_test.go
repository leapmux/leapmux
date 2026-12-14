package antigravity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
					plannerStep(contracts.AntigravityStepStatusDone, "Done."),
				}))
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(`{}`))
				})
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
					plannerStep(contracts.AntigravityStepStatusRunning, "Partial."),
				}))
				require.NoError(t, a.Interrupt(agent.StopContext{}))
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
				return sink
			},
		},
		{
			// The language server cancels the execution itself, with no
			// LeapMux interrupt, as a stop of the parent's tree does.
			Name: "runtime-canceled",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				feedUpdate(t, a, commandUpdate(cascadeStatusRunning, 0, contracts.AntigravityStepStatusCanceled, "run-1"))
				feedUpdate(t, a, idleAfter(executorTerminationUserCanceled, "run-1"))
				return sink
			},
		},
		{
			Name:           "failed",
			Want:           agent.MessageCompletionError,
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				errorStep := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_ERROR_MESSAGE","status":"CORTEX_STEP_STATUS_DONE","errorMessage":{"error":{"shortError":"model failed"}}}`)
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{errorStep}))
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
				return sink
			},
		},
		{
			Name: "process-exit",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				cmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"cmd-exit"}},"runCommand":{"commandLine":"sleep 30"}}`)
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{
					cmd,
					plannerStep(contracts.AntigravityStepStatusGenerating, "partial answer"),
				}))
				a.SimulateExitForTest()
				require.NoError(t, a.Wait())
				require.NoError(t, a.Wait())
				return sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.SetStdinForTest(agenttest.OnCloseStdin(io.Discard, sync.OnceFunc(a.SimulateExitForTest)))
				cmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"cmd-stop"}},"runCommand":{"commandLine":"sleep 30"}}`)
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{
					cmd,
					plannerStep(contracts.AntigravityStepStatusGenerating, "partial answer"),
				}))
				stopDone := make(chan struct{})
				waitDone := make(chan error, 1)
				go func() {
					a.Stop()
					close(stopDone)
				}()
				go func() {
					waitDone <- a.Wait()
				}()
				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				select {
				case <-stopDone:
				case <-ctx.Done():
					t.Fatal("antigravity Stop did not finish")
				}
				select {
				case err := <-waitDone:
					require.NoError(t, err)
				case <-ctx.Done():
					t.Fatal("antigravity Wait did not finish")
				}
				return sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{
					plannerStep(contracts.AntigravityStepStatusDone, "Done."),
				}))
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
				a.SimulateExitForTest()
				require.NoError(t, a.Wait())
				return sink
			},
		},
	})
}
