package devin

import (
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Devin starts turns by itself: a background subagent that finished wakes the main
// agent, a goal runs its next round, and a steer that reached an idle session
// becomes a turn. No `session/prompt` reply ends such a turn. The notification
// `agent_stopped` ends every turn, with a prompt or without one, and no update
// states that the session is idle.

// turnState follows the turn that Devin started by itself. Guarded by
// Agent.stateMu.
type turnState struct {
	// agentTurnID identifies the turn that Devin started, while the base runs it.
	agentTurnID string
	// failedStop is the `agent_stopped` line of a prompt of LeapMux's that failed.
	// The prompt writes it as its divider (see handlePromptEnded).
	failedStop json.RawMessage
	// displayTexts counts the texts of the CLI itself (see updateMessageID).
	displayTexts uint64
	// answering records that a model answer of the main agent streams. Devin states the tokens of an answer at its end,
	// so a message that Devin reads before them cut the answer off.
	answering bool
}

// devinSessionWorking is the state that Devin reports when a turn starts.
const devinSessionWorking = "working"

// openAgentTurn records a turn that Devin started by itself. It does nothing while
// a prompt of LeapMux's still waits for its reply, because the output then belongs to
// that prompt.
func (a *Agent) openAgentTurn() {
	if a.RootReplyTurnID(a.CurrentSessionID()) != "" {
		return
	}
	turnID := id.Generate()
	// Outside stateMu: the base publishes the turn state, which broadcasts.
	if !a.BeginAgentTurnWithReply(turnID) {
		return
	}
	a.stateMu.Lock()
	a.turns.agentTurnID = turnID
	a.stateMu.Unlock()
}

// devinAgentStopped is the part of `agent_stopped` that LeapMux reads.
type devinAgentStopped struct {
	SessionID    string          `json:"sessionId"`
	Cause        string          `json:"cause"`
	ErrorMessage string          `json:"errorMessage"`
	Stats        json.RawMessage `json:"stats"`
}

// handleAgentStopped reads the end of a turn. It ends a turn that Devin started. The
// reply of a prompt of LeapMux's ends that prompt. The line itself becomes the
// turn-end row, and the browser plugin reads its cause into the divider.
func (a *Agent) handleAgentStopped(line *providerkit.ParsedLine) {
	var stopped devinAgentStopped
	if err := json.Unmarshal(line.Params, &stopped); err != nil {
		slog.Warn("devin agent_stopped unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	frame := append(json.RawMessage(nil), line.Raw...)
	outcome := devinTurnOutcome(stopped.Cause)
	a.stateMu.Lock()
	turnID := a.turns.agentTurnID
	a.turns.agentTurnID = ""
	a.turns.answering = false
	// A turn that ends in the Plan mode implements no plan.
	a.planExit = planExitState{}
	// No call of this turn follows its end.
	a.children.early = nil
	if turnID == "" && outcome == leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED {
		a.turns.failedStop = frame
	}
	a.stateMu.Unlock()
	sessionID := stopped.SessionID
	if sessionID == "" {
		sessionID = a.CurrentSessionID()
	}
	a.recordAgentStoppedUsage(sessionID, turnID, stopped.Stats)
	if turnID == "" {
		return
	}
	if message := strings.TrimSpace(stopped.ErrorMessage); message != "" {
		a.FlushBufferedOutput(agent.MessageCompletionComplete)
		a.persistAgentError(message)
	}
	a.EndAgentTurnWithReply(turnID, frame, outcome)
}

// handlePromptEnded supplies the native end of a prompt that failed
// (Hooks.PromptEnded). The base writes the error of the reply above it.
func (a *Agent) handlePromptEnded(result acp.PromptOutcome) acp.PromptEnding {
	a.stateMu.Lock()
	frame := a.turns.failedStop
	a.turns.failedStop = nil
	a.stateMu.Unlock()
	a.recordPromptEndedUsage(a.CurrentSessionID(), result)
	if result.Err == nil || result.Stopped {
		return acp.PromptEnding{}
	}
	return acp.PromptEnding{EndFrame: frame}
}

// devinTurnOutcome maps the cause of an `agent_stopped`. Every cause besides
// `complete` and `cancelled` states a failure: `error`, `permission_denied`,
// `auth_required`, `output_truncated` and `empty_response` are the ones seen.
func devinTurnOutcome(cause string) leapmuxv1.AgentInputTurnOutcome {
	switch cause {
	case contracts.DevinStopCauseComplete:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED
	case contracts.DevinStopCauseCancelled:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED
	default:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED
	}
}

// devinTurnEndCompletion reads the completion of a turn that an `agent_stopped` line
// ends (Hooks.TurnEndCompletion). The base reads the stop reason of a prompt reply.
func devinTurnEndCompletion(frame json.RawMessage) agent.MessageCompletion {
	var line struct {
		Method string            `json:"method"`
		Params devinAgentStopped `json:"params"`
	}
	if json.Unmarshal(frame, &line) != nil || line.Method != contracts.DevinMethodAgentStopped {
		return ""
	}
	switch devinTurnOutcome(line.Params.Cause) {
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED:
		return agent.MessageCompletionInterrupted
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED:
		return agent.MessageCompletionError
	default:
		return agent.MessageCompletionComplete
	}
}

// persistStatus states one status line of Devin in the transcript.
func (a *Agent) persistStatus(text string) {
	a.Sink().PersistLeapMuxNotification(map[string]any{
		contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus,
		contracts.NotificationFieldText: text,
	})
}

// persistAgentError states one error of Devin in the transcript.
func (a *Agent) persistAgentError(text string) {
	a.Sink().PersistLeapMuxNotification(map[string]any{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: text,
	})
}

// persistNativeNotification stores one native line that the browser plugin reads
// into a notice.
func (a *Agent) persistNativeNotification(raw []byte) {
	content := agent.MessageContent{Original: raw, AgentSessionID: a.CurrentSessionID()}
	if _, err := a.Sink().PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content); agent.OutputFailed(err) {
		slog.Error("devin persist notification", "agent_id", a.AgentID(), "error", err)
	}
}
