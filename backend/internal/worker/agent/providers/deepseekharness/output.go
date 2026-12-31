package deepseekharness

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

const (
	deepseekEventJobRegistered = "job/registered"
	deepseekEventJobSettled    = "job/settled"
)

// These native records update internal state or repeat content that another event supplies.
// Only the Worker reads this drop list.
var silentSessionEvents = map[string]struct{}{
	"agent-preset/selected": {}, "approval/asked": {}, "approval/decided": {}, "approval/policy": {},
	contracts.DeepseekHarnessEventAssistantAttempt: {}, "command/done": {}, "command/run": {},
	"compaction/prune": {}, "compaction/summary": {}, "developer/message": {},
	"feedback/message-delete": {}, "feedback/message-put": {}, "feedback/record": {}, "hook/invoked": {},
	"image/offload": {}, "model/selection": {}, "permission/preset": {}, "request/header": {},
	"sandbox/mode": {}, "schedule/change": {}, "session-log-deepseek/delivery-accepted": {},
	"session/end-seed": {}, "session/title": {}, "session/title-llm-request": {}, "step/start": {}, "step/end": {},
	"subagent/descriptor": {}, "subagent/model-selection-policy": {}, "system/message": {},
	"team/member": {}, "team/message/delivered": {}, "team/message/queued": {}, "team/task": {},
	"tool/ptc-dispatch": {}, "tool/ptc-dispatch-start": {}, "web/deepseek-search-llm-request": {}, "workspace/changes": {},
}

type assistantMessageEventData struct {
	Turn     *int64 `json:"turn"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Message  struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
		} `json:"content"`
		Usage *nativeAssistantUsage `json:"usage"`
	} `json:"message"`
	Usage       *nativeAssistantUsage `json:"usage"`
	Interrupted bool                  `json:"interrupted"`
}

// handleSessionEvent preserves the original event bytes and native block order.
// The output queue owns retained writes. Only refused writes prevent cursor advancement.
func (a *Agent) handleSessionEvent(stream *sessionStream, raw []byte) error {
	var event sessionEvent
	if err := json.Unmarshal(raw, &event); err != nil || event.Type == "" || event.Seq == nil || *event.Seq < 0 || *event.Seq > maxSessionSequence || len(event.Data) == 0 {
		return fmt.Errorf("DeepSeek Harness sent an invalid Session event")
	}
	if *event.Seq <= stream.lastSeq {
		return nil
	}
	if a.IsDiscardingOutput() {
		stream.lastSeq = *event.Seq
		return nil
	}
	if err := a.applySessionEvent(stream, event, raw); !agent.OutputRetained(err) {
		return err
	}
	stream.lastSeq = *event.Seq
	return nil
}

func (a *Agent) applySessionEvent(stream *sessionStream, event sessionEvent, raw []byte) error {
	sink := a.streamSink(stream)
	content := agent.MessageContent{Original: raw, AgentSessionID: stream.sessionID, IdempotencyKey: fmt.Sprintf("session-event:%d", *event.Seq)}
	switch event.Type {
	case contracts.DeepseekHarnessEventTurnStart:
		stream.tools = 0
		stream.startedAt = event.Time
		a.beginReplyTurn(stream, event.Data)
		if stream.childAgentID == "" {
			a.setTurnState(true)
		} else if stream.replay != nil {
			stream.replay.sawTurnStart = true
			stream.replay.turnOpen = true
		} else {
			if err := a.childTurnState(stream.sessionID, true, agent.MessageCompletionComplete); err != nil {
				return err
			}
		}
	case contracts.DeepseekHarnessEventAssistantMessage:
		var data assistantMessageEventData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			return err
		}
		if stream.childAgentID == "" {
			a.retryResolution.Resolve(sink)
		}
		completion := agent.MessageCompletionComplete
		if data.Interrupted {
			completion = agent.MessageCompletionInterrupted
		}
		for index, block := range data.Message.Content {
			if block.Type == contracts.DeepseekHarnessContentTypeToolCall {
				continue
			}
			if block.Type != contracts.DeepseekHarnessContentTypeText && block.Type != contracts.DeepseekHarnessContentTypeReasoning {
				continue
			}
			fields := map[string]any{contracts.DeepseekHarnessSupplementBlockIndex: index}
			if stream.contextWindow > 0 {
				fields[contracts.DeepseekHarnessSupplementContextWindow] = stream.contextWindow
			}
			supplemental, err := encodeJSON(fields)
			if err != nil {
				return err
			}
			blockContent := content
			blockContent.IdempotencyKey += fmt.Sprintf(":block:%d", index)
			blockContent.Supplemental = supplemental
			blockContent.Completion = completion
			var reply *harnessReplyTurn
			if block.Type == contracts.DeepseekHarnessContentTypeText {
				reply = a.replyTurnForText(stream.sessionID, data.Turn)
			}
			if reply != nil {
				blockContent.NativeTurnID = reply.id
			}
			if err := sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, blockContent, agent.SpanInfo{}); !agent.OutputRetained(err) {
				return err
			}
			if reply != nil {
				reply.recordText(blockContent.IdempotencyKey)
			}
		}
		// Record token usage strictly once per assistant/message event outside
		// the per-block loop, never per :block:<idx> row.
		a.recordAssistantUsage(stream, event, data)
	case contracts.DeepseekHarnessEventUserMessage:
		var message struct {
			Source struct {
				Kind  string `json:"kind"`
				RPCID string `json:"rpcId"`
			} `json:"source"`
		}
		if err := json.Unmarshal(event.Data, &message); err != nil {
			if stream.childAgentID == "" {
				return err
			}
		} else {
			if message.Source.RPCID != "" {
				a.markPendingSteerDelivered(stream, message.Source.RPCID)
			}
			if message.Source.Kind == nativeUserSourceKind && message.Source.RPCID != "" {
				a.bindReplyInput(stream, message.Source.RPCID)
			}
			if stream.childAgentID != "" && isUnstoredChildSource(message.Source.Kind, message.Source.RPCID) {
				return sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, content, agent.SpanInfo{})
			}
		}
	case "agent/inbox/spliced":
		if err := a.handleInboxSplice(stream, event.Data); err != nil {
			return err
		}
	case contracts.DeepseekHarnessEventToolCall:
		var call struct {
			ID   string `json:"callId"`
			Name string `json:"name"`
			Turn *int64 `json:"turn"`
		}
		if err := json.Unmarshal(event.Data, &call); err != nil || call.ID == "" || call.Name == "" {
			return fmt.Errorf("DeepSeek Harness tool call has no identity")
		}
		if stream.childAgentID == "" {
			a.retryResolution.Resolve(sink)
		}
		stream.closedSpans.Reopen(call.ID)
		color := sink.ReserveSpanColor(call.ID, "")
		if err := sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{
			SpanID:    call.ID,
			SpanType:  call.Name,
			SpanColor: color,
			Opening:   true,
		}); !agent.OutputRetained(err) {
			return err
		}
		sink.SetSpanType(call.ID, call.Name)
		a.recordReplyToolCall(stream.sessionID, call.ID, call.Turn)
		stream.tools++
		stream.pendingOrder = append(stream.pendingOrder, call.ID)
		stream.pending[call.ID] = append([]byte(nil), raw...)
	case contracts.DeepseekHarnessEventToolResult:
		var result struct {
			Message struct {
				ID      string `json:"toolCallId"`
				IsError bool   `json:"isError"`
			} `json:"message"`
		}
		if err := json.Unmarshal(event.Data, &result); err != nil || result.Message.ID == "" {
			return fmt.Errorf("DeepSeek Harness tool result has no call identity")
		}
		id := result.Message.ID
		if stream.closedSpans.WasClosed(id) {
			return nil
		}
		completion := agent.MessageCompletionComplete
		if result.Message.IsError {
			completion = agent.MessageCompletionError
		}
		content.Completion = completion
		err := sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{SpanID: id, SpanType: sink.GetSpanType(id), Closing: true})
		if !agent.OutputRetained(err) {
			return err
		}
		if err := a.bindChildResult(stream, id, event.Data); err != nil {
			return err
		}
		delete(stream.pending, id)
		a.forgetReplyToolCall(stream.sessionID, id)
	case contracts.DeepseekHarnessEventTurnEnd:
		var end struct {
			Turn   *int64 `json:"turn"`
			Reason struct {
				Kind  string `json:"kind"`
				Error struct {
					Message string          `json:"message"`
					Code    json.RawMessage `json:"code"`
					Status  json.RawMessage `json:"status"`
				} `json:"error"`
			} `json:"reason"`
		}
		completion := agent.MessageCompletionError
		outcome := leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNSPECIFIED
		if err := json.Unmarshal(event.Data, &end); err != nil {
			if stream.childAgentID == "" {
				return err
			}
		} else {
			completion, outcome = classifyTurnEndReason(end.Reason.Kind)
		}
		if stream.childAgentID == "" {
			a.retryResolution.Reset()
			a.flushPendingErrors(end.Reason.Error.Message)
			a.lastTurnError = end.Reason.Error.Message
		}
		if completion == agent.MessageCompletionInterrupted {
			if err := a.finishPendingTools(stream, completion); err != nil {
				return err
			}
		}
		metadata, err := encodeJSON(map[string]any{contracts.MessageMetadataFieldDurationMs: max(int64(0), event.Time-stream.startedAt)})
		if err != nil {
			return err
		}
		content.Metadata = metadata
		content.Completion = completion
		content = agent.WithToolUseCount(content, int(stream.tools))
		if err := sink.PersistTurnEnd(content, agent.SpanInfo{}); !agent.OutputRetained(err) {
			return err
		}
		if completion == agent.MessageCompletionInterrupted {
			providerkit.ResetSpansAndProgress(sink)
		}
		a.finishReplyTurn(stream.sessionID, end.Turn, outcome)
		if stream.childAgentID == "" {
			failure := end.Reason.Error
			code, _ := providerkit.RawString(failure.Code)
			status, _ := providerkit.RawInt64(failure.Status)
			if completion == agent.MessageCompletionError && code == "QUOTA" && status == 429 && event.Time > 0 {
				observedAt := time.UnixMilli(event.Time).UTC()
				providerkit.ScheduleReportedQuotaReset(a.sink, failure.Message, observedAt, event.Data)
				a.recordQuotaError(observedAt)
			} else if completion == agent.MessageCompletionComplete {
				a.sink.CancelUsageLimitRetry(nil)
			}
			a.setTurnState(false)
		} else if stream.replay != nil {
			stream.replay.turnOpen = false
			stream.replay.lastCompletion = completion
		} else {
			if err := a.childTurnState(stream.sessionID, false, completion); err != nil {
				return err
			}
		}
	case contracts.DeepseekHarnessEventRequestContext:
		stream.learnContextWindow(event.Data)
	case contracts.DeepseekHarnessEventCompactionStart:
		trigger := "auto"
		if providerkit.StringField(event.Data, "sourceCommandId") != "" {
			trigger = "manual"
		}
		stream.compactionLive = true
		providerkit.PublishCompaction(sink, trigger)
	case contracts.DeepseekHarnessEventCompactionEnd, contracts.DeepseekHarnessEventLlmRetry:
		// The shared membership table selects the notification write below.
	case contracts.DeepseekHarnessEventHookResult:
		// dsh-hook-protocol/events derives these fields from the hook process and its decision.
		var result struct {
			Decision string `json:"decision"`
			ExitCode *int64 `json:"exitCode"`
			Stderr   string `json:"stderrSummary"`
		}
		if err := json.Unmarshal(event.Data, &result); err != nil {
			return sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{})
		}
		blocked := result.Decision == contracts.DeepseekHarnessHookDecisionBlock || result.Decision == contracts.DeepseekHarnessHookDecisionDeny || result.Decision == contracts.DeepseekHarnessHookDecisionStop
		failed := result.ExitCode != nil && *result.ExitCode != 0 || result.ExitCode == nil && strings.TrimSpace(result.Stderr) != ""
		if !blocked && !failed {
			return nil
		}
	case contracts.DeepseekHarnessEventDeliverablesPresented:
		// The native file list is transcript content, including files from nested tool calls.
	case contracts.DeepseekHarnessEventLlmRetryStarted:
		// The retry event supplies the attempt count and diagnostic.
	case contracts.DeepseekHarnessEventPlanMode:
		if stream.childAgentID == "" {
			var state struct {
				Active bool `json:"active"`
			}
			if err := json.Unmarshal(event.Data, &state); err != nil {
				return err
			}
			mode := contracts.DeepseekHarnessModeAct
			if state.Active {
				mode = contracts.DeepseekHarnessModePlan
			}
			a.Mu.Lock()
			a.mode = mode
			a.Mu.Unlock()
			a.sink.UpdatePermissionMode(mode)
		}
	case contracts.DeepseekHarnessEventGoalChange:
		if stream.childAgentID == "" {
			return a.applyGoalEvent(event.Data, false)
		}
	case contracts.DeepseekHarnessEventSubagentCatalog:
		return a.beginChild(stream, event.Data)
	case contracts.DeepseekHarnessEventWorkflowStart, contracts.DeepseekHarnessEventWorkflowEnd, contracts.DeepseekHarnessEventWorkflowAgentStart, contracts.DeepseekHarnessEventWorkflowAgentEnd:
		return a.workflowEvent(stream, event.Type, event.Data)
	case deepseekEventJobRegistered:
		if stream.replay != nil {
			return nil
		}
		return applyJobRegistered(sink, event.Data)
	case deepseekEventJobSettled:
		return applyJobSettled(sink, event.Data)
	case contracts.DeepseekHarnessEventTodoWrite:
		content.Completion = agent.MessageCompletionComplete
		return sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{})
	default:
		if _, silent := silentSessionEvents[event.Type]; silent {
			return nil
		}
		return sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{})
	}
	if slices.Contains(contracts.DeepseekHarnessNotificationEventMembers, event.Type) {
		if _, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content); !agent.OutputRetained(err) {
			return err
		}
		if event.Type == contracts.DeepseekHarnessEventCompactionEnd {
			providerkit.EndCompaction(sink)
			stream.compactionLive = false
		} else if event.Type == contracts.DeepseekHarnessEventLlmRetry && stream.childAgentID == "" {
			a.retryResolution.NoteRetry()
		}
	}
	return nil
}

// learnContextWindow takes the context window, provider, and model from the data of a
// native `request/context` event. The native process states these when the provider, the
// model, or the window changes, and the usage of an assistant message states none, so the
// Worker keeps the last valid values of the Session. A window that is not a positive safe
// integer leaves the last valid window.
func (s *sessionStream) learnContextWindow(data []byte) {
	var request struct {
		ContextWindow *int64 `json:"contextWindow"`
		Provider      string `json:"provider"`
		Model         string `json:"model"`
	}
	if json.Unmarshal(data, &request) == nil {
		if request.ContextWindow != nil {
			s.setContextWindow(*request.ContextWindow)
		}
		if p := strings.TrimSpace(request.Provider); p != "" {
			s.provider = p
		}
		if m := strings.TrimSpace(request.Model); m != "" {
			s.model = m
		}
	}
}

// seedContextWindow takes the window of a Session from the `contextPressure` projection of its
// snapshot, so a resumed Session states its window before its next `request/context` event.
// The native process emits that event only when the window changes. An event that the Worker saw
// states the same window, so a stream that has a window keeps it.
func (s *sessionStream) seedContextWindow(projections map[string]json.RawMessage) {
	if s.contextWindow > 0 {
		return
	}
	var pressure struct {
		ContextWindow *int64 `json:"contextWindow"`
	}
	if json.Unmarshal(projections["contextPressure"], &pressure) == nil && pressure.ContextWindow != nil {
		s.setContextWindow(*pressure.ContextWindow)
	}
}

// setContextWindow keeps a positive window that a native JavaScript number can state exactly.
// The browser rejects a larger count, so the Worker never sends one.
func (s *sessionStream) setContextWindow(window int64) {
	if window > 0 && window <= maxSessionSequence {
		s.contextWindow = window
	}
}

const (
	inboxTargetNextStep = "next-step"
	inboxTargetNextTurn = "next-turn"
)

type inboxItem struct {
	ID    string
	RPCID string
}

type inboxSpliceItem struct {
	ID     string `json:"id"`
	Source struct {
		RPCID string `json:"rpcId"`
	} `json:"source"`
}

func toInboxItems(raw []inboxSpliceItem) []inboxItem {
	if len(raw) == 0 {
		return nil
	}
	items := make([]inboxItem, 0, len(raw))
	for _, item := range raw {
		items = append(items, inboxItem{
			ID:    strings.TrimSpace(item.ID),
			RPCID: strings.TrimSpace(item.Source.RPCID),
		})
	}
	return items
}

// seedInbox initializes the stream's inbox mirror from a snapshot's inbox projection.
func (s *sessionStream) seedInbox(projections map[string]json.RawMessage) {
	raw, present := projections["inbox"]
	if !present || len(raw) == 0 {
		return
	}
	var snapshot struct {
		NextStep []inboxSpliceItem `json:"next-step"`
		NextTurn []inboxSpliceItem `json:"next-turn"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return
	}
	s.inbox = map[string][]inboxItem{
		inboxTargetNextStep: toInboxItems(snapshot.NextStep),
		inboxTargetNextTurn: toInboxItems(snapshot.NextTurn),
	}
}

// handleInboxSplice records inserted inbox item identities and settles canceled
// pending steers for both root and continuable child streams.
// The caller holds dispatchMu.
func (a *Agent) handleInboxSplice(stream *sessionStream, data json.RawMessage) error {
	var splice struct {
		Target       string            `json:"target"`
		Start        int               `json:"start"`
		RemovedCount int               `json:"removedCount"`
		Inserted     []inboxSpliceItem `json:"inserted"`
		Outcome      string            `json:"outcome"`
	}
	if err := json.Unmarshal(data, &splice); err != nil {
		return err
	}
	target := steerTarget{
		sessionID: stream.sessionID,
		isChild:   stream.childAgentID != "",
		sink:      a.streamSink(stream),
	}
	if len(splice.Inserted) > 0 {
		a.Mu.Lock()
		if steers := a.pendingSteersPtrLocked(target); steers != nil {
			for _, item := range splice.Inserted {
				id := strings.TrimSpace(item.ID)
				rpcID := strings.TrimSpace(item.Source.RPCID)
				if id == "" || rpcID == "" {
					continue
				}
				for _, steer := range *steers {
					if steer.requestID == rpcID {
						steer.itemID = id
					}
				}
			}
		}
		a.Mu.Unlock()
	}

	queueName := splice.Target
	if queueName == "" {
		queueName = inboxTargetNextStep
	}
	var removed []inboxItem
	var nextQueue []inboxItem
	updateInbox := queueName == inboxTargetNextStep || queueName == inboxTargetNextTurn
	if updateInbox {
		queue := stream.inbox[queueName]
		if splice.Start >= 0 && splice.RemovedCount >= 0 && splice.Start <= len(queue) {
			deleteCount := min(splice.RemovedCount, len(queue)-splice.Start)
			removed = slices.Clone(queue[splice.Start : splice.Start+deleteCount])
			inserted := toInboxItems(splice.Inserted)
			nextQueue = make([]inboxItem, 0, len(queue)-deleteCount+len(inserted))
			nextQueue = append(nextQueue, queue[:splice.Start]...)
			nextQueue = append(nextQueue, inserted...)
			nextQueue = append(nextQueue, queue[splice.Start+deleteCount:]...)
		} else {
			updateInbox = false
		}
	}

	if splice.Outcome == "canceled" && stream.replay == nil && len(removed) > 0 {
		keptIDs := make(map[string]struct{}, len(splice.Inserted))
		keptRPCIDs := make(map[string]struct{}, len(splice.Inserted))
		for _, item := range splice.Inserted {
			if id := strings.TrimSpace(item.ID); id != "" {
				keptIDs[id] = struct{}{}
			}
			if rpcID := strings.TrimSpace(item.Source.RPCID); rpcID != "" {
				keptRPCIDs[rpcID] = struct{}{}
			}
		}
		var dropped []*pendingSteer
		seen := make(map[*pendingSteer]struct{})
		a.Mu.Lock()
		if steers := a.pendingSteersPtrLocked(target); steers != nil {
			for _, item := range removed {
				if _, kept := keptIDs[item.ID]; item.ID != "" && kept {
					continue
				}
				if _, kept := keptRPCIDs[item.RPCID]; item.RPCID != "" && kept {
					continue
				}
				for _, steer := range *steers {
					if steer.delivered || steer.resolved {
						continue
					}
					if (item.ID != "" && steer.itemID == item.ID) || (item.RPCID != "" && steer.requestID == item.RPCID) {
						if _, duplicate := seen[steer]; !duplicate {
							seen[steer] = struct{}{}
							dropped = append(dropped, steer)
						}
					}
				}
			}
		}
		a.Mu.Unlock()
		var failures error
		for _, steer := range dropped {
			failures = errors.Join(failures, a.settleDroppedSteerLocked(target, steer))
		}
		if failures != nil {
			return failures
		}
	}

	if updateInbox {
		if stream.inbox == nil {
			stream.inbox = map[string][]inboxItem{}
		}
		stream.inbox[queueName] = nextQueue
	}
	return nil
}

// Source kinds of a native user message that the Worker stores in a child tab. A person or the
// parent agent wrote each one. The native process also injects the instruction file, the runtime
// context and notices as user messages, and each of those has another kind.
const (
	// nativeUserSourceKind is a prompt: the task that the parent agent gave the child, or a
	// prompt that a client sent.
	nativeUserSourceKind = "user"
	// nativeAgentMessageSourceKind is a later input that the parent agent sent to a continuable
	// child with `send_message`.
	nativeAgentMessageSourceKind = "agent-message"
)

// isUnstoredChildSource reports whether a native user message of a child Session is an input that
// LeapMux stored nowhere else. The root Session stores no native user message, because LeapMux
// stores the message of the reader itself. A child reports every input as a native user message.
// The Worker therefore keeps one only when nothing at LeapMux stored it: the task that the parent
// agent gave the child, and each message that the parent sent later. A prompt that a client sent
// carries `rpcId`, and the native process is private to this Worker, so LeapMux stored each such
// prompt already. A message that states no readable source is not an input that LeapMux can
// attribute.
// Source: `@deepseek-ai/dsh` 0.2.0-rc.2 (dsh-api-session-controller prompt, dsh-subagent).
func isUnstoredChildSource(kind, rpcID string) bool {
	if rpcID != "" {
		return false
	}
	return kind == nativeUserSourceKind || kind == nativeAgentMessageSourceKind
}

func classifyTurnEndReason(kind string) (agent.MessageCompletion, leapmuxv1.AgentInputTurnOutcome) {
	switch kind {
	case "completed", "max-tokens":
		return agent.MessageCompletionComplete, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED
	case "interrupted", "aborted":
		return agent.MessageCompletionInterrupted, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED
	case "blocked", "error":
		return agent.MessageCompletionError, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED
	default:
		return agent.MessageCompletionError, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNSPECIFIED
	}
}

func (a *Agent) finishPendingTools(stream *sessionStream, completion agent.MessageCompletion) error {
	sink := a.streamSink(stream)
	discarding := a.IsDiscardingOutput()
	for _, id := range stream.pendingOrder {
		raw, exists := stream.pending[id]
		if !exists {
			continue
		}
		if !discarding && sink != nil {
			var event sessionEvent
			if err := json.Unmarshal(raw, &event); err != nil || event.Seq == nil {
				return fmt.Errorf("DeepSeek Harness pending tool has no native sequence")
			}
			content := agent.MessageContent{Original: raw, AgentSessionID: stream.sessionID, Completion: completion, IdempotencyKey: fmt.Sprintf("session-event:%d:retained-close", *event.Seq)}
			if err := sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{SpanID: id, SpanType: sink.GetSpanType(id), Closing: true}); !agent.OutputRetained(err) {
				return err
			}
		}
		stream.closedSpans.MarkClosed(id)
		if sink != nil {
			if discarding {
				sink.CloseSpan(id)
			}
			sink.ReportProgress(agent.CompleteOutputProgress(id))
		}
		delete(stream.pending, id)
	}
	stream.pendingOrder = nil
	return nil
}

// Model text and tool arguments contribute only to the counter until the native block arrives.
func (a *Agent) handleAssistantStream(stream *sessionStream, raw []byte) error {
	var frame struct {
		Type      string `json:"type"`
		AttemptID string `json:"attemptId"`
		Chunk     struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Arguments string `json:"argumentsDelta"`
		} `json:"chunk"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return err
	}
	if frame.Type != "chunk" {
		return nil
	}
	text := frame.Chunk.Text
	if text == "" {
		text = frame.Chunk.Arguments
	}
	if text != "" {
		a.streamSink(stream).ReportProgress(agent.ModelTextProgress(frame.AttemptID, text))
		if stream.childAgentID == "" && a.sideQuestionText != nil && (frame.Chunk.Type == contracts.DeepseekHarnessContentTypeText || frame.Chunk.Type == "text_delta") && frame.Chunk.Text != "" {
			a.sideQuestionText(frame.Chunk.Text)
		}
	}
	return nil
}

const deepseekJobRowPrefix = "deepseek-job:"

type deepseekJobIdentity struct {
	JobID string `json:"jobId"`
	ID    string `json:"id"`
}

func (j deepseekJobIdentity) id() string {
	if id := strings.TrimSpace(j.JobID); id != "" {
		return id
	}
	return strings.TrimSpace(j.ID)
}

func applyJobRegistered(sink agent.ProviderServices, raw []byte) error {
	var job struct {
		deepseekJobIdentity
		Command     string `json:"command"`
		Label       string `json:"label"`
		Description string `json:"description"`
	}
	if json.Unmarshal(raw, &job) != nil {
		return nil
	}
	jobID := job.id()
	if jobID == "" {
		return nil
	}
	title := strings.TrimSpace(job.Command)
	titleIsCommand := title != ""
	if title == "" {
		title = strings.TrimSpace(job.Label)
	}
	if title == "" {
		title = strings.TrimSpace(job.Description)
	}
	if title == "" {
		title = jobID
	}
	return sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:         deepseekJobRowPrefix + jobID,
		Kind:           bgtask.KindShell,
		Title:          title,
		TitleIsCommand: titleIsCommand,
		Status:         bgtask.StatusRunning,
	})
}

func applyJobSettled(sink agent.ProviderServices, raw []byte) error {
	var job struct {
		deepseekJobIdentity
		Status   string `json:"status"`
		Outcome  string `json:"outcome"`
		ExitCode *int   `json:"exitCode"`
	}
	if json.Unmarshal(raw, &job) != nil {
		return nil
	}
	jobID := job.id()
	if jobID == "" {
		return nil
	}
	status := bgtask.StatusSucceeded
	word := strings.TrimSpace(job.Outcome)
	if word == "" {
		word = strings.TrimSpace(job.Status)
	}
	switch word {
	case "completed", "succeeded", "success", "ok":
		status = bgtask.StatusSucceeded
	case "cancelled", "canceled", "aborted", "interrupted":
		status = bgtask.StatusInterrupted
	case "killed", "stopped":
		status = bgtask.StatusStopped
	case "failed", "error", "timed_out", "timeout":
		status = bgtask.StatusFailed
	case "":
		if job.ExitCode != nil && *job.ExitCode != 0 {
			status = bgtask.StatusFailed
		}
	default:
		status = bgtask.StatusEndedWithUnknownOutcome
	}
	return sink.CloseBackgroundTask(deepseekJobRowPrefix+jobID, status)
}
