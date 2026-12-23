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
	var waiting []string
	for _, sent := range a.submissions {
		if !sent.started {
			sent.cancel = true
			if sent.admissionID != "" {
				waiting = append(waiting, sent.admissionID)
			}
		}
	}
	a.mu.Unlock()
	for _, id := range waiting {
		a.cancelSubmission(a.ctx, sessionID, id)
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
func (a *Agent) cancelSubmission(ctx context.Context, sessionID, admissionID string) {
	if err := a.gateway.call(ctx, methodPromptCancel, map[string]any{
		"session_id": sessionID, "admission_id": admissionID,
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
	a.stopped, a.failure = true, cause
	if a.usageReread != nil {
		a.usageReread.Stop()
	}
	sessionID, subscriptionID := a.sessionID, a.subscriptionID
	var submitting []<-chan struct{}
	for _, sent := range a.submissions {
		if sent.settled != nil {
			submitting = append(submitting, sent.settled)
		}
	}
	a.mu.Unlock()
	if cause == nil && sessionID != "" {
		ctx, cancel := context.WithTimeout(a.ctx, stopTimeout)
		for _, settled := range submitting {
			select {
			case <-settled:
			case <-ctx.Done():
			}
		}
		a.leaveSession(ctx, sessionID, subscriptionID)
		cancel()
	}
	a.cancel()
	a.gateway.close()
	a.gateway.wait()
	a.work.CloseAndWait()
	a.teardown(completion, cause)
	a.controlCLI.close(a.agentID)
}

// leaveSession ends what the agent started, and detaches from the session.
func (a *Agent) leaveSession(ctx context.Context, sessionID, subscriptionID string) {
	a.mu.Lock()
	var waiting, children []string
	for _, sent := range a.submissions {
		if !sent.started && sent.admissionID != "" {
			waiting = append(waiting, sent.admissionID)
		}
	}
	interrupt := a.turn != nil && !a.turn.foreign
	var generation int64
	if interrupt {
		generation = a.turn.generation
	}
	for _, child := range a.children {
		if child.running && child.owned {
			children = append(children, child.subagentID)
		}
	}
	// process.stop affects the entire session. Never send it for an
	// empty list or a list containing another client's command.
	stopProcesses := len(a.processes) > 0
	for key := range a.processes {
		if !a.ownedProcesses[key] {
			stopProcesses = false
			break
		}
	}
	a.mu.Unlock()
	for _, id := range waiting {
		a.cancelSubmission(ctx, sessionID, id)
	}
	if interrupt {
		if err := a.gateway.call(ctx, methodSessionInterrupt, map[string]any{"session_id": sessionID, "execution_generation": generation}, nil); err != nil {
			slog.Debug("hermes could not interrupt the turn before it left the session", "agent_id", a.agentID, "error", err)
		}
	}
	for _, id := range children {
		if err := a.gateway.call(ctx, methodSubagentStop, map[string]any{"session_id": sessionID, "subagent_id": id}, nil); err != nil {
			slog.Debug("hermes could not stop a subagent", "agent_id", a.agentID, "error", err)
		}
	}
	if stopProcesses {
		if err := a.gateway.call(ctx, methodProcessStop, map[string]any{"session_id": sessionID}, nil); err != nil {
			slog.Debug("hermes could not stop the background commands", "agent_id", a.agentID, "error", err)
		}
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
