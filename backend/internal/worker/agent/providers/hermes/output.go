package hermes

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// outputState is the transcript state of the session. Agent.dispatchMu guards it.
type outputState struct {
	generation providerkit.GenerationBuffer
	tools      providerkit.ToolSpanLedger[openTool]
	replies    providerkit.NativeReplyLedger
	retry      providerkit.RetryResolution

	// admissionID and startedAt belong to the running turn.
	admissionID string
	startedAt   time.Time
	toolUses    int
	// texts holds the replies that the running turn stored. A recovery compares the
	// stored history of Hermes with them.
	texts []string
	// open is the text or the reasoning that grows now.
	open openScope
	// reasoningBlocks counts the reasoning scopes of the turn.
	reasoningBlocks int
	compaction      compactionTrace
	// compacting states that a compaction inside the turn did not end.
	compacting bool
	// lastRowID excludes history from before this tab attached.
	lastRowID int64
	// coveredUntil is the end of the last turn that the transcript covers. A
	// compaction stores a copy of each recent message under a new row, and only the
	// time of a copy tells it from a message that the agent missed.
	coveredUntil time.Time
	// delegations holds the open delegate_task calls, oldest first.
	delegations []string
	// finishedTools counts the results of each call id in the running turn. A
	// recovery skips the stored calls that the transcript shows already. Some models
	// use an id again, so one result excuses one stored call.
	finishedTools map[string]int
}

// openScope is one growing text or reasoning. Runes counts the characters of a
// text that arrived, and gap states that some did not arrive.
type openScope struct {
	id      string
	text    bool
	runes   int64
	emitted bool
	gap     bool
}

// openTool is one tool call without a result.
type openTool struct {
	raw          json.RawMessage
	supplemental json.RawMessage
	key          string
	name         string
	args         json.RawMessage
}

func eventKey(event gatewayEvent) string {
	return fmt.Sprintf("event:%s:%d", event.ReplayEpoch, event.Seq)
}

// beginTurn opens a turn. A turn that this agent did not submit first shows what
// started it.
func (a *Agent) beginTurn(event gatewayEvent) {
	var payload struct {
		DisplayKind string `json:"display_kind"`
	}
	_ = json.Unmarshal(event.Payload, &payload)
	if a.out.admissionID != "" && a.out.admissionID != event.AdmissionID {
		// The gateway always ends a turn before the next one. Settle the old turn
		// anyway, so no tool call and no reply stays open.
		a.abandonTurn(agent.MessageCompletionError)
	}
	turn := &runningTurn{admissionID: event.AdmissionID, generation: event.Generation}
	a.mu.Lock()
	prompt, listed := a.prompts.Get(event.AdmissionID)
	owned := a.ownTurnLocked(event.AdmissionID, prompt)
	// A client can ask Hermes to hide its prompt, and Hermes gives every other kind
	// to a turn that it started itself.
	hidden := payload.DisplayKind == contracts.HermesTurnCauseHidden
	automated := prompt.Automation || payload.DisplayKind != "" && !hidden
	// A prompt that the gateway did not list can still be the agent's own: its
	// response is on the way. submitPrompt then clears the mark.
	turn.foreign = !owned && listed && !automated
	a.turn = turn
	a.mu.Unlock()

	a.out.admissionID, a.out.startedAt, a.out.toolUses = event.AdmissionID, a.clock.Now(), 0
	a.out.texts, a.out.reasoningBlocks, a.out.finishedTools = nil, 0, map[string]int{}
	a.out.compaction.turnStarts = true
	a.out.replies.MarkStarted(event.AdmissionID)
	switch {
	case hidden:
	case payload.DisplayKind != "":
		a.persistNotification(a.eventContent(event))
	case turn.foreign:
		a.persistForeignPrompt(event, prompt.Text)
	}
	a.PublishTurnActive()
}

// ownTurnLocked reports whether this agent submitted the prompt of an admission,
// and records that Hermes started it. The caller holds mu.
func (a *Agent) ownTurnLocked(admissionID string, prompt pendingAdmission) bool {
	for _, sent := range a.submissions {
		if sent.admissionID == admissionID || sent.id == prompt.InputID {
			sent.admissionID, sent.started = admissionID, true
			return true
		}
	}
	return false
}

// persistForeignPrompt shows the prompt of another Hermes client as a message of
// the user, in the envelope that LeapMux uses for a typed message.
func (a *Agent) persistForeignPrompt(event gatewayEvent, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	raw, err := json.Marshal(map[string]string{"content": text})
	if err != nil {
		slog.Warn("hermes could not encode a prompt of another client", "agent_id", a.agentID, "error", err)
		return
	}
	a.retained("a prompt of another client", a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{
		Original: raw, AgentSessionID: a.session(), IdempotencyKey: "prompt:" + event.AdmissionID,
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
	}, agent.SpanInfo{}))
}

// openGeneration makes a text or a reasoning the open scope, and stores any other
// one.
func (a *Agent) openGeneration(scopeID string, text bool) {
	if a.out.open.id == scopeID {
		return
	}
	a.closeGeneration(agent.MessageCompletionComplete)
	a.out.open = openScope{id: scopeID, text: text}
}

func (a *Agent) appendText(payload json.RawMessage) {
	var delta struct {
		Text    *string `json:"text"`
		TurnID  string  `json:"turn_id"`
		Segment int64   `json:"segment"`
		Offset  *int64  `json:"offset"`
	}
	if json.Unmarshal(payload, &delta) != nil || delta.Text == nil || *delta.Text == "" {
		return
	}
	a.out.retry.Resolve(a.sink)
	a.openGeneration(fmt.Sprintf("%s:text:%d", delta.TurnID, delta.Segment), true)
	scope := &a.out.open
	// Hermes counts the offset in characters. A different offset means that the
	// agent attached during the segment, or that events were lost.
	if delta.Offset != nil && *delta.Offset != scope.runes {
		scope.gap = true
	}
	text := *delta.Text
	if !scope.emitted {
		// Hermes separates a later segment from the one before it with blank lines.
		text = strings.TrimLeft(text, "\n")
		scope.emitted = text != ""
	}
	scope.runes += int64(utf8.RuneCountInString(*delta.Text))
	a.grow(scope.id, agent.AssembledMessageKindText, text)
}

func (a *Agent) appendReasoning(event gatewayEvent) {
	var delta struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(event.Payload, &delta) != nil || delta.Text == "" {
		return
	}
	a.out.retry.Resolve(a.sink)
	if a.out.open.id == "" || a.out.open.text {
		a.out.reasoningBlocks++
		a.openGeneration(fmt.Sprintf("%s:reasoning:%d", event.AdmissionID, a.out.reasoningBlocks), false)
	}
	a.grow(a.out.open.id, agent.AssembledMessageKindReasoning, delta.Text)
}

func (a *Agent) grow(scopeID string, kind agent.AssembledMessageKind, text string) {
	a.out.generation.AppendForNativeTurn(scopeID, kind, text, providerkit.JoinVerbatim,
		providerkit.NativeTurnRef{SessionID: a.session(), TurnID: a.out.admissionID})
	a.sink.ReportProgress(agent.ModelTextProgress(scopeID, text))
}

// sealSegment stores a text that Hermes finished before the end of the turn, for
// example before a tool call or a steer.
func (a *Agent) sealSegment(payload json.RawMessage) {
	var segment struct {
		Text    string `json:"text"`
		TurnID  string `json:"turn_id"`
		Segment int64  `json:"segment"`
	}
	if json.Unmarshal(payload, &segment) != nil {
		return
	}
	scopeID := fmt.Sprintf("%s:text:%d", segment.TurnID, segment.Segment)
	a.finishText(scopeID, segment.Text, false, agent.MessageCompletionComplete)
}

// finishText stores the text of one segment. The streamed text is the reply,
// except when nothing streamed, when the stream has a gap, or when Hermes
// replaced the text after the stream.
func (a *Agent) finishText(scopeID, complete string, replace bool, completion agent.MessageCompletion) {
	streamed := a.out.open.id == scopeID && a.out.open.text
	if streamed && (complete == "" || !a.out.open.gap && !replace) {
		a.closeGeneration(completion)
		return
	}
	if streamed {
		providerkit.DiscardGenerationScopes(&a.out.generation, a.sink, []string{scopeID})
		a.out.open = openScope{}
	} else {
		a.closeGeneration(agent.MessageCompletionComplete)
	}
	a.persistText("text:"+scopeID, complete, completion)
}

// persistText stores one whole reply.
func (a *Agent) persistText(key, text string, completion agent.MessageCompletion) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.persistAssembled(key, agent.AssembledMessageKindText, text, completion)
	a.out.texts = append(a.out.texts, strings.TrimSpace(text))
}

func (a *Agent) persistAssembled(key string, kind agent.AssembledMessageKind, text string, completion agent.MessageCompletion) {
	raw, err := agent.MarshalAssembledMessage(kind, text, completion)
	if err != nil {
		slog.Warn("hermes could not encode a reply", "agent_id", a.agentID, "error", err)
		return
	}
	err = a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: raw, AgentSessionID: a.session(), NativeTurnID: a.out.admissionID, IdempotencyKey: key, Completion: completion,
	}, agent.SpanInfo{})
	a.retained("a reply", err)
	if kind == agent.AssembledMessageKindText && a.out.admissionID != "" {
		a.out.replies.RecordItem(a.out.admissionID, key, err)
	}
}

// closeGeneration stores the open text or reasoning.
func (a *Agent) closeGeneration(completion agent.MessageCompletion) {
	scope := a.out.open
	if scope.id == "" {
		return
	}
	a.out.open = openScope{}
	_, text, _ := a.out.generation.ScopeSnapshot(scope.id)
	if strings.TrimSpace(text) == "" {
		// Hermes starts some segments with a blank line and nothing else.
		providerkit.DiscardGenerationScopes(&a.out.generation, a.sink, []string{scope.id})
		return
	}
	kind := "reasoning:"
	if scope.text {
		kind = "text:"
	}
	key := kind + scope.id
	_, err := a.out.generation.PersistScopeTo(scope.id, completion, a.sink, agent.MessageContent{
		AgentSessionID: a.session(), NativeTurnID: a.out.admissionID, IdempotencyKey: key,
	}, agent.SpanInfo{})
	a.retained("a reply", err)
	a.sink.ReportProgress(agent.CompleteModelProgress(scope.id))
	if scope.text {
		a.out.texts = append(a.out.texts, strings.TrimSpace(text))
		a.out.replies.RecordItem(a.out.admissionID, key, err)
	}
}

// toolEvent is the payload of tool.start and tool.complete.
type toolEvent struct {
	ToolID  string          `json:"tool_id"`
	Name    string          `json:"name"`
	Args    json.RawMessage `json:"args"`
	Result  json.RawMessage `json:"result"`
	IsError bool            `json:"is_error"`
}

func (a *Agent) openTool(event gatewayEvent) {
	var call toolEvent
	if json.Unmarshal(event.Payload, &call) != nil || call.ToolID == "" || call.Name == "" {
		a.persist(a.eventContent(event), agent.SpanInfo{})
		return
	}
	a.out.retry.Resolve(a.sink)
	a.closeGeneration(agent.MessageCompletionComplete)
	content := a.eventContent(event)
	opened := a.out.tools.Open(call.ToolID, call.Name, false, openTool{
		raw: event.Raw, key: content.IdempotencyKey, name: call.Name, args: call.Args,
	})
	if opened {
		a.storeToolCall(content, call.ToolID, call.Name)
	}
}

// openMissedTool opens a call that the agent reads from the stored history.
func (a *Agent) openMissedTool(content agent.MessageContent, callID, name string, args json.RawMessage) {
	if a.out.tools.Open(callID, name, false, openTool{
		raw: content.Original, supplemental: content.Supplemental, key: content.IdempotencyKey, name: name, args: args,
	}) {
		a.storeToolCall(content, callID, name)
	}
}

func (a *Agent) storeToolCall(content agent.MessageContent, callID, name string) {
	a.out.toolUses++
	if name == contracts.HermesToolDelegateTask {
		a.out.delegations = append(a.out.delegations, callID)
	}
	a.retained("a tool call", providerkit.OpenToolSpan(a.sink, content, callID, name, false))
}

func (a *Agent) completeTool(event gatewayEvent) {
	var call toolEvent
	if json.Unmarshal(event.Payload, &call) != nil || call.ToolID == "" {
		a.persist(a.eventContent(event), agent.SpanInfo{})
		return
	}
	open, wasOpen, alreadyClosed := a.out.tools.CompleteNative(call.ToolID)
	if alreadyClosed {
		return
	}
	a.noteToolResult(call.ToolID)
	name := call.Name
	if name == "" && wasOpen {
		name = open.Data.name
	}
	content := a.eventContent(event)
	content.Completion = agent.MessageCompletionComplete
	if call.IsError {
		content.Completion = agent.MessageCompletionError
	}
	if !wasOpen {
		// The agent attached during the call, so the result states the call too.
		a.out.toolUses++
	}
	a.persist(content, agent.SpanInfo{SpanID: call.ToolID, SpanType: name, Closing: wasOpen, NoSpan: !wasOpen})
	a.sink.ReportProgress(agent.CompleteOutputProgress(call.ToolID))
	switch name {
	case contracts.HermesToolDelegateTask:
		a.bindSpawn(call.ToolID, call.Result)
	case contracts.HermesToolTerminal:
		a.trackTerminal(call.Args, call.Result)
	}
}

func (a *Agent) noteToolResult(callID string) {
	if a.out.finishedTools == nil {
		a.out.finishedTools = map[string]int{}
	}
	a.out.finishedTools[callID]++
}

// closeOpenTools ends each call that the turn left without a result.
func (a *Agent) closeOpenTools(completion agent.MessageCompletion) {
	providerkit.CloseToolSpans(a.sink, a.out.tools.DrainAll(), completion, func(entry providerkit.OpenToolEntry[openTool]) (agent.MessageContent, agent.SpanInfo, bool) {
		return agent.MessageContent{
			Original: entry.Data.raw, Supplemental: entry.Data.supplemental, AgentSessionID: a.session(), NativeTurnID: a.out.admissionID,
			IdempotencyKey: entry.Data.key + ":unfinished",
		}, agent.SpanInfo{}, !a.discard.Load()
	})
}

// completeTurn ends a turn. Hermes sends the same event for a prompt that it
// cancelled before its turn began.
func (a *Agent) completeTurn(event gatewayEvent) {
	var end turnCompletion
	if err := json.Unmarshal(event.Payload, &end); err != nil {
		slog.Warn("hermes sent a turn end that cannot be read", "agent_id", a.agentID, "error", err)
	}
	admissionID := event.AdmissionID
	if admissionID == "" {
		admissionID = end.AdmissionID
	}
	if a.out.admissionID == "" || admissionID != a.out.admissionID {
		a.settleQueuedPrompt(event, admissionID)
		return
	}
	completion, outcome := turnOutcome(end.Outcome)
	a.finishReply(end, completion)
	if completion != agent.MessageCompletionComplete {
		a.closeOpenTools(completion)
	} else {
		a.closeOpenTools(agent.MessageCompletionFinished)
	}
	if a.out.compacting {
		a.endCompaction(completion)
	}
	if end.Usage != nil {
		a.publishContext(*end.Usage)
	}
	a.handBackDroppedSteers(end, completion)
	content := a.eventContent(event)
	content.Completion = completion
	durationMS := max(0, a.clock.Since(a.out.startedAt).Milliseconds())
	a.persistTurnEnd(content, completion)
	a.out.replies.Finish(admissionID, outcome, a.sink)
	a.scheduleRetry(event.Payload, end, completion)
	if end.PersistedTurn != nil {
		for _, rowID := range end.PersistedTurn.RowIDs {
			a.out.lastRowID = max(a.out.lastRowID, rowID)
		}
	}
	a.out.coveredUntil = a.clock.Now()
	a.enqueueCompletedTurnUsage(admissionID, durationMS, end.Usage)
	a.clearTurn(admissionID)
}

// turnOutcome maps the outcome word of Hermes.
func turnOutcome(word string) (agent.MessageCompletion, leapmuxv1.AgentInputTurnOutcome) {
	switch word {
	case contracts.HermesTurnOutcomeCompleted:
		return agent.MessageCompletionComplete, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED
	case contracts.HermesTurnOutcomeCancelled:
		return agent.MessageCompletionInterrupted, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED
	case contracts.HermesTurnOutcomeFailed:
		return agent.MessageCompletionError, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED
	default:
		return agent.MessageCompletionError, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNSPECIFIED
	}
}

// finishReply stores the last segment of the turn. The turn end repeats its text.
// The text of a failed turn is the failure, which the turn-end row shows.
func (a *Agent) finishReply(end turnCompletion, completion agent.MessageCompletion) {
	if completion == agent.MessageCompletionError {
		a.closeGeneration(completion)
		return
	}
	if a.out.reasoningBlocks == 0 && strings.TrimSpace(end.Reasoning) != "" && a.out.open.id == "" {
		// The model service sent the reasoning with no stream.
		a.persistAssembled("reasoning:"+a.out.admissionID, agent.AssembledMessageKindReasoning, end.Reasoning, completion)
	}
	if !a.out.open.text {
		a.closeGeneration(completion)
	}
	scopeID := a.out.open.id
	if scopeID == "" {
		if a.storedText(end.Text) {
			return
		}
		scopeID = a.out.admissionID + ":final"
	}
	a.finishText(scopeID, end.Text, end.Transformed, completion)
}

// storedText reports whether the turn stored the text already. Hermes repeats
// the text of an earlier segment when the last model call returned none.
func (a *Agent) storedText(text string) bool {
	text = strings.TrimSpace(text)
	for _, stored := range a.out.texts {
		if stored == text {
			return true
		}
	}
	return false
}

// persistTurnEnd stores the turn-end row with the totals that the Worker counted.
func (a *Agent) persistTurnEnd(content agent.MessageContent, completion agent.MessageCompletion) {
	metadata, err := json.Marshal(map[string]int64{
		contracts.MessageMetadataFieldDurationMs: max(0, a.clock.Since(a.out.startedAt).Milliseconds()),
	})
	if err == nil {
		content.Metadata = metadata
	}
	content = agent.WithToolUseCount(content, a.out.toolUses)
	a.retained("a turn end", a.sink.PersistTurnEnd(content, agent.SpanInfo{}))
	if completion != agent.MessageCompletionComplete {
		providerkit.ResetSpansAndProgress(a.sink)
	}
	a.out.retry.Reset()
}

// clearTurn forgets the running turn and publishes the state. The turn-end row
// must be stored before (see agent.TranscriptServices.PersistTurnEnd).
func (a *Agent) clearTurn(admissionID string) {
	a.out.admissionID = ""
	a.mu.Lock()
	a.turn = nil
	a.finishAdmissionLocked(admissionID)
	a.mu.Unlock()
	a.PublishTurnActive()
}

// finishAdmissionLocked forgets a prompt that Hermes finished. The caller holds mu.
func (a *Agent) finishAdmissionLocked(admissionID string) bool {
	if admissionID == "" {
		return false
	}
	a.finished.Set(admissionID, struct{}{})
	for key, sent := range a.submissions {
		if sent.admissionID == admissionID {
			delete(a.submissions, key)
			return true
		}
	}
	return false
}

// settleQueuedPrompt handles the end of a prompt whose turn never began. The
// transcript then shows why the user's message has no answer.
func (a *Agent) settleQueuedPrompt(event gatewayEvent, admissionID string) {
	a.mu.Lock()
	if prompt, listed := a.prompts.Get(admissionID); listed {
		for _, sent := range a.submissions {
			if sent.id == prompt.InputID {
				sent.admissionID = admissionID
			}
		}
	}
	owned := a.finishAdmissionLocked(admissionID)
	a.mu.Unlock()
	if !owned {
		return
	}
	content := a.eventContent(event)
	content.Completion = agent.MessageCompletionInterrupted
	a.out.startedAt = a.clock.Now()
	a.retained("a turn end", a.sink.PersistTurnEnd(content, agent.SpanInfo{}))
	a.out.replies.Finish(admissionID, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED, a.sink)
	a.PublishTurnActive()
}

// abandonTurn ends the running turn without an end from Hermes: the gateway lost
// it, or the agent stops. The caller holds dispatchMu.
func (a *Agent) abandonTurn(completion agent.MessageCompletion) {
	admissionID := a.out.admissionID
	if admissionID == "" {
		return
	}
	a.closeGeneration(completion)
	a.closeOpenTools(completion)
	if a.out.compacting {
		a.endCompaction(completion)
	}
	if !a.discard.Load() {
		content := agent.TurnEndWithoutFrame(completion)
		content.AgentSessionID, content.NativeTurnID = a.session(), admissionID
		content.IdempotencyKey = "end:" + admissionID
		a.persistTurnEnd(content, completion)
	}
	var outcome leapmuxv1.AgentInputTurnOutcome
	switch completion {
	case agent.MessageCompletionInterrupted:
		outcome = leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED
	case agent.MessageCompletionComplete, agent.MessageCompletionFinished:
		outcome = leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED
	case agent.MessageCompletionError:
		outcome = leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED
	}
	a.out.replies.Finish(admissionID, outcome, a.sink)
	a.clearTurn(admissionID)
}

// handBackDroppedSteers returns each steer that a stopped turn did not read.
//
// Hermes delivers every accepted steer of a turn that completes. A stop drops a
// steer that no model call took. The stored messages of the turn decide: Hermes
// stores one message for the steers that it delivered together.
func (a *Agent) handBackDroppedSteers(end turnCompletion, completion agent.MessageCompletion) {
	a.mu.Lock()
	var steers []sentSteer
	if a.turn != nil {
		steers = a.turn.steers
		a.turn.steers = nil
	}
	a.mu.Unlock()
	if len(steers) == 0 || completion == agent.MessageCompletionComplete || a.discard.Load() {
		return
	}
	rows, complete := a.deliveredSteers(end)
	if !complete {
		a.reportError("LeapMux could not confirm which messages Hermes read. Check the conversation before sending them again.")
		return
	}
	for _, row := range rows {
		_, steers = matchSteers(steers, row)
	}
	for _, steer := range steers {
		if err := a.sink.RequeueDroppedInput(steer.SteerRequest); err != nil {
			a.reportError("Hermes stopped before it read your message, and LeapMux could not queue it again: " + steer.Content)
		}
	}
}

// deliveredSteers requires evidence for every user row after the initial prompt.
// Missing history cannot prove that Hermes dropped an instruction.
func (a *Agent) deliveredSteers(end turnCompletion) ([]string, bool) {
	if end.PersistedTurn == nil || len(end.PersistedTurn.UserRowIDs) < 2 {
		return nil, true
	}
	ids := end.PersistedTurn.UserRowIDs[1:]
	var page struct {
		Rows []struct {
			RowID       int64  `json:"row_id"`
			Text        string `json:"text"`
			DisplayKind string `json:"display_kind"`
		} `json:"rows"`
	}
	if err := a.gateway.call(a.ctx, methodTranscript, map[string]any{
		"session_id": a.session(), "order": "latest", "limit": 100,
	}, &page); err != nil {
		slog.Warn("hermes could not read whether a message reached the model", "agent_id", a.agentID, "error", err)
		return nil, false
	}
	byID := make(map[int64]string, len(page.Rows))
	for _, row := range page.Rows {
		if row.DisplayKind == displayKindSteer {
			byID[row.RowID] = steerText(row.Text)
		}
	}
	delivered := make([]string, 0, len(ids))
	for _, id := range ids {
		text, found := byID[id]
		if !found {
			return nil, false
		}
		delivered = append(delivered, text)
	}
	return delivered, true
}

// scheduleRetry asks the input queue to send the prompt again after a failure
// that can pass, and withdraws such a request after a turn that completed.
func (a *Agent) scheduleRetry(payload json.RawMessage, end turnCompletion, completion agent.MessageCompletion) {
	if a.discard.Load() {
		return
	}
	if completion == agent.MessageCompletionComplete {
		a.sink.CancelUsageLimitRetry(nil)
	}
	surface := end.ErrorSurface
	if completion == agent.MessageCompletionError && surface != nil && surface.ResetsAt != nil && *surface.ResetsAt > 0 {
		reset := time.Unix(0, int64(*surface.ResetsAt*float64(time.Second)))
		a.sink.CancelServerErrorRetry()
		a.sink.ScheduleUsageLimitRetry(reset, append([]byte(nil), payload...))
		return
	}
	providerkit.ScheduleOrCancelServerErrorAutoRetry(a.sink, completion == agent.MessageCompletionError && surface != nil && surface.Retryable, payload)
}

func (a *Agent) reportError(message string) {
	a.sink.PersistLeapMuxNotification(map[string]any{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: message,
	})
}

// applyStatus handles a progress notice of the session.
func (a *Agent) applyStatus(event gatewayEvent) {
	var status struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	if json.Unmarshal(event.Payload, &status) != nil {
		a.persist(a.eventContent(event), agent.SpanInfo{})
		return
	}
	switch status.Kind {
	case statusCompacting:
		a.closeGeneration(agent.MessageCompletionComplete)
		a.out.compacting = true
		providerkit.PublishCompaction(a.sink, "auto")
	case contracts.HermesStatusKindCompacted:
		a.persistNotification(a.eventContent(event))
		a.out.compacting = false
		providerkit.EndCompaction(a.sink)
		a.noteCompaction()
	case statusGoal:
		// LeapMux announces a goal that ended or paused itself. This notice explains
		// why Hermes starts the next turn.
		a.mu.Lock()
		active := a.goal.Status == goalStatusActive
		a.mu.Unlock()
		if active {
			a.persistNotification(a.eventContent(event))
		}
	default:
		// Hermes announces the failure of a turn with a cross, and the end of the
		// turn states the same failure with more detail.
		if strings.TrimSpace(status.Text) == "" || strings.HasPrefix(status.Text, "❌") {
			return
		}
		a.closeGeneration(agent.MessageCompletionComplete)
		a.persistNotification(a.eventContent(event))
		if isRetryStatus(status.Kind, status.Text) {
			a.out.retry.NoteRetry()
		}
	}
}

// applyWaitLine stores the notice that Hermes calls the model again. The other
// texts of this line decorate the spinner of a terminal UI. Hermes announces the
// next attempt only here: a status update repeats it after every attempt failed.
func (a *Agent) applyWaitLine(event gatewayEvent) {
	var line struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(event.Payload, &line) != nil || !callAttempt.MatchString(line.Text) {
		return
	}
	a.closeGeneration(agent.MessageCompletionComplete)
	a.persistNotification(a.eventContent(event))
	a.out.retry.NoteRetry()
}

// sessionChange is a session.updated event: a committed change of the session, or
// the result of a change that waited for the end of a turn.
type sessionChange struct {
	modelChange
	Operation  string `json:"operation"`
	Revision   *int64 `json:"revision"`
	Generation *int64 `json:"execution_generation"`
	Reason     string `json:"reason"`
	// Target is the model that Hermes refused. Model and Provider are the ones that
	// the session keeps.
	Target   string `json:"target_model"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
}

// applySessionUpdate handles a change of the session. Only a compaction reaches
// the transcript: the settings arrive as session.info.
func (a *Agent) applySessionUpdate(event gatewayEvent) {
	var change sessionChange
	if json.Unmarshal(event.Payload, &change) != nil {
		return
	}
	a.mu.Lock()
	a.settings.noteCounters(change.Revision, change.Generation)
	a.mu.Unlock()
	switch change.Operation {
	case contracts.HermesSessionOperationCompress:
		a.persistNotification(a.eventContent(event))
		if compacted(event.Raw) {
			a.noteCompaction()
		}
	case operationModel:
		a.settleDeferredModel(change)
	case operationReasoning:
		a.mu.Lock()
		a.settings.effortDeferred = false
		a.mu.Unlock()
	case operationReset, operationClear:
		a.resetUsageTracking()
	}
}

// applyTodos replaces the to-do list. The event always holds the whole list.
func (a *Agent) applyTodos(payload json.RawMessage) {
	items, ok := readTodos(payload)
	if !ok {
		return
	}
	captured := agent.CaptureTranscript(a.sink, agent.MessageContent{AgentSessionID: a.session()}, agent.SpanInfo{})
	snapshot, err := a.sink.PrepareTodoSnapshot(captured, items)
	if err == nil {
		_, err = snapshot.Persist()
	}
	if err != nil {
		slog.Warn("hermes could not store the to-do list", "agent_id", a.agentID, "error", err)
	}
}

func readTodos(payload json.RawMessage) ([]todoevents.Item, bool) {
	var list struct {
		Todos *[]struct {
			ID      string `json:"id"`
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(payload, &list) != nil || list.Todos == nil {
		return nil, false
	}
	items := make([]todoevents.Item, 0, min(len(*list.Todos), todoevents.MaxTodos))
	for _, todo := range *list.Todos {
		if len(items) == todoevents.MaxTodos {
			break
		}
		if strings.TrimSpace(todo.Content) == "" {
			continue
		}
		items = append(items, todoevents.Item{ID: todo.ID, Content: todo.Content, Status: todoStatus(todo.Status)})
	}
	return items, true
}

func todoStatus(word string) todoevents.Status {
	switch word {
	case "in_progress":
		return todoevents.StatusInProgress
	case "completed":
		return todoevents.StatusCompleted
	case "cancelled":
		return todoevents.StatusDeleted
	default:
		return todoevents.StatusPending
	}
}
