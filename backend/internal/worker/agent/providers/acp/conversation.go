package acp

import (
	"github.com/leapmux/leapmux/internal/worker/bgtask"

	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var sessionStateUpdates = func() map[string]struct{} {
	updates := make(map[string]struct{}, len(contracts.ACPSessionStateUpdateMembers))
	for _, update := range contracts.ACPSessionStateUpdateMembers {
		updates[update] = struct{}{}
	}
	return updates
}()

// conversation renders the session updates of ONE conversation into ONE
// transcript. The main conversation is the session that the agent serves, and
// it writes to the transcript of the agent. A child conversation is a subagent
// whose updates reach LeapMux on the same process, and it writes to the
// transcript of that child.
//
// One type renders both, so a subagent transcript assembles its text, pairs its
// tool calls and closes its spans with the same code as the transcript of its
// parent. A second, reduced renderer for children would drift from the main one
// with each fix that reached only one of them.
//
// A conversation holds no state of its own beyond its turn output. The main
// conversation is built on demand from the fields of Base, so an agent that a
// test builds as a bare Base still renders.
type conversation struct {
	b *Base
	// childSink is the services of the child transcript, and nil for the main
	// conversation. The main conversation reads b.sink on each call rather than
	// a copy, so it always writes through the sink that Base holds at that
	// moment: the handshake replaces that field with a decorator (see Sink in
	// extension.go).
	childSink agent.ProviderServices
	// childAgentID is the id of the child agent, and "" for the main conversation.
	childAgentID string
	out          *acpTurnOutput
	// publicationMutex is the child feed mutex when this conversation has one.
	publicationMutex *sync.Mutex
}

// main returns the conversation of the session that the agent serves.
func (b *Base) main() *conversation {
	return &conversation{b: b, out: &b.acpTurnOutput}
}

// sink returns the services of the transcript that this conversation writes.
func (c *conversation) sink() agent.ProviderServices {
	if c.childSink != nil {
		return c.childSink
	}
	return c.b.sink
}

// agentID identifies the immediate owner of this conversation and its child tasks.
func (c *conversation) agentID() string {
	if c.childAgentID != "" {
		return c.childAgentID
	}
	return c.b.AgentID()
}

// handleUpdate renders one session update of this conversation. It returns
// false for an update type that only the main session carries, so the caller
// can apply it to the session state.
func (c *conversation) handleUpdate(header acpUpdateHeader, update json.RawMessage, sessionID, rowKey string, notificationMeta map[string]json.RawMessage) bool {
	updateType, status, content := header.SessionUpdate, header.Status, header.Content
	// State updates never split or enter the conversation's transcript.
	// The base applies their state separately, including the stored native mode record.
	if _, stateOnly := sessionStateUpdates[updateType]; stateOnly {
		return false
	}
	messageID := header.MessageID
	if c.b.hooks.UpdateMessageID != nil {
		if providerID := c.b.hooks.UpdateMessageID(UpdateMessageInfo{
			SessionID:        sessionID,
			RowKey:           rowKey,
			UpdateType:       updateType,
			UpdateMeta:       header.Meta,
			NotificationMeta: notificationMeta,
			Raw:              update,
		}); providerID != "" {
			messageID = providerID
		}
	}
	// Flush model segments at each chronology boundary. Status and tool-progress
	// updates do not split a segment.
	switch updateType {
	case contracts.ACPUpdateAgentMessageChunk:
		c.flushThoughtBuffer()
		c.flushOnNewMessage(agent.AssembledMessageKindText, messageID)
	case contracts.ACPUpdateAgentThoughtChunk:
		c.flushAssistantBuffer()
		c.flushOnNewMessage(agent.AssembledMessageKindReasoning, messageID)
	case contracts.ACPUpdateToolCall, contracts.ACPUpdatePlan:
		c.flushThoughtBuffer()
		c.flushAssistantBuffer()
	case contracts.ACPUpdateToolCallUpdate:
		if StatusIsFinal(status) {
			c.flushThoughtBuffer()
			c.flushAssistantBuffer()
		}
	default:
		c.flushThoughtBuffer()
		c.flushAssistantBuffer()
	}

	switch updateType {
	case contracts.ACPUpdateAgentMessageChunk:
		c.bufferChunk(content, messageID)
	case contracts.ACPUpdateAgentThoughtChunk:
		c.handleThoughtChunk(content, messageID)
	case contracts.ACPUpdateToolCall:
		c.handleToolCall(update)
	case contracts.ACPUpdateToolCallUpdate:
		c.handleToolCallUpdate(update)
	case contracts.ACPUpdatePlan:
		c.handlePlan(update)
	default:
		admission := c.out.reserveCurrentTranscript()
		defer admission.release()
		if err := admission.transcript(c.sink()).PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: update}, agent.SpanInfo{}); agent.OutputFailed(err) {
			slog.Error("persist unknown acp sessionUpdate", "agent_id", c.b.AgentID(), "child_agent_id", c.childAgentID, "type", updateType, "error", err)
		}
	}
	return true
}

// flushOnNewMessage closes the buffered segment of one message kind when a
// chunk arrives that belongs to a different message. A chunk of the same
// message keeps the buffer open, so one message assembles one row.
func (c *conversation) flushOnNewMessage(kind agent.AssembledMessageKind, messageID string) {
	if _, flush := c.out.switchMessage(kind, messageID); flush {
		c.flushTextBuffer(kind)
	}
}

// bufferChunk extracts text from a pre-parsed content envelope and counts it.
func (c *conversation) bufferChunk(content json.RawMessage, messageID string) {
	text := c.b.extractACPChunkText(content, contracts.ACPUpdateAgentMessageChunk)
	if text == "" {
		return
	}
	c.out.appendAssistant(text, messageID)
	c.sink().ReportProgress(agent.VisibleModelProgress("acp:"+contracts.ACPUpdateAgentMessageChunk, text, agent.AssembledMessageKindText))
}

// handleThoughtChunk buffers an agent_thought_chunk notification's text for
// later flushing. ACP providers vary in chunk size. Persisting each
// notification would produce a separate Thinking row for each token. The
// buffer flushes when another event interrupts it or when the turn ends.
func (c *conversation) handleThoughtChunk(content json.RawMessage, messageID string) {
	text := c.b.extractACPChunkText(content, contracts.ACPUpdateAgentThoughtChunk)
	if text == "" {
		return
	}
	// A chunk opens a segment when the thought buffer was empty before it.
	freshSegment := c.out.appendThought(text, messageID)
	// A new reasoning segment completes the preceding assistant counter scope.
	if freshSegment {
		c.sink().ReportProgress(agent.CompleteModelProgress("acp:" + contracts.ACPUpdateAgentMessageChunk))
	}
	c.sink().ReportProgress(agent.VisibleModelProgress("acp:"+contracts.ACPUpdateAgentThoughtChunk, text, agent.AssembledMessageKindReasoning))
}

// flushThoughtBuffer persists the buffered thought text (if any) as one assembled
// reasoning message and resets the buffer.
func (c *conversation) flushThoughtBuffer() {
	c.flushTextBuffer(agent.AssembledMessageKindReasoning)
}

// flushAssistantBuffer persists one completed assistant-text segment.
func (c *conversation) flushAssistantBuffer() {
	c.flushTextBuffer(agent.AssembledMessageKindText)
}

func (c *conversation) flushTextBuffer(kind agent.AssembledMessageKind) {
	text, messageID, admission := c.out.takeOwnedText(kind)
	if text == "" {
		admission.release()
		return
	}
	c.persistFinishedTextTo(admission, kind, messageID, "", false, text, agent.MessageCompletionComplete)
}

func (c *conversation) persistFinishedTextTo(admission *acpTranscriptAdmission, kind agent.AssembledMessageKind, messageID, key string, keyResolved bool, text string, completion agent.MessageCompletion) {
	c.completeTextProgress(kind)
	c.persistSelectedTextTo(admission, kind, messageID, key, keyResolved, text, completion)
}

func (c *conversation) completeTextProgress(kind agent.AssembledMessageKind) {
	c.sink().ReportProgress(agent.CompleteModelProgress("acp:" + acpTextProgressScope(kind)))
}

func (c *conversation) persistSelectedTextTo(admission *acpTranscriptAdmission, kind agent.AssembledMessageKind, messageID, key string, keyResolved bool, text string, completion agent.MessageCompletion) {
	defer admission.release()
	c.persistAssembledTextTo(admission, kind, messageID, key, keyResolved, text, completion)
}

// persistAssembledText stores one assembled text segment.
//
// The Agent Client Protocol streams text as a run of chunks, and one transcript row
// holds the whole segment. That row is therefore LeapMux's ASSEMBLY, not a frame the
// agent sent, so it carries LeapMux's own assembled-message envelope. Writing a
// chunk-shaped object instead would put a message the agent never sent into the
// column that holds the agent's own bytes -- and the interrupted path already used
// this envelope, so the completed path had a second shape for the same content.
func (c *conversation) persistAssembledText(kind agent.AssembledMessageKind, messageID, text string, completion agent.MessageCompletion) {
	c.persistAssembledTextTo(nil, kind, messageID, "", false, text, completion)
}

func (c *conversation) preparedAssembledText(kind agent.AssembledMessageKind, messageID, key string, keyResolved bool, text string, completion agent.MessageCompletion) (agent.MessageContent, func() []byte, error) {
	raw, err := agent.MarshalAssembledMessage(kind, text, completion)
	if err != nil {
		return agent.MessageContent{}, nil, err
	}
	template := agent.MessageContent{Original: raw}
	if kind == agent.AssembledMessageKindText {
		if keyResolved {
			template.IdempotencyKey = key
		} else if messageID != "" && c.b.hooks.AssistantTextKey != nil {
			template.IdempotencyKey = c.b.hooks.AssistantTextKey(messageID)
		}
	}
	selectText := c.b.hooks.SegmentText
	prepare := func() []byte {
		observe := func(selected string) {
			if template.IdempotencyKey != "" && c.b.hooks.AssistantTextPrepared != nil {
				c.b.hooks.AssistantTextPrepared(messageID, template.IdempotencyKey, selected)
			}
		}
		if c.childSink != nil || selectText == nil {
			observe(text)
			return raw
		}
		selected := selectText(kind, messageID, text)
		if selected == "" {
			return nil
		}
		selectedRaw, encodeErr := agent.MarshalAssembledMessage(kind, selected, completion)
		if encodeErr != nil {
			slog.Error("marshal selected ACP text", "agent_id", c.b.AgentID(), "error", encodeErr)
			return nil
		}
		observe(selected)
		return selectedRaw
	}
	return template, prepare, nil
}

func (c *conversation) persistAssembledTextTo(admission *acpTranscriptAdmission, kind agent.AssembledMessageKind, messageID, key string, keyResolved bool, text string, completion agent.MessageCompletion) {
	if text == "" {
		return
	}
	template, prepare, err := c.preparedAssembledText(kind, messageID, key, keyResolved, text, completion)
	if err == nil {
		err = agent.PersistPreparedMessage(admission.transcript(c.sink()), leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, admission.tagReply(template), agent.SpanInfo{}, prepare)
	}
	if agent.OutputFailed(err) {
		slog.Error("persist assembled ACP text", "agent_id", c.b.AgentID(), "child_agent_id", c.childAgentID, "error", err)
	}
}

func (c *conversation) persistIncompleteTools(tools []acpIncompleteTool, completion agent.MessageCompletion) {
	for _, tool := range tools {
		c.persistIncompleteTool(tool, completion)
	}
}

func (c *conversation) persistIncompleteTool(tool acpIncompleteTool, completion agent.MessageCompletion) {
	defer tool.admission.release()

	spans := tool.admission.spans(c.sink())
	retained := false
	if tool.encodeErr != nil {
		slog.Warn("marshal incomplete acp tool", "agent_id", c.b.AgentID(), "tool_call_id", tool.toolCallID, "error", tool.encodeErr)
	} else {
		content := c.b.acpMessageContent(tool.original, tool.content)
		content.Completion = completion
		err := c.persistClosingToolTo(tool.admission.transcript(c.sink()), spans, tool.toolCallID, content)
		retained = agent.OutputRetained(err)
		if !retained {
			slog.Error("persist incomplete acp tool", "agent_id", c.b.AgentID(), "tool_call_id", tool.toolCallID, "error", err)
		}
	}
	if !retained {
		spans.CloseSpan(tool.toolCallID)
	}
	c.completeToolOutput(tool.toolCallID)
	if tool.rowKey != "" {
		if c.b.childIdentityRefused(tool.rowKey) {
			return
		}
		c.b.finishChildConversation(tool.rowKey, agent.IncompleteTaskStatus(completion))
		if c.b.childIdentityRefused(tool.rowKey) {
			return
		}
		if err := c.closeRegistryRow(tool.rowKey, agent.IncompleteTaskStatus(completion)); err != nil {
			slog.Warn("close incomplete acp subagent", "agent_id", c.b.AgentID(), "row_key", tool.rowKey, "error", err)
		}
		// The queue retains the original cleanup delegate before the route disappears.
		c.b.forgetChild(tool.rowKey)
	}
}

// persistClosingTool writes the row that closes one ACP tool call.
//
// The span type falls back to contracts.ACPUpdateToolCall when no span reports one: a call that
// ended without a span still needs a type on its row. Both closing sites share that
// default and the Closing span shape, so a change to either now lands in one place.
// Each caller keeps its own error message, and its own order for completeTool, the span
// close and the background-task close, because the two sites do not agree on that order.
func (c *conversation) persistClosingToolTo(writer agent.TranscriptServices, spans agent.SpanServices, toolCallID string, content agent.MessageContent) error {
	spanType := spans.GetSpanType(toolCallID)
	if spanType == "" {
		spanType = contracts.ACPUpdateToolCall
	}
	return writer.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{
		SpanID: toolCallID, SpanType: spanType, Closing: true,
	})
}

func (c *conversation) completeToolOutput(toolCallID string) {
	c.b.ClearCumulativeOutput(toolCallID)
	sink := c.sink()
	sink.ReportProgress(agent.CompleteOutputProgress(toolCallID))
	if c.b.hooks.ToolOutputComplete != nil {
		c.b.hooks.ToolOutputComplete(sink.MessageSessionID(), toolCallID)
	}
}

func (c *conversation) rememberToolSubagentRow(toolCallID, rowKey string, obs *SubagentObservation) {
	if toolCallID == "" || rowKey == "" || obs == nil || obs.CloseRow || obs.Status.IsFinished() {
		return
	}
	c.out.rememberSubagentRow(toolCallID, rowKey)
}

func (c *conversation) handleToolCall(update json.RawMessage) {
	var tc ToolCallEnvelope
	if err := json.Unmarshal(update, &tc); err != nil {
		slog.Warn("acp tool_call unmarshal failed", "provider", c.b.ProviderName(), "agent_id", c.b.AgentID(), "error", err)
		return
	}
	if tc.ToolCallID == "" {
		return
	}
	target, admission := c.out.reserveToolTranscript(tc.ToolCallID, true)
	defer admission.release()
	writer := admission.transcript(c.sink())

	spanType := tc.Kind
	if spanType == "" {
		spanType = contracts.ACPUpdateToolCall
	}

	sink := c.sink()
	// Persist a final tool call as a closing row. It closes an earlier pending
	// call when one exists. A call that first arrives final opens no span.
	// Claim before invoking provider hooks so duplicate inline-final frames do
	// not mutate hook state or retain toolSubagentRows entries.
	if StatusIsFinal(tc.Status) {
		prevRowKey, claimed := c.out.claimFinalTool(tc.ToolCallID)
		if !claimed {
			return
		}
		var obs *SubagentObservation
		if c.b.hooks.SubagentFromToolCall != nil {
			obs = c.b.hooks.SubagentFromToolCall(tc)
		}
		opened := admission.spans(sink).GetSpanType(tc.ToolCallID) != ""
		c.completeToolOutput(tc.ToolCallID)
		finalObs := obs
		if finalObs != nil && !finalObs.CloseRow && !finalObs.KeepOpen && !finalObs.Status.IsFinished() {
			cloned := *finalObs
			cloned.Status = FinalStatus(tc.Status)
			cloned.CloseRow = true
			finalObs = &cloned
		} else if finalObs == nil && prevRowKey != "" {
			finalObs = &SubagentObservation{
				RowKey:   prevRowKey,
				Status:   FinalStatus(tc.Status),
				CloseRow: true,
				Mode:     ModeCloseOnly,
			}
		}
		c.applySubagentObservation(finalObs)
		if err := writer.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: update}, agent.SpanInfo{
			SpanID: tc.ToolCallID, SpanType: spanType, Closing: true, NoSpan: !opened,
		}); agent.OutputFailed(err) {
			slog.Error("persist final acp tool_call", "agent_id", c.b.AgentID(), "kind", tc.Kind, "status", tc.Status, "error", err)
		}
		return
	}

	// An agent can announce one call twice: Devin sends a preview of the call and
	// then the validated call, both as `tool_call` with one id. The second frame
	// revises the request row that the first one opened, as a tool_call_update
	// does. A second request row would draw one call as two.
	if c.out.hasToolRequest(tc.ToolCallID) {
		c.handleToolCallUpdate(update)
		return
	}

	// Ask the provider's detector BEFORE persisting, so a spawn it recognizes
	// here never reserves a color and never opens a span.
	var obs *SubagentObservation
	if c.b.hooks.SubagentFromToolCall != nil {
		obs = c.b.hooks.SubagentFromToolCall(tc)
	}
	c.rememberIncompleteTool(tc.ToolCallID, update, target)

	// A subagent spawn owns no span: its output lands in its own child
	// transcript, so a rail held open for the whole subagent run only pushes
	// every concurrent tool one column right.
	deferred := c.b.hooks.DeferredTool
	noSpan := ObservationIsSpawn(obs) || (deferred != nil && deferred(tc))
	receipt := agent.NewTranscriptWriteReceipt()
	services := acpTranscriptSpanServices{TranscriptServices: writer, SpanServices: admission.spans(sink)}
	if err := providerkit.OpenToolSpan(services, agent.MessageContent{Original: update, WriteReceipt: receipt}, tc.ToolCallID, spanType, noSpan); err != nil && !agent.OutputRetained(err) {
		slog.Error("persist acp tool_call", "agent_id", c.b.AgentID(), "kind", tc.Kind, "error", err)
	} else {
		c.rememberToolRequest(tc.ToolCallID, update, receipt, target)
	}
	rowKey := c.applySubagentObservation(obs)
	c.rememberToolSubagentRow(tc.ToolCallID, rowKey, obs)
}

// rememberIncompleteTool retains a tool call that opened but has not ended.
//
// The frame is kept UNCHANGED. An earlier build rewrote `sessionUpdate` to
// `tool_call_update` and replaced the agent's status with `in_progress`, so an
// interrupted turn stored a frame the agent never sent. The turn-end row now stores
// the agent's own last frame, and LeapMux's own completion column states that the
// call did not finish.
func (c *conversation) rememberIncompleteTool(toolCallID string, update json.RawMessage, target *acpTranscriptTarget) {
	var incoming map[string]json.RawMessage
	if json.Unmarshal(update, &incoming) != nil {
		return
	}
	c.out.rememberIncompleteTool(toolCallID, incoming, update, target)
}

func (c *conversation) handleToolCallUpdate(update json.RawMessage) {
	incoming, tcu, ok := parseACPToolCallUpdate(update)
	if !ok {
		slog.Warn("acp tool_call_update decode failed", "provider", c.b.ProviderName(), "agent_id", c.b.AgentID())
		return
	}
	if tcu.ToolCallID == "" {
		return
	}
	switch c.out.closeKind(tcu.ToolCallID) {
	case acpSpanNotClosed:
	case acpSpanClosedForced:
		// Force-closed calls (interrupt or teardown) drop every late update.
		return
	case acpSpanClosedNative:
		// Duplicate final updates on a natively closed call emit no second
		// closing row or CloseSpan. Non-final updates still reach
		// ToolNotification and SubagentFromToolCallUpdate without reviving
		// toolUpdateState.
		if StatusIsFinal(tcu.Status) {
			return
		}
		if c.b.hooks.ToolNotification != nil && c.b.hooks.ToolNotification(tcu) {
			return
		}
		if c.b.hooks.SubagentFromToolCallUpdate != nil {
			if obs := c.b.hooks.SubagentFromToolCallUpdate(tcu); obs != nil {
				c.applySubagentObservation(obs)
			}
		}
		return
	}
	_, admission := c.out.reserveToolTranscript(tcu.ToolCallID, false)
	defer admission.release()
	writer := admission.transcript(c.sink())
	sink := c.sink()
	c.enrichToolRequest(tcu.ToolCallID, incoming)
	// BEFORE the output hooks, because a claimed notification is not output: a
	// progress sentence and a platform event carry no chunk to count, and letting
	// them reach the merge below would fold an empty update into the stored row.
	//
	// A FINAL status still falls through. The hook claims an update by its
	// notification type alone and never reads the status, so a frame that carried
	// both would have returned before `completeTool`, `persistClosingTool` and
	// `CloseSpan` -- leaving the row a spinning card for the rest of the session,
	// with its result never stored and nothing logged.
	if c.b.hooks.ToolNotification != nil && c.b.hooks.ToolNotification(tcu) && !StatusIsFinal(tcu.Status) {
		return
	}
	if c.b.hooks.ToolOutput != nil {
		if out, ok := c.b.hooks.ToolOutput(tcu); ok {
			sink.ReportProgress(agent.OutputTotalProgress(tcu.ToolCallID, out.Total, out.TotalIsMinimum))
			// The content-bearing path below reports the tail of a provider whose
			// output rides in the update's own content, so an empty one here is a
			// provider with nothing extra to say rather than a call with no output.
			if out.Tail != "" {
				sink.ReportProgress(agent.OutputTailProgress(tcu.ToolCallID, out.Tail, out.TailLost))
			}
		}
	}
	originalUpdate := update
	update, tcu, ok = c.out.mergeToolUpdate(tcu.ToolCallID, incoming, StatusIsFinal(tcu.Status), originalUpdate)
	if !ok {
		return
	}

	// An update can identify a subagent without carrying content. Let the
	// provider inspect it before the early return for empty content.
	if c.b.hooks.SubagentFromToolCallUpdate != nil {
		if obs := c.b.hooks.SubagentFromToolCallUpdate(tcu); obs != nil {
			rowKey := c.applySubagentObservation(obs)
			c.rememberToolSubagentRow(tcu.ToolCallID, rowKey, obs)
			// A spawn recognized only HERE already opened a span at its
			// tool_call, so give that span back now. CloseSpan frees the column although the
			// subagent keeps running. The recorded span type survives it, so the
			// closing branch below still persists the real kind.
			//
			// Only before the final status. Freeing the column removes it from
			// the active set, so the closing branch would find nothing to mark
			// connector_end: the rail drawn for the whole call would stop
			// mid-transcript instead of ending. A spawn learned that late keeps
			// its span and closes it once, below.
			//
			// Only ONCE per tool call. The detector re-runs on every update, and
			// a provider that echoes its rawInput re-reports the spawn on each
			// one. Without the note, every later update would take the tracker
			// mutex and re-scan the active set to remove a span that is already
			// gone, for the whole subagent run.
			if !StatusIsFinal(tcu.Status) && ObservationIsSpawn(obs) &&
				!admission.usesCustomSpans() && c.out.markSpanReleased(tcu.ToolCallID) {
				sink.CloseSpan(tcu.ToolCallID)
			}
		}
	}

	switch tcu.Status {
	case "", "in_progress":
		// ACP tool output is cumulative. Count growth from the latest snapshot.
		full := ToolCallText(tcu.Content)
		if full == "" {
			return
		}
		limited := strings.HasPrefix(full, providerkit.LimitedOutputPrefix)
		if limited {
			full = strings.TrimPrefix(full, providerkit.LimitedOutputPrefix)
		}
		observed := c.b.ObserveCumulativeOutput(tcu.ToolCallID, full, limited)
		sink.ReportProgress(agent.OutputTotalProgress(tcu.ToolCallID, observed.Total, observed.Minimum))
		// The Agent Client Protocol sends the whole output on every update, so the
		// text above IS the tail. `limited` is the provider's own statement that it
		// dropped earlier bytes.
		sink.ReportProgress(agent.OutputTailProgress(tcu.ToolCallID, full, limited))
	case "completed", "failed", "cancelled":
		if _, claimed := c.out.claimFinalTool(tcu.ToolCallID); !claimed {
			return
		}
		c.completeToolOutput(tcu.ToolCallID)

		content := c.b.acpMessageContent(originalUpdate, update)
		// The reader stopped this turn, so the row reports the stop rather than the
		// status a cancelled call happens to carry. An agent can send `failed`
		// for a command the reader stopped, and `Error` states the wrong
		// cause. An empty completion states no cause.
		if c.b.acpInterruptRequested() {
			content.Completion = agent.MessageCompletionInterrupted
		}
		spans := admission.spans(sink)
		// The queue can retain the row behind a registry write that waits for
		// the reader's locks. The flush after the reader's dispatch writes it,
		// so a retained row is no failure.
		if err := c.persistClosingToolTo(writer, spans, tcu.ToolCallID, content); agent.OutputFailed(err) {
			slog.Error("persist acp tool_call_update", "agent_id", c.b.AgentID(), "status", tcu.Status, "error", err)
		}
	}
}

func (c *conversation) handlePlan(update json.RawMessage) {
	admission := c.out.reserveCurrentTranscript()
	defer admission.release()
	if err := admission.transcript(c.sink()).PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: update}, agent.SpanInfo{}); agent.OutputFailed(err) {
		slog.Error("persist acp plan", "agent_id", c.b.AgentID(), "child_agent_id", c.childAgentID, "error", err)
	}
}

// applySubagentObservation translates a provider hook's neutral observation
// into registry and child-transcript calls. A nil observation is a no-op. The shared ACP final-status map
// lives here so every provider agrees: completed->Completed, failed->Failed,
// cancelled->Stopped.
//
// A close-only observation (Mode == ModeCloseOnly) skips the upsert: it
// closes an existing row without first creating one. A closing update can arrive for any tool call.
// The detector sets the Mode explicitly instead of relying on which
// fields happen to be empty.
//
// The child agent is created through the sink of THIS conversation, so a
// subagent that a subagent spawns becomes a child of that subagent. Every
// registry write reaches the root owner whichever sink makes it.
func (c *conversation) applySubagentObservation(obs *SubagentObservation) string {
	sink := c.sink()
	if obs == nil || obs.RowKey == "" || sink == nil {
		return ""
	}
	b := c.b
	if obs.RegistryOnly {
		if err := c.applyRegistryObservation(obs); err != nil {
			slog.Warn("admit ACP registry observation", "provider", b.ProviderName(), "row_key", obs.RowKey, "error", err)
			return ""
		}
		return obs.RowKey
	}
	if obs.CloseRow && !obs.Status.IsFinished() {
		slog.Warn("refuse ACP registry close with a nonfinal status", "provider", b.ProviderName(), "row_key", obs.RowKey, "status", obs.Status)
		return ""
	}
	final := obs.CloseRow || obs.Status.IsFinished()
	// A refused row requires explicit successful validation before any observation write.
	childAgentID := ""
	validated := false
	if b.childIdentityRefused(obs.RowKey) || b.childIdentityRefused(obs.RenameFrom) {
		b.refuseChild(obs.RowKey)
		b.refuseChild(obs.RenameFrom)
		if obs.ChildAgentKey == "" {
			return ""
		}
		var err error
		childAgentID, err = c.resolveObservedChild(obs)
		if err != nil || childAgentID == "" {
			return ""
		}
		validated = true
	}
	rowKey := obs.RowKey
	promptKey := obs.RowKey
	// Rename an ordinary spawn before resolution so native final updates attach to one row.
	// A known refusal requires validation first and cannot authorize a rename by itself.
	if obs.RenameFrom != "" && obs.RenameFrom != obs.RowKey {
		promptKey = obs.RenameFrom
		if err := sink.RenameBackgroundTask(obs.RenameFrom, obs.RowKey); err != nil {
			slog.Warn("acp subagent rename failed", "provider", b.ProviderName(), "from", obs.RenameFrom, "to", obs.RowKey, "error", err)
			// Keep all later work on the row that still exists. Creating a child
			// under the new key after a failed rename would split one task in two.
			rowKey = obs.RenameFrom
		} else {
			// Update in-memory maps immediately after the registry rename commits so a
			// subsequent revival failure never leaves b.children or b.openRows on the old key.
			// Preserve closed markers while revival is still pending.
			b.renameChildConversation(obs.RenameFrom, obs.RowKey, obs.ReviveRow && !final)
			b.openRows.renamed(obs.RenameFrom, obs.RowKey)
		}
	}
	revived := false
	if obs.ReviveRow && !final && rowKey == obs.RowKey {
		if err := sink.ReviveBackgroundTask(rowKey); err != nil {
			providerkit.LogRegistryRefusal("acp", "revive subagent", err)
			return ""
		}
		revived = true
	}
	if !validated && (obs.ChildAgentKey != "" || obs.ChildSpawnSpanID != "") && rowKey == obs.RowKey {
		var err error
		childAgentID, err = c.resolveObservedChild(obs)
		if errors.Is(err, agent.ErrChildIdentityRefused) {
			return ""
		}
	}
	if childAgentID != "" {
		b.rememberChildAgent(rowKey, childAgentID, sink)
	}
	if revived {
		b.reopenChildRoute(rowKey)
		b.openRows.opened(rowKey)
	}
	if b.childIdentityRefused(rowKey) {
		return ""
	}
	if obs.Prompt != "" {
		b.subagentPrompts.Remember(obs.RowKey, obs.Prompt)
	}
	// Spend the remembered prompt only after successful child validation.
	// PersistChildPrompt keeps an existing transcript's first message.
	if childAgentID != "" {
		if prompt := b.subagentPrompts.Take(promptKey); prompt != "" {
			if err := sink.PersistChildPrompt(childAgentID, prompt); agent.OutputFailed(err) {
				slog.Warn("acp subagent prompt persist failed", "provider", b.ProviderName(), "row_key", rowKey, "error", err)
			}
		}
	}
	// A rename+close operates on the existing spawn row. It skips the upsert
	// because the rename already preserved the row's fields. A rename+revive
	// still upserts the revived fields onto obs.RowKey.
	if obs.Mode != ModeCloseOnly && (obs.RenameFrom == "" || revived) {
		if !final {
			if err := sink.UpsertBackgroundTask(registryObservationUpsert(*obs, rowKey, childAgentID, c.agentID())); err != nil {
				slog.Warn("acp subagent upsert failed", "provider", b.ProviderName(), "row_key", rowKey, "error", err)
			} else {
				b.openRows.opened(rowKey)
			}
		}
		if obs.ChildTranscriptPayload != nil && childAgentID != "" {
			if err := sink.PersistChildMessage(childAgentID, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, obs.ChildTranscriptPayload, agent.SpanInfo{}); agent.OutputFailed(err) {
				slog.Warn("acp subagent child persist failed", "provider", b.ProviderName(), "row_key", rowKey, "error", err)
			}
		}
		// A child update runs after the registry row and the child conversation
		// exist, so the route is known. A refused route stores nothing in the
		// parent; the child conversation itself logs.
		if obs.ChildUpdate != nil && !c.b.FeedChildUpdate(rowKey, obs.ChildUpdate) {
			slog.Debug("acp subagent child update reached no child conversation", "provider", c.b.ProviderName(), "row_key", rowKey)
		}
		if obs.ChildUpdate != nil && obs.ChildUpdateFlush {
			c.b.FinishChildTurn(rowKey)
		}
	}
	lookupOK := true
	reportFromValidatedChild := false
	if obs.Report.Text != "" || (obs.CloseRow && childAgentID == "") {
		var resolvedChildID string
		var found bool
		var err error
		resolvedChildID, _, found, err = sink.LookupBackgroundTask(rowKey)
		if err != nil {
			slog.Warn("acp subagent child lookup failed", "provider", b.ProviderName(), "row_key", rowKey, "error", err)
			lookupOK = false
		} else {
			// A final span-only child can be validated before its queued Upsert
			// creates the registry link. Use only that already resolved child.
			reportFromValidatedChild = final && childAgentID != "" && (!found || resolvedChildID == "")
			if childAgentID == "" {
				childAgentID = resolvedChildID
			}
		}
	}
	if b.childIdentityRefused(rowKey) {
		return ""
	}
	if obs.CloseRow {
		// Flush buffered native child rows before the report and registry completion.
		// The tool handler preserves the original native parent closing message.
		b.finishChildConversation(rowKey, obs.Status)
	}
	if b.childIdentityRefused(rowKey) {
		return ""
	}
	if obs.Report.Text != "" {
		if lookupOK && childAgentID != "" {
			write := agent.SubagentReportWrite{ReportID: obs.ReportID, Report: obs.Report}
			if reportFromValidatedChild {
				providerkit.PersistSubagentReport(sink.ChildSink(childAgentID), write)
			} else {
				providerkit.PersistChildSubagentReport(sink, agent.ChildSubagentReportWrite{RowKey: rowKey, Write: write})
			}
		}
	}
	if final {
		b.children.mu.Lock()
		cleanup := b.children.agents[rowKey]
		b.children.mu.Unlock()
		if cleanup.parent == nil && childAgentID != "" {
			cleanup = childAgentRef{id: childAgentID, parent: sink}
		}
		if err := c.appendFinalRegistryObservation(rowKey, *obs, childAgentID, cleanup); err != nil {
			slog.Warn("admit final ACP registry observation", "provider", b.ProviderName(), "row_key", rowKey, "error", err)
			return ""
		}
	}
	if obs.CloseRow {
		if b.childIdentityRefused(rowKey) {
			return ""
		}
		// The row is over, so an unspent prompt has no transcript left to open.
		//
		// Drop BOTH keys. The prompt was remembered under the key the SPAWN
		// carried, and a provider that learns the child's stable id only on the
		// closing update re-keys the row, so obs.RowKey here is
		// the new key and RenameFrom is the one the prompt sits under. Forgetting
		// only obs.RowKey deletes a key that was never inserted and leaves the
		// spawn's entry to accumulate for the life of the process.
		b.subagentPrompts.Forget(obs.RowKey)
		if obs.RenameFrom != "" {
			b.subagentPrompts.Forget(obs.RenameFrom)
		}
		// The admitted batch retains the exact native outcome and cleanup parent.
		b.forgetChild(rowKey)
	}
	return rowKey
}

// resolveObservedChild validates one native child through its creating delegate.
// Identity conflicts refuse both observation keys. Ordinary persistence failures stay transient.
func (c *conversation) resolveObservedChild(obs *SubagentObservation) (string, error) {
	spawnSpanID := obs.ChildSpawnSpanID
	if spawnSpanID == "" {
		spawnSpanID = obs.RowKey
		if obs.RenameFrom != "" {
			spawnSpanID = obs.RenameFrom
		}
	}
	id, err := c.sink().EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,

		SpawnSpanID: spawnSpanID, ProviderChildKey: obs.ChildAgentKey,
		Title: obs.Title, AgentSessionID: obs.ChildAgentSessionID,
	})
	if err != nil {
		slog.Warn("acp subagent ensure child failed", "provider", c.b.ProviderName(), "row_key", obs.RowKey, "error", err)
		if errors.Is(err, agent.ErrChildIdentityRefused) {
			c.b.refuseChild(obs.RowKey)
			c.b.refuseChild(obs.RenameFrom)
		}
		return "", err
	}
	return id, nil
}

// rememberToolRequest records the request row of one tool call, so a later
// update that revises its input can enrich that row.
func (c *conversation) rememberToolRequest(toolID string, content []byte, receipt *agent.TranscriptWriteReceipt, target *acpTranscriptTarget) {
	c.out.turnMu.Lock()
	defer c.out.turnMu.Unlock()
	if c.out.toolRequestContents == nil {
		c.out.toolRequestContents = make(map[string]*acpToolRequestContent)
	}
	c.out.toolRequestContents[toolID] = &acpToolRequestContent{original: append([]byte(nil), content...), receipt: receipt, target: target}
}

// noteToolRequestFields folds late request fields into the open tool call that
// states no input yet. The fs host uses it: a filesystem runtime opens the call
// with no rawInput and never revises it, so the host's own fs/* request is the
// first place the arguments appear -- exactly the late-input revision the
// supplement carries.
func (c *conversation) noteToolRequestFields(fields map[string]json.RawMessage) {
	toolID := c.out.latestOpenToolWithoutInput()
	if toolID == "" {
		return
	}
	c.enrichToolRequest(toolID, fields)
}

// notePermissionToolCall folds the input that a permission request states into
// the request row of the call that the request asks about. It folds each input
// field (rawInput and locations, see acpLateInputKeys) that the call never
// stated.
//
// The Agent Client Protocol types the toolCall of session/request_permission as
// a ToolCallUpdate. So the request can state input that the call did not. For a
// call that the reader refuses, the request can be the last frame that states
// the input: the agent never runs the tool, so no later update and no fs/*
// request states the arguments.
//
// A provider can open a streamed write_text_file with no input.
// It states the path only in a content diff and in the permission request. The
// refusal replaces the diff. Without this fold, no row of the refused call
// states the file.
//
// A field that the call stated keeps its value. The request row describes the
// call, and the permission request describes the dialog. In OpenCode 1.18, the
// rawInput of a permission request for an edit is the permission metadata
// (`{filepath, diff}`), not the arguments of the tool.
func (c *conversation) notePermissionToolCall(toolCallID string, toolCall map[string]json.RawMessage) {
	if fields := c.out.unstatedInputFields(toolCallID, toolCall); len(fields) > 0 {
		c.enrichToolRequest(toolCallID, fields)
	}
}

// enrichToolRequest publishes late input fields while the tool still runs.
// Output and completion remain on the result row.
func (c *conversation) enrichToolRequest(toolID string, fields map[string]json.RawMessage) {
	c.out.turnMu.Lock()
	previous := c.out.toolRequestContents[toolID]
	var admission *acpTranscriptAdmission
	if previous != nil {
		admission = previous.target.reserve()
	}
	c.out.turnMu.Unlock()
	if previous == nil {
		return
	}
	defer admission.release()
	writer := admission.transcript(c.sink())
	base := *previous
	pending := false
	if overlay, ok := writer.(PendingToolRequestWriter); ok {
		snapshot, found, err := overlay.ReadPendingToolRequest(previous.receipt)
		if err != nil {
			slog.Warn("read pending ACP tool input", "error", err)
			return
		}
		if found {
			base.original = snapshot.Content.Original
			base.supplemental = snapshot.Content.Supplemental
			base.revision = snapshot.Revision
			pending = true
		} else if previous.pending {
			stored, err := writer.ReadToolRequest(toolID)
			if err != nil || stored == nil {
				if err != nil {
					slog.Warn("read committed ACP tool input", "error", err)
				}
				return
			}
			base.original = stored.Content.Original
			base.supplemental = stored.Content.Supplemental
			base.revision = stored.Revision
		}
	}
	next, changed := revisedToolRequestSupplement(&base, fields)
	if !changed {
		return
	}
	var updated bool
	var err error
	if pending {
		updated, err = writer.(PendingToolRequestWriter).EnrichPendingToolRequest(previous.receipt, base.revision, base.original, next)
	} else {
		updated, err = writer.EnrichMessage(agent.MessageEnrichment{SpanID: toolID, OriginalContent: base.original, PreviousRevision: base.revision, SupplementalContent: next})
	}
	if err != nil {
		slog.Warn("publish updated ACP tool input", "error", err)
		return
	}
	if !updated {
		return
	}
	c.out.turnMu.Lock()
	if c.out.toolRequestContents[toolID] == previous {
		c.out.toolRequestContents[toolID] = &acpToolRequestContent{original: append([]byte(nil), base.original...), supplemental: append([]byte(nil), next...), revision: base.revision + 1, receipt: previous.receipt, target: previous.target, pending: pending}
	}
	c.out.turnMu.Unlock()
}
