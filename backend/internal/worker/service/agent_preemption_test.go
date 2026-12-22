package service

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
)

// steeringStopAgent accepts a steer at any time, as every agent provider does
// outside a compaction, and it hands each interrupt to the test.
type steeringStopAgent struct{ *heldStopAgent }

func (steeringStopAgent) SupportsSteering() bool { return true }
func (steeringStopAgent) SteerInput(agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return agent.NativeInputReceipt{}, nil
}

// preemptionFixture runs a turn of an agent that can steer, with the message
// "next" in its queue.
func preemptionFixture(t *testing.T) (*Service, testRPCDispatcher, agent.ProviderServices, *heldStopAgent) {
	t.Helper()
	svc, dispatcher, sink, provider := stopOwnershipFixture(t)
	svc.Agents.PutAgentForTest("agent-1", steeringStopAgent{provider})
	sink.SetTurnState(agent.TurnState{Active: true, Steerable: true}, 2)
	_, err := svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{
		ID: "next", AgentID: "agent-1", Text: "Do this first.",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	return svc, dispatcher, sink, provider
}

func dispatchPreempt(t *testing.T, dispatcher testRPCDispatcher, agentID, inputID string) (*testResponseWriter, <-chan struct{}) {
	t.Helper()
	writer := newTestWriter()
	done := make(chan struct{})
	joinHeldStopAtCleanup(t, done)
	go func() {
		defer close(done)
		dispatch(dispatcher, leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure,
			&leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: agentID, InputId: inputID}, writer)
	}()
	return writer, done
}

func requireAcceptedInput(t *testing.T, svc *Service, inputID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		var count int
		err := svc.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messages WHERE agent_id = 'agent-1' AND id = ?`, inputID).Scan(&count)
		return err == nil && count == 1
	}, inputQueueWait, 5*time.Millisecond, "the agent never got the input %s", inputID)
}

// A preemption works for an agent that can steer. It ends the turn as a stop
// does, but the queue goes on and the agent never reads as idle.
func TestPreemptInterruptsAnAgentThatCanSteer(t *testing.T) {
	t.Parallel()
	svc, dispatcher, sink, provider := preemptionFixture(t)
	publishStopControl(t, sink, "prompt-of-the-turn")
	row := requireAgentRow(t, svc, "agent-1")
	assert.Equal(t, queueHeadSteer, svc.queuedInputDispatch(&row, true), "the app still offers Steer")

	writer, done := dispatchPreempt(t, dispatcher, "agent-1", "next")
	finishHeldStop(t, receiveHeldStop(t, provider), done, nil)
	response := decodeQueueResponse(t, writer, &leapmuxv1.PreemptQueuedAgentInputResponse{})
	assert.True(t, response.GetInterruptRequested())
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, response.GetSnapshot().GetPauseReason())
	require.Len(t, response.GetSnapshot().GetItems(), 1)
	assert.False(t, response.GetSnapshot().GetItems()[0].GetPreemptsAfterCompaction())

	requests, err := svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, requests, "no turn reads the answer to a prompt of the interrupted turn")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, svc.Output.AgentActivitySnapshot("agent-1", "agent-1").State)

	sink.SetTurnState(agent.TurnState{}, 3)
	requireAcceptedInput(t, svc, "next")
}

func TestPreemptStatesWhyTheAgentDidNotInterrupt(t *testing.T) {
	t.Parallel()
	svc, dispatcher, sink, provider := preemptionFixture(t)
	publishStopControl(t, sink, "prompt-of-the-turn")
	writer, done := dispatchPreempt(t, dispatcher, "agent-1", "next")
	finishHeldStop(t, receiveHeldStop(t, provider), done, &agent.InterruptUnavailableError{Message: "the agent cannot stop now"})
	rejections := writer.rejections()
	require.Len(t, rejections, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), rejections[0].code)
	assert.Contains(t, rejections[0].message, "the agent cannot stop now")
	requests, err := svc.Output.ListControlRequests(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Len(t, requests, 1, "the turn goes on, and its prompt still waits")
}

func TestPreemptRefusesASubagentAndAnAgentThatDoesNotRun(t *testing.T) {
	t.Parallel()
	svc, _, childID, rootID := setupChildAgentTest(t)
	svc.Agents.PutAgentForTest(rootID, steeringStopAgent{newHeldStopAgent(t.Context(), 1)})
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "cold", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	for agentID, want := range map[string]bool{rootID: true, childID: false, "cold": false, "unknown": false} {
		assert.Equal(t, want, (&agentInputQueueAdapter{svc: svc}).SupportsPreemption(agentID), agentID)
	}
}

// Each provider states a compaction through one of these three writers of the
// session info. A preemption must hold for each of them, whatever the provider.
func TestPreemptWaitsForACompactionThatTheAgentReports(t *testing.T) {
	t.Parallel()
	type publish func(t *testing.T, sink agent.ProviderServices, info map[string]interface{})
	for name, write := range map[string]publish{
		"broadcast": func(_ *testing.T, sink agent.ProviderServices, info map[string]interface{}) {
			sink.BroadcastSessionInfo(info)
		},
		"transcript owner": func(t *testing.T, sink agent.ProviderServices, info map[string]interface{}) {
			publication := sink.CaptureMessage(agent.MessageContent{AgentSessionID: "native"}, agent.SpanInfo{}).Publication
			require.NotNil(t, publication)
			require.True(t, publication.Owner().PublishSessionInfo(info))
		},
		"session observation": func(t *testing.T, sink agent.ProviderServices, info map[string]interface{}) {
			captured := agent.CaptureTranscript(sink, agent.MessageContent{AgentSessionID: "native"}, agent.SpanInfo{})
			writer, err := sink.SessionObservationWriterFor(captured)
			require.NoError(t, err)
			defer writer.Retire()
			require.True(t, writer.PublishSessionInfo(info))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, sink, provider := preemptionFixture(t)
			sink.UpdateSessionID("native")
			sink.AdoptNativeSession("native")
			require.False(t, svc.Output.CompactionRuns("agent-1"))
			write(t, sink, map[string]interface{}{contracts.SessionInfoKeyCompaction: map[string]interface{}{contracts.CompactionFieldTrigger: "auto"}})
			require.True(t, svc.Output.CompactionRuns("agent-1"))

			writer, done := dispatchPreempt(t, dispatcher, "agent-1", "next")
			select {
			case <-done:
			case <-provider.calls:
				require.FailNow(t, "the preemption interrupted the compaction")
			case <-time.After(inputQueueWait):
				require.FailNow(t, "the preemption never answered")
			}
			response := decodeQueueResponse(t, writer, &leapmuxv1.PreemptQueuedAgentInputResponse{})
			assert.False(t, response.GetInterruptRequested())
			require.Len(t, response.GetSnapshot().GetItems(), 1)
			assert.True(t, response.GetSnapshot().GetItems()[0].GetPreemptsAfterCompaction())

			// Another value of the session info ends nothing.
			sink.BroadcastSessionInfo(map[string]interface{}{contracts.SessionInfoKeyTotalCostUsd: 1.5})
			assert.Empty(t, provider.calls)

			write(t, sink, map[string]interface{}{contracts.SessionInfoKeyCompaction: nil})
			receiveHeldStop(t, provider).reply <- nil
			sink.SetTurnState(agent.TurnState{}, 3)
			requireAcceptedInput(t, svc, "next")
			assert.Empty(t, provider.calls, "one preemption interrupts one turn")
		})
	}
}
