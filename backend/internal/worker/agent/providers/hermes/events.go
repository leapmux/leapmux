package hermes

import (
	"encoding/json"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// eventCursor is the position of the agent in the event stream of its session.
// The gateway numbers the events within one replay epoch, and starts a new epoch
// when it loses its replay buffer, for example after a restart.
type eventCursor struct {
	epoch    string
	sequence int64
}

func decodeJSON(raw []byte, out any) error { return json.Unmarshal(raw, out) }

// handleEvent handles one event of the gateway. Every event runs on one goroutine.
func (a *Agent) handleEvent(event gatewayEvent) {
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	a.applyEvent(event)
}

// applyEvent routes one event. The caller holds dispatchMu.
func (a *Agent) applyEvent(event gatewayEvent) {
	if event.Type == eventSessionsChanged {
		a.noteSessionsChanged(event.Payload)
		return
	}
	if event.SessionID == "" && isHermesSkillsChangedEvent(event.Type) {
		a.work.Run("commands", a.refreshCommandsCatalog)
		return
	}
	if !a.acceptEvent(event) {
		return
	}
	switch event.Type {
	case contracts.HermesEventMessageStart:
		a.beginTurn(event)
	case contracts.HermesEventMessageComplete:
		a.completeTurn(event)
	case eventMessageDelta:
		a.appendText(event.Payload)
	case eventMessageInterim:
		a.sealSegment(event.Payload)
	case eventReasoningDelta:
		a.appendReasoning(event)
	case eventToolGenerating:
		// The model writes the arguments of a call. The event states the tool only,
		// so it ends the text before the call.
		a.closeGeneration(agent.MessageCompletionComplete)
	case contracts.HermesEventToolStart:
		a.openTool(event)
	case contracts.HermesEventToolComplete:
		a.completeTool(event)
	case contracts.HermesEventStatusUpdate:
		a.applyStatus(event)
	case contracts.HermesEventWaitLine:
		a.applyWaitLine(event)
	case eventAgentStep:
		a.applyStep()
	case contracts.HermesEventSessionUpdated:
		a.applySessionUpdate(event)
	case eventSessionInfo:
		a.applySessionInfo(event.Payload)
	case eventSessionUsage:
		a.applyUsage(event.Payload)
	case eventSessionControl:
		a.applyControlSnapshot(event.Payload, false)
	case eventTodoUpdated:
		a.applyTodos(event.Payload)
	case eventApprovalRequest, eventClarifyRequest:
		a.publishPrompt(event.Payload)
	case eventApprovalSettled, eventClarifySettled:
		a.withdrawPrompt(event.Payload)
	case eventRequestCancel:
		a.withdrawRequest(event.Payload)
	case eventSubagentStart, eventSubagentTool, eventSubagentThinking, eventSubagentProgress, contracts.HermesEventSubagentComplete:
		a.applySubagent(event)
	case eventSubagentRequested:
		// The start event follows, and it also states the batch of the child.
	case eventTerminalOutput:
		a.applyProcessOutput(event.Payload)
	case eventReplayGap:
		// This connection fell behind, and the gateway ended its subscription.
		a.work.Run("resync", a.resyncAfterGap)
	default:
		if _, silent := silentEvents[event.Type]; silent {
			return
		}
		if _, notice := noticeEvents[event.Type]; notice {
			a.closeGeneration(agent.MessageCompletionComplete)
			a.persistNotification(a.eventContent(event))
			return
		}
		// Keep what this version of the package does not know, so nothing that the
		// agent said is lost. The browser shows the raw event.
		a.persist(a.eventContent(event), agent.SpanInfo{})
	}
}

// acceptEvent reports whether the event belongs to the agent's session and is new,
// and moves the cursor. An event without a session goes to every client, such as a
// change of the skills on disk, and states nothing about this conversation.
func (a *Agent) acceptEvent(event gatewayEvent) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped || event.SessionID == "" || event.SessionID != a.sessionID {
		return false
	}
	if event.Seq > 0 {
		if event.ReplayEpoch == a.cursor.epoch && event.Seq <= a.cursor.sequence {
			return false
		}
		a.cursor = eventCursor{epoch: event.ReplayEpoch, sequence: event.Seq}
	}
	return !a.discard.Load()
}

// eventContent is the transcript row of one event. The replay epoch and the
// sequence identify the event, so a replay stores nothing twice.
func (a *Agent) eventContent(event gatewayEvent) agent.MessageContent {
	content := agent.MessageContent{Original: event.Raw, AgentSessionID: a.session(), NativeTurnID: event.AdmissionID}
	if event.Seq > 0 {
		content.IdempotencyKey = eventKey(event)
	}
	return content
}

func (a *Agent) persist(content agent.MessageContent, span agent.SpanInfo) bool {
	return a.retained("a transcript row", a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span))
}

func (a *Agent) persistNotification(content agent.MessageContent) {
	_, err := a.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
	a.retained("a notification", err)
}

// retained reports whether the sink kept a write, and logs a write that it lost.
func (a *Agent) retained(what string, err error) bool {
	if agent.OutputRetained(err) {
		return true
	}
	slog.Warn("hermes could not store "+what, "agent_id", a.agentID, "error", err)
	return false
}
