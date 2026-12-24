package service

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/eventjournal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeliveredStopKeepsDistinctClaimsThatReuseOneRequestID(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	svc.EnableSemanticEvents()
	t.Cleanup(func() {
		svc.Shutdown()
		svc.FinalizeSemanticEvents(true)
	})
	const agentID = "distinct-stop-claims"
	createClaimTestAgent(t, svc, agentID)
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{AgentID: agentID, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
	require.NoError(t, err)
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "same", Payload: []byte(`{"native":"first request"}`)}))
	first := requireLookupControlRequest(t, t.Context(), svc.Output, agentID, "same")
	stop := svc.Output.NoteAgentStopRequested(agentID, agentID)
	svc.Output.WaitActivityRefreshes()
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "same", Payload: []byte(`{"native":"second request"}`)}))
	second := requireLookupControlRequest(t, t.Context(), svc.Output, agentID, "same")
	require.NotEqual(t, first.ClaimToken, second.ClaimToken)
	privateRec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	journal := svc.semanticEvents.journal.Load()
	require.NotNil(t, journal)
	reader, ready, err := journal.Open(t.Context(), eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_AGENT, ID: agentID}, nil)
	require.NoError(t, err)
	target, err := svc.Agents.CaptureStopTarget(agentID)
	require.NoError(t, err)
	stop.Delivered(target)
	requireNoControlRequest(t, t.Context(), svc.Output, agentID, "same")
	require.Eventually(t, func() bool {
		events := privateRec.snapshot()
		for _, event := range slices.Backward(events) {
			if ac := event.GetStateUpdate().GetAgentControls(); ac != nil && ac.GetAgentId() == agentID {
				return len(ac.GetRequests()) == 0
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "stop delivery must publish empty AgentControlsState on PrivateEvents")
	var ended []*leapmuxv1.SemanticAgentRequestEnded
	after := ready.GetAfterSequence()
	require.Eventually(t, func() bool {
		frames, _, readErr := reader.Read(t.Context(), after)
		require.NoError(t, readErr)
		for _, frame := range frames {
			if rec := frame.GetRecord(); rec != nil {
				after = rec.GetSequence()
				if e := rec.GetFact().GetAgentRequestEnded(); e != nil {
					ended = append(ended, e)
				}
			}
		}
		return len(ended) > 0
	}, 5*time.Second, 10*time.Millisecond, "stop delivery must record SemanticAgentRequestEnded for the second claim")
	require.Len(t, ended, 1)
	assert.Equal(t, "same", ended[0].GetRequestId())
	assert.Equal(t, journal.RequestInstance(agentID, second.ClaimToken), ended[0].GetRequestInstance())
	assert.NotEqual(t, journal.RequestInstance(agentID, first.ClaimToken), ended[0].GetRequestInstance())
}

func TestSuccessorTurnAcceptsControlsAfterThePriorStop(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const agentID = "successor-turn-controls"
	createClaimTestAgent(t, svc, agentID)
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{AgentID: agentID, WorkingDir: t.TempDir()}, sink, claudetest.StartSilent)
	require.NoError(t, err)
	lead := agent.TurnState{Active: true, Steerable: true, TurnSequence: 1}
	sink.SetTurnState(lead, 1)
	stop := svc.Output.NoteAgentStopRequested(agentID, agentID)
	target, err := svc.Agents.CaptureStopTarget(agentID)
	require.NoError(t, err)
	stop.Delivered(target)

	request := agent.ControlRequest{RequestID: "pending", Payload: []byte(`{"native":"permission"}`)}
	sink.SetTurnState(lead, 2)
	require.NoError(t, sink.PublishControlRequest(request))
	requireNoControlRequest(t, t.Context(), svc.Output, agentID, request.RequestID)

	sink.SetTurnState(agent.TurnState{Active: true, Steerable: true, TurnSequence: 3}, 3)
	require.False(t, stop.IsCurrent())
	require.NoError(t, sink.PublishControlRequest(request))
	sink.SetTurnState(lead, 2)
	stop.Delivered(target)
	requireLookupControlRequest(t, t.Context(), svc.Output, agentID, request.RequestID)
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), agentID)
	require.NoError(t, err)
	assert.True(t, snapshot.ActiveTurn)
	assert.True(t, snapshot.ActiveTurnSteerable)
}

func TestStopAttemptFailureAndIgnoredReportsPreserveOtherAttempts(t *testing.T) {
	for _, report := range []string{"failed", "ignored"} {
		t.Run(report, func(t *testing.T) {
			t.Parallel()
			h, _ := newActivityHandler(t, "agent-1")
			h.setTurnActive("agent-1", "agent-1", true)
			first := h.NoteAgentStopRequested("agent-1", "agent-1")
			second := h.NoteAgentStopRequested("agent-1", "agent-1")
			if report == "failed" {
				first.Failed()
			} else {
				first.Context().ReportIgnored()
			}
			assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, h.AgentActivitySnapshot("agent-1", "agent-1").State)
			second.Failed()
			assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, h.AgentActivitySnapshot("agent-1", "agent-1").State)
			first.Context().ReportIgnored()
			assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, h.AgentActivitySnapshot("agent-1", "agent-1").State)
			h.WaitActivityRefreshes()
		})
	}
}

func TestOldStopAttemptReportsPreserveTheReplacementScope(t *testing.T) {
	for _, boundary := range []string{"turn", "process"} {
		t.Run(boundary, func(t *testing.T) {
			t.Parallel()
			h, _ := newActivityHandler(t, "agent-1")
			h.setTurnActive("agent-1", "agent-1", true)
			old := h.NoteAgentStopRequested("agent-1", "agent-1")
			if boundary == "turn" {
				h.setTurnActive("agent-1", "agent-1", false)
			} else {
				h.NoteAgentProcessStarted("agent-1")
			}
			h.setTurnActive("agent-1", "agent-1", true)
			current := h.NoteAgentStopRequested("agent-1", "agent-1")
			old.Failed()
			old.Context().ReportIgnored()
			assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, h.AgentActivitySnapshot("agent-1", "agent-1").State)
			current.Failed()
			assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, h.AgentActivitySnapshot("agent-1", "agent-1").State)
			h.WaitActivityRefreshes()
		})
	}
}

func TestTurnRefreshCannotRetireANewerStopAttempt(t *testing.T) {
	t.Parallel()
	h, _ := newActivityHandler(t, "agent-1")
	h.setTurnActive("agent-1", "agent-1", true)
	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	h.processRunning = func(string) bool {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return true
	}
	done := make(chan struct{})
	go func() { defer close(done); h.setTurnActive("agent-1", "agent-1", false) }()
	<-entered
	h.setTurnActive("agent-1", "agent-1", true)
	current := h.NoteAgentStopRequested("agent-1", "agent-1")
	close(release)
	<-done
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, h.AgentActivitySnapshot("agent-1", "agent-1").State)
	current.Failed()
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, h.AgentActivitySnapshot("agent-1", "agent-1").State)
	h.WaitActivityRefreshes()
}
