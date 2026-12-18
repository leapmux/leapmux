package hermes

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The transcript of a child, from the stored messages of its session.
//
// One stored assistant message can hold reasoning, text and several tool calls.
// Each part is one row. A tool row keeps the whole native message and states in
// its supplement which call it shows (contracts.HermesSupplementToolCallIndex).

// childTranscript is what the tab of one child holds already.
type childTranscript struct {
	lastRowID int64
	// seen holds the identity of each message that the tab got. A compaction of the
	// child stores its recent messages again under new rows.
	seen     map[string]struct{}
	toolUses int
	tools    providerkit.ToolSpanLedger[historyTool]
}

// historyTool is one call of a stored message without a result.
type historyTool struct {
	raw          json.RawMessage
	supplemental json.RawMessage
	key          string
}

// importChildMessages reads the session of the child and stores its new messages.
func (a *Agent) importChildMessages(child *childRun) error {
	var snapshot sessionSnapshot
	if err := a.gateway.call(a.ctx, methodSessionResume, map[string]any{"session_id": child.sessionID}, &snapshot); err != nil {
		return err
	}
	for _, message := range snapshot.Messages {
		if message.RowID <= child.transcript.lastRowID {
			continue
		}
		child.transcript.lastRowID = message.RowID
		if child.transcript.firstCopy(message) {
			a.importChildMessage(child, message)
		}
	}
	return nil
}

// firstCopy reports whether the tab does not have the message yet, and remembers
// it.
func (t *childTranscript) firstCopy(message historyMessage) bool {
	if message.UID == "" {
		return true
	}
	if _, known := t.seen[message.UID]; known {
		return false
	}
	if t.seen == nil {
		t.seen = map[string]struct{}{}
	}
	t.seen[message.UID] = struct{}{}
	return true
}

func (a *Agent) importChildMessage(child *childRun, message historyMessage) {
	if message.compactionHandoff() {
		providerkit.PersistCompactionEnded(child.sink, providerkit.CompactionEndCompleted, "")
		return
	}
	switch message.Role {
	case historyRoleUser:
		a.importChildPrompt(child, message)
	case historyRoleAssistant:
		a.importHistoryText(child.sink, child.sessionID, message)
		for index, call := range message.ToolCalls {
			child.transcript.openTool(a, child, message, index, call)
		}
	case historyRoleTool:
		child.transcript.completeTool(a, child, message)
	}
}

// importChildPrompt shows the task of the child, and each later message. A
// message that the user typed in the tab resolves the waiting input instead: the
// queue then writes its row.
func (a *Agent) importChildPrompt(child *childRun, message historyMessage) {
	text := message.text()
	if message.DisplayKind == displayKindSteer {
		text = steerText(text)
		if steers := a.takeChildSteers(child, text); len(steers) > 0 {
			for _, steer := range steers {
				a.resolveChildSteer(child, steer, agent.SteerOutcomeEchoed)
			}
			return
		}
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	raw, err := json.Marshal(map[string]string{"content": text})
	if err != nil {
		return
	}
	a.retained("a message to a subagent", child.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{
		Original: raw, AgentSessionID: child.sessionID, IdempotencyKey: fmt.Sprintf("row:%d", message.RowID),
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
	}, agent.SpanInfo{}))
}

// The lines that Hermes puts around a message to a running turn, so that the
// model trusts it (STEER_MARKER_OPEN in agent/prompt_builder.py).
const (
	steerMarkerOpen  = "[OUT-OF-BAND USER MESSAGE"
	steerMarkerClose = "[/OUT-OF-BAND USER MESSAGE]"
)

// steerText returns the message without those lines.
func steerText(text string) string {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, steerMarkerOpen) {
		return text
	}
	_, rest, found := strings.Cut(text, "\n")
	if !found {
		return text
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), steerMarkerClose))
}

// importHistoryText stores the reasoning and the text of one stored message.
func (a *Agent) importHistoryText(sink agent.ProviderServices, sessionID string, message historyMessage) {
	for _, part := range []struct {
		kind agent.AssembledMessageKind
		text string
	}{
		{agent.AssembledMessageKindReasoning, message.reasoningText()},
		{agent.AssembledMessageKindText, message.text()},
	} {
		if strings.TrimSpace(part.text) == "" {
			continue
		}
		raw, err := agent.MarshalAssembledMessage(part.kind, part.text, agent.MessageCompletionComplete)
		if err != nil {
			continue
		}
		a.retained("a message of a subagent", sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
			Original: raw, AgentSessionID: sessionID, Completion: agent.MessageCompletionComplete,
			IdempotencyKey: fmt.Sprintf("row:%d:%s", message.RowID, part.kind),
		}, agent.SpanInfo{}))
	}
}

// openTool stores one call of a stored message.
func (t *childTranscript) openTool(a *Agent, child *childRun, message historyMessage, index int, call historyToolCall) {
	if call.ID == "" {
		return
	}
	supplemental, err := json.Marshal(map[string]int{contracts.HermesSupplementToolCallIndex: index})
	if err != nil {
		return
	}
	name := call.name()
	content := agent.MessageContent{
		Original: message.Raw, Supplemental: supplemental, AgentSessionID: child.sessionID,
		IdempotencyKey: fmt.Sprintf("row:%d:call:%d", message.RowID, index),
	}
	if !t.tools.Open(call.ID, name, false, historyTool{raw: message.Raw, supplemental: supplemental, key: content.IdempotencyKey}) {
		return
	}
	t.toolUses++
	a.retained("a tool call of a subagent", providerkit.OpenToolSpan(child.sink, content, call.ID, name, false))
}

// completeTool stores one result.
func (t *childTranscript) completeTool(a *Agent, child *childRun, message historyMessage) {
	open, wasOpen, alreadyClosed := t.tools.CompleteNative(message.ToolCallID)
	if alreadyClosed {
		return
	}
	name := message.ToolName
	if wasOpen {
		name = open.SpanType
	}
	content := agent.MessageContent{
		Original: message.Raw, AgentSessionID: child.sessionID, IdempotencyKey: fmt.Sprintf("row:%d", message.RowID),
		Completion: agent.MessageCompletionComplete,
	}
	if toolResultFailed(message.text()) {
		content.Completion = agent.MessageCompletionError
	}
	a.retained("a tool result of a subagent", child.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{
		SpanID: message.ToolCallID, SpanType: name, Closing: wasOpen, NoSpan: !wasOpen,
	}))
	child.sink.ReportProgress(agent.CompleteOutputProgress(message.ToolCallID))
}

// closeTools ends each call that the child left without a result.
func (t *childTranscript) closeTools(child *childRun, completion agent.MessageCompletion) {
	providerkit.CloseToolSpans(child.sink, t.tools.DrainAll(), completion, func(entry providerkit.OpenToolEntry[historyTool]) (agent.MessageContent, agent.SpanInfo, bool) {
		return agent.MessageContent{
			Original: entry.Data.raw, Supplemental: entry.Data.supplemental, AgentSessionID: child.sessionID,
			IdempotencyKey: entry.Data.key + ":unfinished",
		}, agent.SpanInfo{}, true
	})
}

// name returns the tool that the call runs. The model calls a tool that its
// request did not list through a wrapper, and the live events show the inner tool.
// A wrapper with several calls has one result for all of them, so it keeps its own
// name.
func (c historyToolCall) name() string {
	if c.Function.Name != contracts.HermesToolWrapperToolCall {
		return c.Function.Name
	}
	var wrapped struct {
		Calls []struct {
			Name string `json:"name"`
		} `json:"calls"`
	}
	if json.Unmarshal([]byte(c.Function.Arguments), &wrapped) == nil && len(wrapped.Calls) == 1 && wrapped.Calls[0].Name != "" {
		return wrapped.Calls[0].Name
	}
	return c.Function.Name
}

// toolResultFailed reads the failure of a stored result. A live event states it
// in a flag, and a stored message does not. The rule follows the results that
// Hermes's own tools return.
func toolResultFailed(text string) bool {
	var result struct {
		Error    json.RawMessage `json:"error"`
		ExitCode *int            `json:"exit_code"`
		Success  *bool           `json:"success"`
		Status   string          `json:"status"`
	}
	if json.Unmarshal([]byte(text), &result) != nil {
		return false
	}
	var message string
	hasError := json.Unmarshal(result.Error, &message) == nil && message != ""
	return hasError || result.ExitCode != nil && *result.ExitCode != 0 || result.Success != nil && !*result.Success ||
		result.Status == "error" || result.Status == toolResultStatusBlocked
}
