package hermes

import (
	"context"
	"log/slog"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// stopTimeout limits the requests that leave the session. The gateway is local,
// so a longer wait means that it does not answer at all.
const stopTimeout = 5 * time.Second

// Interrupt stops the running turn. It also holds the prompts that other clients
// queued behind it, as the Stop of Hermes's own clients does, until somebody sends
// a new prompt. Nothing happens to a background command or a subagent: each one
// has its own control.
func (a *Agent) Interrupt(agent.StopContext) error {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return errAgentStopped
	}
	turn, sessionID := a.turn, a.sessionID
	var waiting []*submission
	for _, sent := range a.submissions {
		if !sent.started {
			sent.cancel = true
			if sent.admissionID != "" {
				waiting = append(waiting, sent)
			}
		}
	}
	a.mu.Unlock()
	for _, sent := range waiting {
		a.cancelSubmission(sessionID, sent)
	}
	if turn != nil {
		err := a.gateway.call(a.ctx, methodSessionInterrupt, map[string]any{
			"session_id": sessionID, "execution_generation": turn.generation, "hold_queue": true,
		}, nil)
		if reason, refused := refusalReason(err); refused && reason == reasonStaleGeneration {
			// The turn ended at the same moment.
			return nil
		}
		return err
	}
	if len(waiting) > 0 {
		return nil
	}
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	if a.out.admissionID == "" {
		a.closeGeneration(agent.MessageCompletionInterrupted)
		a.closeOpenTools(agent.MessageCompletionInterrupted)
		providerkit.ResetSpansAndProgress(a.sink)
	}
	return nil
}

// cancelSubmission withdraws a prompt that Hermes did not start. Hermes then
// sends the same end event as for a turn. A prompt that began at the same moment
// is interrupted by the same request.
func (a *Agent) cancelSubmission(sessionID string, sent *submission) {
	if err := a.gateway.call(a.ctx, methodPromptCancel, map[string]any{
		"session_id": sessionID, "admission_id": sent.admissionID,
	}, nil); err != nil {
		slog.Warn("hermes could not cancel a prompt", "agent_id", a.agentID, "error", err)
	}
}

// Stop ends the agent. The gateway goes on: it belongs to the user, and other
// clients can use it.
//
// What the agent started in the session ends with the tab: the turn, the
// background commands and the subagents. A turn that another client started
// belongs to that client, so it goes on, with the commands of the session.
func (a *Agent) Stop() {
	a.stopOnce.Do(func() { a.stop(agent.MessageCompletionInterrupted, nil) })
	<-a.done
}

// failConnection ends the agent after the gateway stayed unreachable.
func (a *Agent) failConnection(cause error) {
	slog.Error("hermes lost its gateway", "agent_id", a.agentID, "error", cause)
	// The reader of the connection calls this, and the stop waits for that reader.
	go a.stopOnce.Do(func() { a.stop(agent.MessageCompletionError, cause) })
}

func (a *Agent) stop(completion agent.MessageCompletion, cause error) {
	defer close(a.done)
	a.mu.Lock()
	turn, sessionID, subscriptionID := a.turn, a.sessionID, a.subscriptionID
	a.mu.Unlock()
	if cause == nil && sessionID != "" {
		a.leaveSession(turn, sessionID, subscriptionID)
	}
	a.mu.Lock()
	a.stopped, a.failure = true, cause
	a.mu.Unlock()
	a.cancel()
	a.gateway.close()
	a.gateway.wait()
	a.work.CloseAndWait()
	a.teardown(completion, cause)
	a.controlCLI.close(a.agentID)
}

// leaveSession ends what the agent started, and detaches from the session.
func (a *Agent) leaveSession(turn *runningTurn, sessionID, subscriptionID string) {
	ctx, cancel := context.WithTimeout(a.ctx, stopTimeout)
	defer cancel()
	if turn != nil && turn.foreign {
		a.detachSession(ctx, sessionID, subscriptionID)
		return
	}
	if turn != nil {
		if err := a.gateway.call(ctx, methodSessionInterrupt, map[string]any{
			"session_id": sessionID, "execution_generation": turn.generation,
		}, nil); err != nil {
			slog.Debug("hermes could not interrupt the turn before it left the session", "agent_id", a.agentID, "error", err)
		}
	}
	a.mu.Lock()
	var children []*childRun
	for _, child := range a.children {
		if child.running {
			children = append(children, child)
		}
	}
	a.mu.Unlock()
	for _, child := range children {
		if err := a.gateway.call(ctx, methodSubagentStop, map[string]any{"session_id": sessionID, "subagent_id": child.subagentID}, nil); err != nil {
			slog.Debug("hermes could not stop a subagent", "agent_id", a.agentID, "error", err)
		}
	}
	if err := a.gateway.call(ctx, methodProcessStop, map[string]any{"session_id": sessionID}, nil); err != nil {
		slog.Debug("hermes could not stop the background commands", "agent_id", a.agentID, "error", err)
	}
	a.detachSession(ctx, sessionID, subscriptionID)
}

// teardown ends what the transcript left open. Nothing else runs any more.
func (a *Agent) teardown(completion agent.MessageCompletion, cause error) {
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	if cause != nil {
		a.reportError("LeapMux lost the connection to the Hermes gateway: " + cause.Error())
	}
	a.withdrawAllControls(nil)
	a.trust.Retire(a.sink)
	a.abandonTurn(completion)
	status := bgtask.StatusStopped
	if cause != nil {
		status = bgtask.StatusEndedWithUnknownOutcome
	}
	a.endChildren(status)
	a.endProcesses(status)
	a.out.replies.RetireAllAfterExit(a.sink)
	providerkit.ResetSpansAndProgress(a.sink)
	a.mu.Lock()
	clear(a.submissions)
	a.turn, a.preparing, a.compacting = nil, false, false
	a.mu.Unlock()
	a.PublishTurnActive()
}
