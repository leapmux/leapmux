package hermes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func TestInterruptStopsTheRunningTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.prompt("Work.")
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	assert.Equal(t, []map[string]any{{"session_id": testSession, "execution_generation": float64(1), "hold_queue": true}}, r.gateway.called(methodSessionInterrupt))
	assert.Empty(t, r.gateway.called(methodProcessStop), "a background command has its own control")

	r.gateway.refuse(methodSessionInterrupt, reasonStaleGeneration)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}), "the turn ended at the same moment")
	r.gateway.refuse(methodSessionInterrupt, "session_not_found")
	require.ErrorContains(t, r.agent.Interrupt(agent.StopContext{}), "session_not_found")
	r.agent.Stop()
	assert.ErrorIs(t, r.agent.Interrupt(agent.StopContext{}), errAgentStopped)
}

func TestInterruptWithdrawsAPromptThatDidNotStart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	receipt, err := r.submit("Work.")
	require.NoError(t, err)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	assert.Equal(t, []map[string]any{{"session_id": testSession, "admission_id": receipt.TurnID}}, r.gateway.called(methodPromptCancel))
	assert.Empty(t, r.gateway.called(methodSessionInterrupt))
}

// The user can press Stop before Hermes accepted the prompt.
func TestInterruptDuringASubmission(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	started, finish := make(chan struct{}), make(chan struct{})
	r.gateway.handle(methodPromptSubmit, func(map[string]any) any {
		close(started)
		<-finish
		return object{"admission_id": "late"}
	})
	done := make(chan error, 1)
	go func() { _, err := r.agent.SendInput(agent.Input{Text: "Work."}); done <- err }()
	<-started
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	assert.Empty(t, r.gateway.called(methodPromptCancel), "the prompt has no admission yet")
	r.emit("message.start", "late", object{"turn_id": "turn-1"})
	close(finish)
	require.NoError(t, testutil.Receive(t, done, "the result of the submission"))
	require.Len(t, r.gateway.called(methodPromptCancel), 1)
	assert.Equal(t, "late", r.gateway.called(methodPromptCancel)[0]["admission_id"])
	r.finish("late", "cancelled", nil)
	assert.False(t, r.agent.PublishTurnActive().Active)
}

func TestInterruptWithoutATurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	assert.Empty(t, r.gateway.called(methodSessionInterrupt))
	assert.Positive(t, r.sink.ResetSpanCount())
	assert.Empty(t, turnEnds(r.sink.Messages()))
}

// The gateway belongs to the user, so a stop leaves the session and nothing else.
func TestStopEndsWhatTheAgentStartedAndLeavesTheSession(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "running", nil)}})
	admission := r.prompt("Work.")
	r.startProcess(admission)
	r.emit("subagent.start", admission, child("child-1", "Look around the house.", nil))
	r.settle()
	r.emit("approval.request", admission, approval("p1"))
	r.gateway.reply(methodSubagentSteer, object{"status": "queued"})
	_, err := r.agent.SteerChildInput("child-1", agent.SteerRequest{InputID: "i1", AttemptID: "t1", Content: "Hurry."})
	require.NoError(t, err)
	r.settle()
	r.agent.Stop()
	r.agent.Stop()

	assert.Equal(t, []string{methodSessionInterrupt, methodSubagentStop, methodProcessStop, methodSessionDetach},
		r.gateway.order(methodSessionInterrupt, methodSubagentStop, methodProcessStop, methodSessionDetach))
	assert.Equal(t, object{"session_id": testSession, "subscription_id": "sub-1", "end_reason": "user_closed"}, r.gateway.called(methodSessionDetach)[0])
	require.NoError(t, r.agent.Wait())
	for _, key := range []string{"child-1", "hermes-process:proc-1"} {
		row, _ := r.sink.BackgroundTask(key)
		assert.Equal(t, bgtask.StatusStopped, row.Status, key)
	}
	assert.Equal(t, []string{"hermes:prompt:p1"}, r.sink.CanceledControls())
	assert.Equal(t, agent.SteerOutcomeUncertain, r.childSink("child-1").SteerResolutions()[0].Outcome)
	require.Len(t, turnEnds(r.sink.Messages()), 1)
	state, _ := r.sink.LatestTurnState()
	assert.Equal(t, agent.TurnState{}, state)
}

// A turn of another client belongs to that client.
func TestStopLeavesTheTurnOfAnotherClientAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("session.info", "", object{"pending": []any{object{"admission_id": "foreign", "status": "queued", "input_id": "elsewhere", "text": "Theirs."}}})
	r.emit("message.start", "foreign", object{"turn_id": "t1"})
	r.agent.Stop()
	assert.Equal(t, []string{methodSessionDetach}, r.gateway.order(methodSessionInterrupt, methodSubagentStop, methodProcessStop, methodSessionDetach))
}

func TestStopPreservesForeignBackgroundWorkAfterTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	r.gateway.reply(methodProcessList, object{"processes": []any{process("proc-1", "running", nil)}})
	r.emit("session.info", "", object{"pending": []any{object{"admission_id": "foreign", "input_id": "elsewhere", "text": "Theirs."}}})
	r.emit("message.start", "foreign", object{"turn_id": "other"})
	r.startProcess("foreign")
	r.emit("subagent.start", "foreign", child("child-1", "Inspect.", nil))
	r.settle()
	r.finish("foreign", "completed", nil)
	r.agent.Stop()
	assert.Equal(t, []string{methodSessionDetach}, r.gateway.order(methodSubagentStop, methodProcessStop, methodSessionDetach))
}

func TestStopCancelsQueuedPromptAndRefusesNewWork(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	receipt, err := r.submit("Queued.")
	require.NoError(t, err)
	entered, release := make(chan struct{}), make(chan struct{})
	r.gateway.handle(methodSessionDetach, func(object) any {
		close(entered)
		<-release
		return object{}
	})
	done := make(chan struct{})
	go func() { r.agent.Stop(); close(done) }()
	<-entered
	assert.True(t, r.agent.IsStopped())
	close(release)
	<-done
	require.Len(t, r.gateway.called(methodPromptCancel), 1)
	assert.Equal(t, receipt.TurnID, r.gateway.called(methodPromptCancel)[0]["admission_id"])
}

func TestStopWaitsForAnOutstandingAdmission(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	started, release := make(chan struct{}), make(chan struct{})
	r.gateway.handle(methodPromptSubmit, func(object) any {
		close(started)
		<-release
		return object{"admission_id": "late"}
	})
	result := make(chan error, 1)
	go func() { _, err := r.agent.SendInput(agent.Input{Text: "Work."}); result <- err }()
	<-started
	stopped := make(chan struct{})
	go func() { r.agent.Stop(); close(stopped) }()
	r.eventually(r.agent.IsStopped, "shutdown did not close admission")
	_, err := r.agent.SendInput(agent.Input{Text: "Too late."})
	assert.ErrorIs(t, err, errAgentStopped)
	close(release)
	require.NoError(t, testutil.Receive(t, result, "acknowledgement"))
	<-stopped
	assert.Equal(t, []string{methodPromptSubmit, methodPromptCancel, methodSessionDetach}, r.gateway.order(methodPromptSubmit, methodPromptCancel, methodSessionDetach))
}

func TestStopGoesOnWhenTheGatewayRefuses(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, method := range []string{methodSessionInterrupt, methodProcessStop, methodSessionDetach} {
		r.gateway.refuse(method, "busy")
	}
	r.prompt("Work.")
	r.agent.Stop()
	assert.Len(t, r.gateway.called(methodSessionDetach), 1)
	assert.Empty(t, r.errorTexts(), "the user closed the tab, so nobody needs the reason")
}

func TestStopDoesNotWaitForAGatewayThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.reply(methodSessionDetach, noReply{})
	started := time.Now()
	r.agent.Stop()
	assert.Less(t, time.Since(started), 3*stopTimeout)
	assert.True(t, r.agent.IsStopped())
}
