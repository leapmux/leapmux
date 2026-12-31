package antigravity

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func stepMessageKey(cascadeID string, index int) string {
	return fmt.Sprintf("antigravity:%s:%d", cascadeID, index)
}

func (a *Agent) applyStep(state *cascadeState, index int, step antigravityStep, raw json.RawMessage) error {
	if a.IsDiscardingOutput() {
		return nil
	}
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return nil
	}
	record := state.steps[index]
	if record == nil {
		record = &stepState{}
		state.steps[index] = record
	}
	if record.consumed {
		record.modelUsage = step.Metadata.ModelUsage
		shouldRecordUsage := !record.usageRecorded &&
			step.Type == contracts.AntigravityStepTypePlannerResponse &&
			step.Metadata.ModelUsage.hasTokens()
		a.Mu.Unlock()
		if shouldRecordUsage {
			a.recordPlannerStepUsage(state, index, step)
		}
		return nil
	}
	previousStatus := record.status
	record.status = step.Status
	record.executionID = step.Metadata.ExecutionID
	record.plannerResponse = step.Type == contracts.AntigravityStepTypePlannerResponse
	record.raw = append(json.RawMessage(nil), raw...)
	record.modelUsage = step.Metadata.ModelUsage
	record.toolStep = isToolStep(step)
	record.finish = step.Type == contracts.AntigravityStepTypeFinish
	spanID := record.spanID
	if spanID == "" {
		spanID = step.Metadata.ToolCall.ID
		if spanID == "" {
			spanID = fmt.Sprintf("antigravity-step-%d", index)
		}
		record.spanID = spanID
	}
	a.Mu.Unlock()

	if step.Type == contracts.AntigravityStepTypePlannerResponse {
		a.applyPlannerResponse(state, index, step)
	}
	a.linkChildren(state, index, step)
	if step.runsWorkflow() && !isOpenStepStatus(step.Status) {
		a.retireWorkflowAgents(state, index, step.Status)
	}
	if step.Type == contracts.AntigravityStepTypeErrorMessage && !isOpenStepStatus(step.Status) {
		a.Mu.Lock()
		state.heldErrorStep = append(json.RawMessage(nil), raw...)
		state.retryPending = false
		a.Mu.Unlock()
	}
	if !a.acceptsCascadeUpdate(state) {
		return nil
	}
	if isOpenStepStatus(step.Status) {
		interactionSpanID := ""
		if isToolStep(step) {
			if err := a.persistLiveStep(state, index, raw, spanID); err != nil {
				return err
			}
			interactionSpanID = spanID
		}
		if step.Status == contracts.AntigravityStepStatusWaiting {
			a.registerInteraction(state, index, step, interactionSpanID)
		} else if previousStatus == contracts.AntigravityStepStatusWaiting {
			a.withdrawInteraction(state, index)
		}
		if interactionSpanID != "" {
			if output := step.RunCommand.CombinedOutput.Full; output != "" {
				state.sink.ReportProgress(agent.OutputTailProgress(spanID, output, false))
			}
		}
		return nil
	}
	if previousStatus == contracts.AntigravityStepStatusWaiting {
		a.withdrawInteraction(state, index)
	}
	return a.persistStep(state, index, step, raw)
}

func (a *Agent) persistLiveStep(state *cascadeState, index int, raw json.RawMessage, spanID string) error {
	if a.IsDiscardingOutput() {
		return nil
	}
	a.Mu.Lock()
	record := state.steps[index]
	if record == nil || record.liveOutputAccepted {
		a.Mu.Unlock()
		return nil
	}
	record.liveOutputAccepted = true
	a.Mu.Unlock()
	cleaned, err := scrubStep(raw, "")
	if err != nil {
		a.Mu.Lock()
		record.liveOutputAccepted = false
		a.Mu.Unlock()
		slog.Error("antigravity scrub live step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", err)
		return err
	}
	err = providerkit.OpenToolSpan(state.sink, agent.MessageContent{
		Original: cleaned, AgentSessionID: state.id, IdempotencyKey: stepMessageKey(state.id, index) + ":live",
	}, spanID, contracts.AntigravityFrameStep, false)
	if !agent.OutputRetained(err) {
		a.Mu.Lock()
		record.liveOutputAccepted = false
		a.Mu.Unlock()
		slog.Error("antigravity persist live step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", err)
		return err
	}
	return nil
}

func isToolStep(step antigravityStep) bool {
	switch step.Type {
	case contracts.AntigravityStepTypePlannerResponse, contracts.AntigravityStepTypeUserInput,
		contracts.AntigravityStepTypeSystemMessage, contracts.AntigravityStepTypeErrorMessage,
		contracts.AntigravityStepTypeCheckpoint:
		return false
	default:
		return true
	}
}

func (response antigravityPlannerResponse) rawText() string {
	if !blankPlannerText(response.ModifiedResponse) {
		return response.ModifiedResponse
	}
	if !blankPlannerText(response.Response) {
		return response.Response
	}
	return ""
}

func (response antigravityPlannerResponse) rawThinkingText() string {
	if blankPlannerText(response.Thinking) {
		return ""
	}
	return response.Thinking
}

func (response antigravityPlannerResponse) visibleContent() (text, thinking string) {
	if rawText := response.rawText(); rawText != "" {
		processed := preprocessAntigravityPlannerMarkdown(rawText)
		if !blankPlannerText(processed) {
			text = processed
		}
	}
	if rawThinking := response.rawThinkingText(); rawThinking != "" {
		processed := preprocessAntigravityPlannerMarkdown(rawThinking)
		if !blankPlannerText(processed) {
			thinking = processed
		}
	}
	return text, thinking
}

// Treat Unicode whitespace and the byte order mark as blank in both renderers.
func blankPlannerText(text string) bool {
	return strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }) == ""
}

func (a *Agent) applyPlannerResponse(state *cascadeState, index int, step antigravityStep) {
	text := step.PlannerResponse.rawText()
	thinking := step.PlannerResponse.rawThinkingText()
	recovered := text != "" || thinking != "" ||
		step.Status == contracts.AntigravityStepStatusDone && len(step.PlannerResponse.ToolCalls) > 0
	scope := stepMessageKey(state.id, index)
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return
	}
	record := state.steps[index]
	previousThinking := record.thinking
	record.thinking = thinking
	previous := record.text
	record.text = text
	resolveRetry := recovered && state.retryPending
	if recovered {
		state.retryPending = false
		state.heldErrorStep = nil
	}
	a.Mu.Unlock()
	publish := func(key, previous, current string) {
		delta, extends := strings.CutPrefix(current, previous)
		if !extends {
			state.sink.ReportProgress(agent.ResetModelScopeProgress(key))
		}
		if delta != "" {
			state.sink.ReportProgress(agent.ModelTextProgress(key, delta))
		}
	}
	publish(scope+":thinking", previousThinking, thinking)
	publish(scope, previous, text)
	if state.parent == nil && a.sideQuestionText != nil {
		if delta, extends := strings.CutPrefix(text, previous); extends && delta != "" {
			a.sideQuestionText(delta)
		}
	}
	if resolveRetry {
		persistCascadeNotification(state, map[string]string{contracts.NotificationFieldType: contracts.NotificationTypeApiRetryResolved})
	}
}

func (a *Agent) persistStep(state *cascadeState, index int, step antigravityStep, raw json.RawMessage) error {
	if a.IsDiscardingOutput() {
		return nil
	}
	a.Mu.Lock()
	record := state.steps[index]
	if record == nil {
		record = &stepState{status: step.Status, toolStep: isToolStep(step)}
		state.steps[index] = record
	}
	if record.consumed {
		a.Mu.Unlock()
		return nil
	}
	interrupted := state.interrupted
	manualCheckpoint := step.Type == contracts.AntigravityStepTypeCheckpoint && step.Metadata.ExecutionID != "" &&
		state.manualCompactionExecutionID != nil && *state.manualCompactionExecutionID == step.Metadata.ExecutionID
	spanID := ""
	if isToolStep(step) {
		spanID = record.spanID
	}
	a.Mu.Unlock()

	splitPlannerResponse := false
	hasReplyText := false
	compactionTrigger := ""
	landmark := leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
	switch step.Type {
	case contracts.AntigravityStepTypePlannerResponse:
		// Record durable 5-bucket usage strictly once per completed PLANNER_RESPONSE
		// step before checking for textless early exit or splitting into :thinking + text.
		if step.Metadata.ModelUsage.hasTokens() {
			a.recordPlannerStepUsage(state, index, step)
		}
		plannerText, plannerThinking := step.PlannerResponse.visibleContent()
		hasReplyText = plannerText != ""
		if plannerText == "" && plannerThinking == "" {
			a.finalizeStep(state, index, step, spanID, false)
			return nil
		}
		splitPlannerResponse = plannerText != "" && plannerThinking != ""
	case contracts.AntigravityStepTypeUserInput:
		if state.parent == nil && step.Status == contracts.AntigravityStepStatusDone {
			for _, item := range step.UserInput.Items {
				info := item.Item.SlashCommand.Info
				if info.Name == antigravityCompactCommand && info.Type == antigravitySystemSlashCommand {
					a.beginManualCompaction(state, step.Metadata.ExecutionID)
					break
				}
			}
		}
		if err := a.bindInputEcho(state, index, step); err != nil {
			return err
		}
		if state.parent == nil || slices.Contains(step.UserInput.Tags, antigravityQueueInputTag) {
			a.consumeStep(state, index)
			return nil
		}
	case contracts.AntigravityStepTypeSystemMessage:
		message := step.SystemMessage.AgentMessage
		if message == nil || message.HideFromUser || message.Content == "" {
			a.consumeStep(state, index)
			return nil
		}
		toolName := message.SourceMetadata.Tool.ToolCall.Name
		isCommandNotification := step.SystemMessage.EventType == contracts.AntigravitySystemMessageEventTypeTaskNotification &&
			toolName == contracts.AntigravityToolRunCommand
		if toolName != contracts.AntigravityToolInvokeSubagent && !isCommandNotification {
			if blankPlannerText(message.Content) || blankPlannerText(preprocessAntigravityPlannerMarkdown(message.Content)) {
				a.consumeStep(state, index)
				return nil
			}
		}
		if toolName != contracts.AntigravityToolInvokeSubagent &&
			step.SystemMessage.EventType != contracts.AntigravitySystemMessageEventTypeTaskNotification {
			landmark = leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT
		}
	case contracts.AntigravityStepTypeErrorMessage:
		a.consumeStep(state, index)
		return nil
	case contracts.AntigravityStepTypeCheckpoint:
		if step.Status != contracts.AntigravityStepStatusDone {
			a.consumeStep(state, index)
			if manualCheckpoint {
				outcome := providerkit.CompactionEndFailed
				if step.Status == contracts.AntigravityStepStatusCanceled {
					outcome = providerkit.CompactionEndAborted
				}
				a.endManualCompaction(state, outcome)
			}
			return nil
		}
		if manualCheckpoint {
			compactionTrigger = "manual"
		}
		landmark = leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION
	}
	cleaned, err := scrubStep(raw, compactionTrigger)
	if err != nil {
		slog.Error("antigravity scrub step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", err)
		return err
	}
	span := agent.SpanInfo{}
	if spanID != "" {
		span = agent.SpanInfo{SpanID: spanID, SpanType: contracts.AntigravityFrameStep, Closing: true}
	}
	completion := agent.MessageCompletionComplete
	if interrupted {
		completion = agent.MessageCompletionInterrupted
	} else if step.Status == contracts.AntigravityStepStatusCanceled {
		completion = agent.MessageCompletionInterrupted
	} else if step.Status == contracts.AntigravityStepStatusError && !stepDeclined(step) {
		completion = agent.MessageCompletionError
	}
	content := agent.MessageContent{
		Original: cleaned, Completion: completion, AgentSessionID: state.id,
		IdempotencyKey: stepMessageKey(state.id, index),
		NativeTurnID:   step.Metadata.ExecutionID,
		LandmarkKind:   landmark,
	}
	contents := []agent.MessageContent{content}
	if splitPlannerResponse {
		thinkingRaw, splitErr := plannerThinkingOnly(cleaned)
		if splitErr != nil {
			slog.Error("antigravity split planner thinking", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", splitErr)
			return splitErr
		}
		thinking := content
		thinking.Original = thinkingRaw
		thinking.IdempotencyKey += ":thinking"
		contents = []agent.MessageContent{thinking, content}
	}
	messages := make([]agent.TranscriptMessage, 0, len(contents))
	for _, item := range contents {
		messages = append(messages, agent.TranscriptMessage{Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, Content: item, Span: span})
	}
	if err := agent.PersistTranscriptBatch(state.sink, messages); !agent.OutputRetained(err) {
		slog.Error("antigravity persist step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", index, "error", err)
		return err
	}
	a.finalizeStep(state, index, step, spanID, hasReplyText)
	if manualCheckpoint {
		a.endManualCompaction(state, providerkit.CompactionEndCompleted)
	}
	return nil
}

func (a *Agent) beginManualCompaction(state *cascadeState, executionID string) {
	publication := state.sink.CaptureMessage(agent.MessageContent{AgentSessionID: state.id}, agent.SpanInfo{}).Publication
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed || state.manualCompactionExecutionID != nil {
		a.Mu.Unlock()
		return
	}
	state.manualCompactionExecutionID = &executionID
	a.Mu.Unlock()
	if publication != nil {
		publication.Owner().PublishSessionInfo(map[string]any{contracts.SessionInfoKeyCompaction: map[string]any{contracts.CompactionFieldTrigger: "manual"}})
	}
}

func (a *Agent) endManualCompaction(state *cascadeState, outcome providerkit.CompactionEndOutcome) {
	a.Mu.Lock()
	wasCompacting := state.manualCompactionExecutionID != nil
	state.manualCompactionExecutionID = nil
	a.Mu.Unlock()
	if wasCompacting {
		if outcome != providerkit.CompactionEndCompleted && !a.IsDiscardingOutput() {
			persistCascadeNotification(state, map[string]string{
				contracts.NotificationFieldType:    contracts.NotificationTypeCompactionEnded,
				contracts.NotificationFieldOutcome: string(outcome),
			})
		}
		if publication := state.sink.CaptureMessage(agent.MessageContent{AgentSessionID: state.id}, agent.SpanInfo{}).Publication; publication != nil {
			publication.Owner().PublishSessionInfo(map[string]any{contracts.SessionInfoKeyCompaction: nil})
		}
	}
}

func persistCascadeNotification(state *cascadeState, fields map[string]string) {
	raw, _ := json.Marshal(fields)
	if _, err := state.sink.PersistWorkerNotification(agent.MessageContent{Original: raw, AgentSessionID: state.id}); agent.OutputFailed(err) {
		slog.Warn("Antigravity could not retain a cascade notification", "cascade_id", state.id, "error", err)
	}
}

func (a *Agent) finalizeStep(state *cascadeState, index int, step antigravityStep, spanID string, replyText bool) {
	a.consumeStepWithReplyText(state, index, replyText)
	if spanID != "" {
		state.sink.ReportProgress(agent.CompleteOutputProgress(spanID))
	}
	if step.Type == contracts.AntigravityStepTypePlannerResponse {
		scope := stepMessageKey(state.id, index)
		state.sink.ReportProgress(agent.CompleteModelProgress(scope + ":thinking"))
		state.sink.ReportProgress(agent.CompleteModelProgress(scope))
	}
	for _, background := range a.backgroundForStep(state, index) {
		a.finishBackgroundStep(state, background, step)
	}
	if state.parent == nil && step.Status == contracts.AntigravityStepStatusDone {
		a.recordPlanStep(state, step)
	}
}

// consumeStep records that the transcript holds the step in its final form.
// The provider reads no later frame of a consumed step (applyUpdate), so no
// later frame can withdraw the step's control either. consumeStep withdraws
// it, so no request stays visible, or appears later, for a step that the
// provider no longer follows.
func (a *Agent) consumeStep(state *cascadeState, index int) {
	a.consumeStepWithReplyText(state, index, false)
}

func (a *Agent) consumeStepWithReplyText(state *cascadeState, index int, replyText bool) {
	a.Mu.Lock()
	if record := state.steps[index]; record != nil {
		record.replyText = record.plannerResponse && replyText
		record.consumed = true
		record.raw = nil
		record.text = ""
		record.thinking = ""
	}
	control := state.controls[index]
	delete(state.controls, index)
	a.Mu.Unlock()
	a.retireControl(state, control)
}

func plannerThinkingOnly(raw json.RawMessage) (json.RawMessage, error) {
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	planner, ok := value["plannerResponse"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("planner response is not an object")
	}
	planner["response"] = ""
	planner["modifiedResponse"] = ""
	return json.Marshal(value)
}

func (a *Agent) persistUnknownStep(state *cascadeState, index int, raw json.RawMessage) error {
	if a.IsDiscardingOutput() {
		return nil
	}
	a.Mu.Lock()
	record := state.steps[index]
	if record != nil && record.consumed {
		a.Mu.Unlock()
		return nil
	}
	if record == nil {
		record = &stepState{}
		state.steps[index] = record
	}
	record.status = ""
	record.raw = append(json.RawMessage(nil), raw...)
	a.Mu.Unlock()
	payload := append(json.RawMessage(nil), raw...)
	if cleaned, err := scrubStep(raw, ""); err == nil {
		payload = cleaned
	}
	if err := state.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: payload, AgentSessionID: state.id,
		IdempotencyKey: stepMessageKey(state.id, index),
	}, agent.SpanInfo{}); !agent.OutputRetained(err) {
		slog.Error("antigravity persist unknown step", "agent_id", a.AgentID(), "error", err)
		return err
	}
	a.consumeStep(state, index)
	return nil
}

func scrubStep(raw json.RawMessage, compactionTrigger string) (json.RawMessage, error) {
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	scrubOpaqueFields(value)
	if compactionTrigger != "" {
		value[contracts.CompactionFieldTrigger] = compactionTrigger
	}
	return json.Marshal(value)
}

func scrubOpaqueFields(value any) {
	switch typed := value.(type) {
	case map[string]any:
		delete(typed, "thinkingSignature")
		if metadata, ok := typed["metadata"].(map[string]any); ok {
			delete(metadata, "internalMetadata")
		}
		for _, child := range typed {
			scrubOpaqueFields(child)
		}
	case []any:
		for _, child := range typed {
			scrubOpaqueFields(child)
		}
	}
}

func (a *Agent) noteModelRetry(state *cascadeState, request *modelRequestStatus) {
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return
	}
	if state.retryPending {
		a.Mu.Unlock()
		return
	}
	state.retryPending = true
	state.heldErrorStep = nil
	a.Mu.Unlock()
	raw, err := json.Marshal(map[string]any{"name": contracts.AntigravityFrameInteraction, "modelRequest": request})
	if err != nil {
		return
	}
	if _, err := state.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw, AgentSessionID: state.id}); agent.OutputFailed(err) {
		slog.Error("antigravity persist model retry", "agent_id", a.AgentID(), "error", err)
	}
}

func (a *Agent) publishContextUsage(state *cascadeState, usage *contextWindowUsage) {
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return
	}
	state.contextWindow = usage.MaxContextTokens
	state.contextTokens = usage.EstimatedTokensUsed
	a.Mu.Unlock()
	values := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{})
	values[contracts.ContextUsageFieldContextWindow] = usage.MaxContextTokens
	values[contracts.ContextUsageFieldContextTokens] = usage.EstimatedTokensUsed
	state.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: values})
}

// turnEndLocked decides how the cascade's turn ended. An interrupt by LeapMux
// or a cancellation by the language server ends it interrupted, and the
// second result reports that. Otherwise an error step that the turn held ends
// it with an error, and so does a workflow agent's turn that the workflow
// started and that ended without a call of finish (missedFinishLocked). Any
// other turn ends with the completion of the caller. The caller holds a.Mu.
func (state *cascadeState) turnEndLocked(completion agent.MessageCompletion) (agent.MessageCompletion, bool) {
	switch {
	case state.interrupted || state.runtimeCanceledLocked():
		return agent.MessageCompletionInterrupted, true
	case len(state.heldErrorStep) > 0:
		return agent.MessageCompletionError, false
	case completion == agent.MessageCompletionComplete && state.missedFinishLocked():
		return agent.MessageCompletionError, false
	default:
		return completion, false
	}
}

// missedFinishLocked reports whether the cascade is a workflow agent whose
// turn the workflow started and that ended with no finish step. agy fails such
// an agent: it asks the agent three times to call finish, then ends the turn
// with no error step, and the workflow states the agent as failed. A turn
// that answers the user's own input to the agent's tab needs no finish, and
// neither does any other child: a swarm worker's turn holds no finish step,
// although its row is grouped too. The caller holds a.Mu.
func (state *cascadeState) missedFinishLocked() bool {
	if state.parent == nil || len(state.inputReplies) > 0 {
		return false
	}
	record := state.parent.childKeys[state.id]
	if record == nil || record.kind != childWorkflowAgent {
		return false
	}
	for index := range state.turnSteps {
		if step := state.steps[index]; step != nil && step.finish {
			return false
		}
	}
	return true
}

// childRowStatus is the final status of a child's registry row whose turn
// ended with the completion.
func childRowStatus(completion agent.MessageCompletion) bgtask.Status {
	switch completion {
	case agent.MessageCompletionInterrupted:
		return bgtask.StatusStopped
	case agent.MessageCompletionError:
		return bgtask.StatusFailed
	case agent.MessageCompletionComplete, agent.MessageCompletionFinished:
	}
	return bgtask.StatusSucceeded
}

func (a *Agent) endTurn(state *cascadeState, completion agent.MessageCompletion) error {
	return a.endTurnWithTeardown(state, completion, false, false)
}

func (a *Agent) endTurnWithWakeup(state *cascadeState, completion agent.MessageCompletion, wakeupPending bool) error {
	return a.endTurnWithTeardown(state, completion, false, wakeupPending)
}

func (a *Agent) endTurnWithTeardown(state *cascadeState, completion agent.MessageCompletion, teardown, wakeupPending bool) (err error) {
	// Only the native idle frame ends a turn with a complete observation.
	nativeIdle := !teardown && completion == agent.MessageCompletionComplete
	a.Mu.Lock()
	if !a.cascadeInstalledLocked(state) || state.turnPhase != cascadeTurnActive {
		a.Mu.Unlock()
		return nil
	}
	state.turnPhase = cascadeTurnFinalizing
	completion, interrupted := state.turnEndLocked(completion)
	heldErrorStep := append(json.RawMessage(nil), state.heldErrorStep...)
	turnModelID := state.turnModelID
	a.Mu.Unlock()
	defer func() {
		if err != nil {
			a.Mu.Lock()
			if a.cascadeInstalledLocked(state) {
				state.turnPhase = cascadeTurnActive
			}
			a.Mu.Unlock()
		}
	}()

	includeToolSteps := interrupted || teardown
	if !a.IsDiscardingOutput() {
		if err := a.flushOpenSteps(state, completion, includeToolSteps); err != nil {
			return err
		}
	}
	if !a.cascadeInstalled(state) {
		return nil
	}
	if !a.IsDiscardingOutput() && state.parent == nil && completion == agent.MessageCompletionComplete {
		a.maybePublishPlan(state)
	}
	if !a.cascadeInstalled(state) {
		return nil
	}
	if !a.IsDiscardingOutput() && len(heldErrorStep) > 0 {
		raw, scrubErr := scrubStep(heldErrorStep, "")
		if scrubErr != nil {
			return scrubErr
		}
		if _, err := state.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw, Completion: agent.MessageCompletionError, AgentSessionID: state.id}); !agent.OutputRetained(err) {
			slog.Error("antigravity persist agent error", "agent_id", a.AgentID(), "error", err)
			return err
		}
	}
	if !a.cascadeInstalled(state) {
		return nil
	}
	compactionOutcome := providerkit.CompactionEndCompleted
	switch completion {
	case agent.MessageCompletionInterrupted:
		compactionOutcome = providerkit.CompactionEndAborted
	case agent.MessageCompletionError:
		compactionOutcome = providerkit.CompactionEndFailed
	case agent.MessageCompletionComplete, agent.MessageCompletionFinished:
	}
	a.endManualCompaction(state, compactionOutcome)
	if state.parent != nil {
		if teardown || !wakeupPending {
			a.closeChildRow(state, childRowStatus(completion))
		}
	} else if !a.IsDiscardingOutput() {
		frame := a.turnEndFrame(state, completion)
		if err := state.sink.PersistTurnEnd(frame, agent.SpanInfo{}); !agent.OutputRetained(err) {
			slog.Error("antigravity persist turn end", "agent_id", a.AgentID(), "error", err)
			return err
		}
	}
	// Open background work does not defer the settlement: this turn is over, and
	// no later frame repeats its failure. A wakeup turn settles its own result.
	if nativeIdle && state.parent == nil && !a.IsDiscardingOutput() && a.cascadeCurrent(state) {
		a.settleUsageRetry(completion, turnModelID, heldErrorStep)
	}
	a.finishInputReplies(state, nativeIdle, completion)
	a.Mu.Lock()
	if !a.cascadeInstalledLocked(state) {
		a.Mu.Unlock()
		return nil
	}
	backgroundOpen := len(state.background) > 0
	a.Mu.Unlock()
	if includeToolSteps && (!backgroundOpen || teardown) {
		providerkit.ResetSpansAndProgress(state.sink)
	} else {
		state.sink.ReportProgress(agent.ResetModelProgress())
	}
	a.Mu.Lock()
	if !a.cascadeInstalledLocked(state) {
		a.Mu.Unlock()
		return nil
	}
	state.turnPhase = cascadeTurnIdle
	state.turnModelID = ""
	state.wakeupPending = !teardown && wakeupPending
	state.sendInFlight = false
	state.interrupted = false
	state.canceledExecutionID = ""
	state.heldErrorStep = nil
	state.retryPending = false
	turnState := agent.TurnState{WakeupPending: state.wakeupPending}
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	if state.parent != nil {
		providerkit.PublishTurnStateTo(state.sink, turnState, seq)
	} else {
		providerkit.PublishTurnStateTo(a.sink, turnState, seq)
		if a.cascadeCurrent(state) && !a.IsDiscardingOutput() {
			a.accountRefreshWork.Run("catalog", a.refreshAccountCatalog)
			a.accountRefreshWork.Run("memory", func() { a.checkMemorySection(state.id) })
			a.schedulePostTurnQuotaRefresh()
		}
	}
	return nil
}

func (a *Agent) flushOpenSteps(state *cascadeState, completion agent.MessageCompletion, includeToolSteps bool) error {
	a.Mu.Lock()
	type pending struct {
		index int
		raw   json.RawMessage
	}
	var pendingSteps []pending
	collect := func(index int, record *stepState) {
		if record == nil || record.consumed || len(record.raw) == 0 {
			return
		}
		if !includeToolSteps && record.toolStep && record.status != contracts.AntigravityStepStatusWaiting && state.controls[index] == nil {
			return
		}
		if hasBackgroundForStepLocked(state, index) {
			return
		}
		pendingSteps = append(pendingSteps, pending{index: index, raw: append(json.RawMessage(nil), record.raw...)})
	}
	if includeToolSteps {
		for index, record := range state.steps {
			collect(index, record)
		}
	} else {
		for index := range state.turnSteps {
			collect(index, state.steps[index])
		}
	}
	a.Mu.Unlock()
	slices.SortFunc(pendingSteps, func(left, right pending) int {
		return cmp.Compare(left.index, right.index)
	})
	for _, item := range pendingSteps {
		step, err := decodeStep(item.raw)
		if err != nil {
			slog.Warn("antigravity decode open step failed; persisting raw step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", item.index, "error", err)
			if err := a.persistUnknownStep(state, item.index, item.raw); err != nil {
				return err
			}
			continue
		}
		if completion != agent.MessageCompletionComplete && isOpenStepStatus(step.Status) {
			step.Status = contracts.AntigravityStepStatusCanceled
		}
		if err := a.persistStep(state, item.index, step, item.raw); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) turnEndFrame(state *cascadeState, completion agent.MessageCompletion) agent.MessageContent {
	a.Mu.Lock()
	uses := 0
	usage := map[string]int64{}
	for index := range state.turnSteps {
		record := state.steps[index]
		if record == nil {
			continue
		}
		if record.toolStep && record.consumed {
			uses++
		}
		for key, value := range record.modelUsage.Counts {
			usage[key] += value
		}
	}
	contextWindow, contextTokens := state.contextWindow, state.contextTokens
	a.Mu.Unlock()
	fields := map[string]any{"name": contracts.AntigravityFrameTurnEnd, "num_tool_uses": uses}
	if len(usage) > 0 {
		fields["metadata"] = map[string]any{"modelUsage": usage}
	}
	values := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{
		Input: usage["inputTokens"], CacheWrite: usage["cacheWriteTokens"], CacheRead: usage["cacheReadTokens"], Output: usage["outputTokens"],
	})
	if contextWindow > 0 {
		values[contracts.ContextUsageFieldContextWindow] = contextWindow
	}
	if contextTokens > 0 {
		values[contracts.ContextUsageFieldContextTokens] = contextTokens
	}
	state.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: values})
	raw, _ := json.Marshal(fields)
	return agent.MessageContent{Original: raw, Completion: completion, AgentSessionID: state.id}
}

func (a *Agent) fatalCascade(state *cascadeState, streamErr error) {
	if streamErr == nil {
		streamErr = fmt.Errorf("antigravity stream ended")
	}
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return
	}
	generationCtx := a.streamCtx
	state.closed = true
	state.connectErr = streamErr
	state.sendInFlight = false
	rootBeforeStart := state.parent == nil && !state.seenUpdate
	if state.parent == nil && !rootBeforeStart && a.fatalStreamErr == nil {
		a.fatalStreamErr = streamErr
	}
	active := state.turnPhase != cascadeTurnIdle
	hasOpenState := state.rowOpen || state.wakeupPending || len(state.inputReplies) > 0 || len(state.controls) > 0 || len(state.background) > 0 || hasOpenToolStepsLocked(state)
	seq := a.NextTurnSeq()
	state.connectedOnce.Do(func() { close(state.connected) })
	a.Mu.Unlock()
	if rootBeforeStart {
		return
	}
	if state.parent != nil {
		if err := a.rpc.cancel(generationCtx, state.id); err != nil {
			slog.Warn("antigravity cancel a failed child invocation", "agent_id", a.AgentID(), "cascade_id", state.id, "error", err)
		}
		a.Mu.Lock()
		current := a.cascadeCurrentLocked(state) && state.closed
		a.Mu.Unlock()
		if !current {
			return
		}
	}
	text := fmt.Sprintf("Antigravity CLI %s lost the language-server stream: %s", a.version, streamErrorText(streamErr))
	if state.parent == nil {
		if !a.IsDiscardingOutput() {
			state.sink.PersistLeapMuxNotification(map[string]any{contracts.NotificationFieldType: contracts.NotificationTypeAgentError, contracts.NotificationFieldText: text})
		}
		if !a.cascadeCurrent(state) {
			return
		}
		a.retireAllInteractions(state)
		a.closeBackgroundTasks(state, bgtask.StatusFailed)
		if err := a.finishCascadeOutput(state, agent.MessageCompletionError); agent.OutputFailed(err) {
			slog.Error("antigravity finish failed stream", "agent_id", a.AgentID(), "error", err)
		}
		go a.stop(state, false)
		return
	}
	if active || hasOpenState {
		if !a.IsDiscardingOutput() {
			state.sink.PersistLeapMuxNotification(map[string]any{contracts.NotificationFieldType: contracts.NotificationTypeAgentError, contracts.NotificationFieldText: text})
		}
		if !a.cascadeCurrent(state) {
			return
		}
		a.retireAllInteractions(state)
		a.closeBackgroundTasks(state, bgtask.StatusEndedWithUnknownOutcome)
		if err := a.finishCascadeOutput(state, agent.MessageCompletionError); agent.OutputFailed(err) {
			slog.Error("antigravity finish failed child stream", "agent_id", a.AgentID(), "error", err)
		}
		a.closeChildRow(state, bgtask.StatusFailed)
		providerkit.PublishSteerableTurnActiveTo(state.sink, false, seq)
	}
}

func hasOpenToolStepsLocked(state *cascadeState) bool {
	for _, record := range state.steps {
		if record != nil && !record.consumed && record.toolStep && len(record.raw) > 0 {
			return true
		}
	}
	return false
}

func (a *Agent) closeIdleChildOnUpdate(state *cascadeState) error {
	a.Mu.Lock()
	if !a.cascadeInstalledLocked(state) || state.parent == nil || state.wakeupPending || (!state.rowOpen && len(state.inputReplies) == 0) || state.turnPhase != cascadeTurnIdle {
		a.Mu.Unlock()
		return nil
	}
	completion, _ := state.turnEndLocked(agent.MessageCompletionComplete)
	status := childRowStatus(completion)
	heldErrorStep := append(json.RawMessage(nil), state.heldErrorStep...)
	a.Mu.Unlock()
	if !a.IsDiscardingOutput() && len(heldErrorStep) > 0 {
		raw, err := scrubStep(heldErrorStep, "")
		if err != nil {
			return err
		}
		if _, err := state.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw, Completion: agent.MessageCompletionError, AgentSessionID: state.id}); !agent.OutputRetained(err) {
			slog.Error("antigravity persist agent error", "agent_id", a.AgentID(), "error", err)
			return err
		}
	}
	if !a.cascadeInstalled(state) {
		return nil
	}
	a.closeChildRow(state, status)
	a.finishInputReplies(state, true, completion)
	a.Mu.Lock()
	if a.cascadeInstalledLocked(state) {
		state.heldErrorStep = nil
		state.retryPending = false
		state.interrupted = false
		state.canceledExecutionID = ""
	}
	a.Mu.Unlock()
	return nil
}
func (a *Agent) closeChildRow(state *cascadeState, status bgtask.Status) {
	queue := a.sink.OutputQueue()
	a.Mu.Lock()
	if !state.rowOpen {
		a.Mu.Unlock()
		return
	}
	queue.Append(backgroundTaskCloseWrite(a.sink, state.id, status))
	state.rowOpen = false
	a.Mu.Unlock()
	a.flushBackgroundTaskWrites(queue)
}
