package devin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// devinKnownNotifications lists the notifications that state no conversation. A
// method that is absent here and that no handler reads reaches the transcript, so
// the reader sees what a later build of Devin adds.
var devinKnownNotifications = map[string]bool{
	// The steps of the session, which LeapMux asks for when it forks.
	"_cognition.ai/revert/stepsUpdated": true,
	// A failed prompt leaves the context of the model. The failure states it.
	"_cognition.ai/revert/historyRewound": true,
	// Live usage reads committed message_nodes rows from sessions.db (with
	// agent_stopped / session/prompt fallback), so turn_stats stays ignored to
	// avoid double-counting.
	"_cognition.ai/turn_stats": true,
	// The end of a thinking block carries no owner, so it fits no transcript.
	"_cognition.ai/thinking_complete":  true,
	"_cognition.ai/mcp/serversChanged": true,
	"_cognition.ai/processMemory":      true,
	"_cognition.ai/loadStarting":       true,
	"_cognition.ai/loadRead":           true,
	"_cognition.ai/loadStats":          true,
	"_cognition.ai/output":             true,
}

// handleExtraMethod routes each method that the ACP base does not know
// (Hooks.ExtraMethod). It answers true for a line that it handled. The base refuses
// an unknown request and stores an unknown notification.
func (a *Agent) handleExtraMethod(line *providerkit.ParsedLine) bool {
	if line.HasID() {
		return false
	}
	switch line.Method {
	case "_cognition.ai/plugins/changed":
		a.NotifyCommandsRefreshed()
		return true
	case contracts.DevinMethodAgentStopped, contracts.DevinMethodCompaction,
		contracts.DevinMethodConnectionRetry, contracts.DevinMethodAgentNotification:
		return a.RouteSessionNotification(acp.SessionNotification{
			Raw: line.Raw, ResolveSession: a.notificationSession, Dispatch: a.dispatchNotification,
		})
	}
	if devinKnownNotifications[line.Method] {
		slog.Debug("devin notification not read", "agent_id", a.AgentID(), "method", line.Method)
		return true
	}
	return false
}

// notificationSession reads the session of one notification. A notification of the
// whole process states an empty session, and it belongs to the one that LeapMux serves.
func (a *Agent) notificationSession(raw json.RawMessage) (string, bool) {
	var line struct {
		Params struct {
			SessionID string `json:"sessionId"`
		} `json:"params"`
	}
	if json.Unmarshal(raw, &line) != nil {
		return "", false
	}
	if line.Params.SessionID != "" {
		return line.Params.SessionID, true
	}
	sessionID := a.CurrentSessionID()
	return sessionID, sessionID != ""
}

// dispatchNotification handles one notification in order with the session updates.
func (a *Agent) dispatchNotification(_ string, raw json.RawMessage) {
	line := providerkit.ParseLine(raw)
	switch line.Method {
	case contracts.DevinMethodAgentStopped:
		a.handleAgentStopped(line)
	case contracts.DevinMethodCompaction:
		a.handleCompaction(line)
	case contracts.DevinMethodConnectionRetry:
		a.handleConnectionRetry(line)
	case contracts.DevinMethodAgentNotification:
		a.FlushBufferedOutput(agent.MessageCompletionComplete)
		a.persistNativeNotification(line.Raw)
	}
}

// handleConnectionRetry states a model request that Devin sends again. Devin sends two
// notifications for one failed stream: one for the stream, with no count, and one that
// counts the attempts. The counted one becomes the notice.
//
// The text of a failed attempt never joins the context of the model, so it leaves the
// transcript too. A notification states no agent. While a subagent runs, the failed request
// can be one of the subagent, and the text of the main agent stays.
func (a *Agent) handleConnectionRetry(line *providerkit.ParsedLine) {
	var retry struct {
		IsStreamRetry bool `json:"isStreamRetry"`
	}
	if json.Unmarshal(line.Params, &retry) != nil {
		return
	}
	if a.subagentsRunning() {
		a.FlushBufferedOutput(agent.MessageCompletionComplete)
	} else {
		a.DiscardBufferedOutput()
	}
	if retry.IsStreamRetry {
		return
	}
	a.persistNativeNotification(line.Raw)
	a.retries.NoteRetry()
}

// handleSessionMetadata reads one update of the main agent
// (Hooks.SessionMetadataHandler). It answers true for an update that it consumed.
func (a *Agent) handleSessionMetadata(updateType string, metadata map[string]json.RawMessage, update json.RawMessage) bool {
	switch updateType {
	case contracts.ACPUpdateSessionInfoUpdate:
		a.handleSessionInfo(metadata)
		return true
	case contracts.ACPUpdateUserMessageChunk:
		a.handleUserMessage(metadata)
		return true
	case contracts.ACPUpdateUsageUpdate:
		// Devin states each model call of the main agent twice, the second time with
		// the agent id `root`. It states the calls of a subagent with its agent id,
		// and they say nothing about the context of the main agent.
		if devinSubagentID(metadata) != "" {
			return true
		}
		a.setAnswering(false)
	case contracts.ACPUpdateAgentMessageChunk:
		if isDevinDisplayText(metadata) {
			return a.handleDisplayText(update)
		}
		a.noteModelOutput()
		a.setAnswering(true)
	case contracts.ACPUpdateAgentThoughtChunk:
		a.noteModelOutput()
		a.setAnswering(true)
	case contracts.ACPUpdateToolCall:
		a.noteModelOutput()
	}
	return false
}

// setAnswering records whether a model answer of the main agent streams, and returns the state before the call.
func (a *Agent) setAnswering(answering bool) (before bool) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	before, a.turns.answering = a.turns.answering, answering
	return before
}

// noteModelOutput reads the first model output of a turn. It opens a turn that Devin
// started with no `working` state before it, as each later round of a goal starts,
// and it resolves the notice of a retry.
func (a *Agent) noteModelOutput() {
	a.stateMu.Lock()
	a.compaction.skipDisplay = false
	a.stateMu.Unlock()
	a.openAgentTurn()
	a.retries.Resolve(a.Sink())
}

func (a *Agent) handleSessionInfo(metadata map[string]json.RawMessage) {
	if status := metadata[devinMetaSessionStatus]; len(status) > 0 && providerkit.StringField(status, "state") == devinSessionWorking {
		a.openAgentTurn()
	}
	if goal := metadata[devinMetaGoal]; len(goal) > 0 {
		a.handleGoalReport(goal)
	}
}

// isDevinDisplayText reports whether a text chunk holds text of the CLI itself: the
// output of a slash command, or a notice.
func isDevinDisplayText(metadata map[string]json.RawMessage) bool {
	return providerkit.RawBool(metadata[devinMetaDisplayMessage]) || providerkit.RawBool(metadata[devinMetaInstant])
}

// devinGoalRoundPrefix starts the notice that Devin shows its own user before each
// round of a goal. The goal card states the count of the rounds.
const devinGoalRoundPrefix = "Continuing goal (turn "

// handleDisplayText reads one text of the CLI itself. While a turn runs, the base
// stores it as a part of the answer, because the text is the answer to a slash command.
// With no turn, nothing ends the text, so this stores it at once.
func (a *Agent) handleDisplayText(update json.RawMessage) bool {
	var chunk struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(update, &chunk) != nil {
		return false
	}
	text := chunk.Content.Text
	if strings.HasPrefix(text, devinGoalRoundPrefix) || a.handleCompactionDisplay(text) {
		return true
	}
	if a.RootReplyTurnID(a.CurrentSessionID()) != "" || strings.TrimSpace(text) == "" {
		return false
	}
	raw, err := agent.MarshalAssembledMessage(agent.AssembledMessageKindText, text, agent.MessageCompletionComplete)
	if err == nil {
		err = a.Sink().PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}, agent.SpanInfo{})
	}
	if agent.OutputFailed(err) {
		slog.Error("devin persist display text", "agent_id", a.AgentID(), "error", err)
	}
	return true
}

// updateMessageID identifies the message of one text chunk (Hooks.UpdateMessageID).
// Devin states the model answer of each chunk. A text of the CLI itself states none, so
// it gets an id of its own, and the base then joins it with no other text.
func (a *Agent) updateMessageID(info acp.UpdateMessageInfo) string {
	if info.UpdateType != contracts.ACPUpdateAgentMessageChunk && info.UpdateType != contracts.ACPUpdateAgentThoughtChunk {
		return ""
	}
	if streaming := providerkit.ObjectString(info.UpdateMeta, devinMetaStreamingMessageID); streaming != "" {
		return streaming
	}
	if !isDevinDisplayText(info.UpdateMeta) {
		return ""
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.turns.displayTexts++
	return fmt.Sprintf("devin-display-%d", a.turns.displayTexts)
}
