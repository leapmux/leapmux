package amp

import (
	"encoding/json"
	"log/slog"
	"maps"
	"sort"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ampLine takes the fields of a stdout line that the worker reads. Amp prints
// five line shapes: the init `system` line, `user` lines (the echo of a user
// message, or tool results), `assistant` lines, and a success or error
// `result`.
type ampLine struct {
	Type      string      `json:"type"`
	Subtype   string      `json:"subtype"`
	SessionID string      `json:"session_id"`
	Message   *ampMessage `json:"message"`
	IsError   bool        `json:"is_error"`
	Error     string      `json:"error"`
}

// statesError reports whether the line states an error result, either through
// `is_error` or through the `error_during_execution` subtype.
func (l ampLine) statesError() bool {
	return l.IsError || l.Subtype == contracts.AmpResultSubtypeErrorDuringExecution
}

// statesCancel reports whether the line is the `result` that Amp prints for a
// cancel signal: an error that states Amp's own cancel wording. A failure has
// the same `subtype` and `is_error`, so the wording is the only field that tells
// the two apart.
func (l ampLine) statesCancel() bool {
	return l.statesError() && l.Error == interruptedMessage
}

// statesFailure reports whether the line is a `result` that states an error of
// Amp's own: any error but the cancel wording.
func (l ampLine) statesFailure() bool {
	return l.statesError() && !l.statesCancel()
}

// answersSignal reports whether line is Amp's answer to the cancel signal that
// the agent sent to proc. A cancel wording with no signal behind it comes from
// outside the agent.
func answersSignal(proc *ampProcess, line ampLine) bool {
	return proc != nil && proc.interruptSignalled.Load() && line.statesCancel()
}

// ampMessage is the message of an assistant or user line. Amp prints each
// assistant message WHOLE, once, when it completes.
type ampMessage struct {
	Content    []json.RawMessage `json:"content"`
	StopReason *string           `json:"stop_reason"`
	Usage      *ampUsage         `json:"usage"`
}

// ampUsage is the token usage of one assistant message. Amp states no model, no
// context window and no cost on the stream.
type ampUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
}

// ampBlock takes the fields of one content block that the worker reads.
type ampBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// toolResultText is the text of a tool result. Amp states it as a string. A
// list of text blocks, which an older Amp build states, gives its texts joined.
func toolResultText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []ampBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	texts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == contracts.AmpBlockTypeText {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// resultLine is the result frame that ends an Amp process.
// Amp emits it when stdin closes or an error or signal stops the process.
// For an earlier turn within that process, the Worker writes the same shape with that turn's count and text.
// This matches Amp's result for a process that ran only that turn.
// The Worker measures the duration and stores it in metadata.
type resultLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	IsError   bool   `json:"is_error"`
	NumTurns  int    `json:"num_turns"`
	Result    string `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
	SessionID string `json:"session_id"`
}

// handleLine dispatches one stdout line of proc. It runs on the process's
// reader goroutine, one line at a time.
func (a *Agent) handleLine(proc *ampProcess, line *providerkit.ParsedLine) {
	if a.discarding() || line == nil {
		return
	}
	a.outputMu.Lock()
	defer a.outputMu.Unlock()
	switch line.Type {
	case contracts.AmpLineTypeSystem:
		a.handleSystemLine(proc, line.Raw)
	case contracts.AmpLineTypeAssistant:
		a.handleAssistantLine(proc, line.Raw)
	case contracts.AmpLineTypeUser:
		a.handleUserLine(proc, line.Raw)
	case contracts.AmpLineTypeResult:
		a.handleResultLine(proc, line.Raw)
	default:
		// A line this build does not know reaches the transcript as an
		// inspectable card rather than disappearing.
		a.persistRaw(line.Raw)
	}
}

// handleSystemLine reads the init line, the one `system` line Amp prints. It
// states the thread id, which is the resume handle.
//
// The line's `agent_mode` is NOT read: on `threads continue` Amp reports its own
// `--mode` default there, not the mode the thread keeps.
func (a *Agent) handleSystemLine(proc *ampProcess, raw []byte) {
	var line ampLine
	if err := json.Unmarshal(raw, &line); err != nil {
		slog.Warn("amp system line decode failed", "agent_id", a.agentID, "error", err)
		return
	}
	if line.Subtype != systemSubtypeInit {
		a.persistRaw(raw)
		return
	}
	if proc != nil {
		proc.sawInit.Store(true)
	}
	if line.SessionID == "" {
		return
	}
	a.mu.Lock()
	previous := a.threadID
	a.threadID = line.SessionID
	steerBecameAvailable := (previous == "" || a.awaitThreadInit) && a.turn.active
	a.awaitThreadInit = false
	a.mu.Unlock()
	if previous != line.SessionID {
		if previous != "" {
			slog.Warn("amp reported a different thread", "agent_id", a.agentID, "expected", previous, "thread_id", line.SessionID)
		}
		a.sink.UpdateSessionID(line.SessionID)
		a.sink.BroadcastStatusActive(line.SessionID)
	}
	if steerBecameAvailable {
		a.PublishTurnActive()
	}
}

// handleAssistantLine persists one assistant message and ends the turn when the
// message ends it.
//
// Amp prints a message WHOLE, with every block in one line. The transcript takes
// one row for each block: a tool call owns a span of its own, and a row can open
// only one. Each row is Amp's own line with its content cut to that one block
// and every other field kept. The context usage that the worker calculates
// rides on the message's last row alone.
//
// Nothing here feeds the live generation counter. A message arrives only when
// it is complete, at the same moment as the row that shows it, and each row
// resets that counter, so no count could stay visible.
func (a *Agent) handleAssistantLine(proc *ampProcess, raw []byte) {
	var line ampLine
	if err := json.Unmarshal(raw, &line); err != nil || line.Message == nil {
		slog.Warn("amp assistant line decode failed", "agent_id", a.agentID, "error", err)
		a.persistRaw(raw)
		return
	}
	a.ensureTurn()

	rows, err := splitBlocks(raw)
	if err != nil {
		slog.Warn("amp assistant line split failed", "agent_id", a.agentID, "error", err)
		a.persistRaw(raw)
		return
	}
	usageMetadata := a.recordUsage(line.Message.Usage)
	reply, frameIndex := a.captureReplyFrame(line.SessionID)
	var frame ampReplyFrame
	var replyBlocks []ampBlock
	replyWriteFailed := false
	lastKept := -1
	for i, row := range rows {
		if assistantBlockKept(row.block) {
			lastKept = i
		}
	}
	for i, row := range rows {
		if !assistantBlockKept(row.block) {
			continue
		}
		content := agent.MessageContent{Original: row.line}
		if reply != nil {
			replyBlocks = append(replyBlocks, row.block)
			if row.block.Type == contracts.AmpBlockTypeText {
				content.AgentSessionID = reply.receipt.SessionID
				content.IdempotencyKey = replyTextMessageKey(reply.receipt, frameIndex, i)
				frame.textKeys = append(frame.textKeys, content.IdempotencyKey)
			}
		}
		if i == lastKept {
			content.Metadata = usageMetadata
		}
		switch row.block.Type {
		case contracts.AmpBlockTypeToolUse:
			a.openToolCall(row.block, content)
		default:
			if row.block.Type == contracts.AmpBlockTypeText {
				a.noteAssistantText(row.block.Text)
			}
			if err := a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}); !agent.OutputRetained(err) {
				replyWriteFailed = true
				slog.Error("amp persist assistant row", "agent_id", a.agentID, "error", err)
			}
		}
	}
	if reply != nil {
		frame.digest, err = ampReplyFrameDigest(replyBlocks)
		a.retainReplyFrame(reply, frame, replyWriteFailed || err != nil)
	}

	a.bumpExportGen()
	a.mu.Lock()
	if a.turn.active {
		a.turn.assistantMessages++
		if reply == nil {
			a.turn.untrackedFrames++
		}
	}
	end := ampDeferredTurnEnd{
		generation: a.turnGeneration, assistantMessages: a.turn.assistantMessages,
	}
	pendingSteer := a.pendingTrackedSteerLocked(line.SessionID)
	a.mu.Unlock()
	isEndTurn := line.Message.StopReason != nil && *line.Message.StopReason == stopReasonEndTurn
	if isEndTurn && (pendingSteer || a.hasPendingSteerWork()) {
		a.noteLiveAssistant(line.SessionID, reply, frame, false)
		a.verifySteeredTurnEndAsync(proc, line.SessionID, end)
		return
	}
	a.noteLiveAssistant(line.SessionID, reply, frame, isEndTurn)
	if isEndTurn {
		a.finishTurn(agent.MessageCompletionComplete, nil)
	}
}

// assistantBlockKept reports whether one assistant block reaches the transcript.
// An empty text or thinking block states nothing: an OpenAI model sends an empty
// thinking block for its encrypted reasoning. A redacted thinking block holds
// only data the reader cannot read.
func assistantBlockKept(block ampBlock) bool {
	switch block.Type {
	case contracts.AmpBlockTypeText:
		return agent.TrimJavaScriptSpace(block.Text) != ""
	case contracts.AmpBlockTypeThinking:
		return agent.TrimJavaScriptSpace(block.Thinking) != ""
	case blockTypeRedactedThinking:
		return false
	default:
		// A tool call, or a block this build does not know, which reaches the
		// transcript as an inspectable card.
		return true
	}
}

// ensureTurn starts a turn for model output or a matched steer echo while idle.
// Amp starts one by itself when a steering message reached its queue after the
// turn it was meant for ended: the server then runs the message as a turn of
// its own.
func (a *Agent) ensureTurn() {
	now := a.now()
	a.mu.Lock()
	if a.turn.active {
		a.mu.Unlock()
		return
	}
	a.startTurnLocked(now)
	a.mu.Unlock()
	a.PublishTurnActive()
}

// noteAssistantText records the text of the turn's latest assistant message,
// which the turn's `result` states.
func (a *Agent) noteAssistantText(text string) {
	a.mu.Lock()
	if a.turn.active {
		a.turn.lastText = text
	}
	a.mu.Unlock()
}

// handleUserLine closes tool results and schedules async export reconciliation
// for a prompt echo when tracked steers are pending.
func (a *Agent) handleUserLine(proc *ampProcess, raw []byte) {
	rows, err := splitBlocks(raw)
	if err != nil {
		slog.Warn("amp user line split failed", "agent_id", a.agentID, "error", err)
		return
	}
	hasPrompt, valid := false, true
	for _, row := range rows {
		switch row.block.Type {
		case contracts.AmpBlockTypeToolResult:
			a.closeToolCall(row.block, row.line)
		case contracts.AmpBlockTypeText:
			var fields map[string]json.RawMessage
			if json.Unmarshal(row.rawBlock, &fields) != nil {
				valid = false
				continue
			}
			if _, ok := providerkit.RawString(fields["text"]); !ok {
				valid = false
				continue
			}
			hasPrompt = true
		case blockTypeImage:
			// An image-only steer has no text block but still needs its echo.
			hasPrompt = true
		default:
			valid = false
		}
	}
	if valid && (hasPrompt || len(rows) == 0) {
		var echo struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(raw, &echo) == nil {
			a.observeSteeredInputAsync(proc, echo.SessionID)
		}
	}
}

// handleResultLine ends the work of the process. Amp prints `result` once, just
// before it exits. It prints it after stdin closed and the agent went idle,
// after an error ended the session, or after a signal. So the result ends
// whatever turn ran, and the next message starts a new process.
//
// The stop of the user is a note on the turn (turnState.interruptRequested).
// The note says only that the agent sent the signal. The `result` says why the
// process ended, and the two can differ. Amp prints the same cancel `result` for
// each signal, whatever the process was doing. So the `result` of a stop does
// not tell a finished turn from an aborted one (probed on 0.0.1791074829):
//
//   - A turn that finished before Amp read the signal ended at its end_turn
//     message already, and the note went with the turn. The cancel `result` that
//     follows answers the signal, so it states nothing.
//   - A failure that won the race against the signal prints the failure, not the
//     cancel wording. The turn failed on its own, so the note does not turn it
//     into an interruption.
//   - Every other stop prints the cancel wording, and the turn is interrupted.
//
// An error that ended a turn that the user did not stop asks the exit handler to
// resume the thread at once. The transcript states an error with no turn
// running, unless it answers the signal of the agent. A success with no turn
// running (the answer to closing stdin) states nothing.
func (a *Agent) handleResultLine(proc *ampProcess, raw []byte) {
	if proc != nil {
		proc.sawResult.Store(true)
		proc.markEnding()
	}
	var line ampLine
	if err := json.Unmarshal(raw, &line); err != nil {
		slog.Warn("amp result line decode failed", "agent_id", a.agentID, "error", err)
	}
	ended := false
	a.endTurnWithRecovery(false, true, func(turn turnState) (agent.MessageCompletion, []byte, bool) {
		ended = true
		switch {
		case turn.interruptRequested && !line.statesFailure():
			return agent.MessageCompletionInterrupted, raw, true
		case line.statesError():
			if proc != nil {
				proc.resumeAfterExit.Store(true)
			}
			return agent.MessageCompletionError, raw, true
		default:
			return agent.MessageCompletionComplete, raw, true
		}
	})
	if !ended {
		a.prepareSteerRecovery()
	}
	if !ended && line.statesError() && !answersSignal(proc, line) {
		a.sink.PersistLeapMuxNotification(map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: line.Error,
		})
	}
}

// openToolCall records one tool call and persists its opening row.
func (a *Agent) openToolCall(block ampBlock, content agent.MessageContent) {
	if block.ID == "" {
		slog.Warn("amp tool call with no id", "agent_id", a.agentID, "tool", block.Name)
		a.persistRaw(content.Original)
		return
	}
	tool := &openTool{
		id:       block.ID,
		name:     block.Name,
		input:    append(json.RawMessage(nil), block.Input...),
		row:      content.Original,
		subagent: isSubagentTool(block.Name),
	}
	a.mu.Lock()
	a.closedSpans.Reopen(block.ID)
	tool.order = a.nextOrder
	a.nextOrder++
	a.tools[block.ID] = tool
	a.mu.Unlock()
	a.bumpExportGen()

	if tool.subagent {
		a.openSubagentRow(tool)
	}
	if err := providerkit.OpenToolSpan(a.sink, content, block.ID, block.Name, false); err != nil {
		slog.Error("amp persist tool call", "agent_id", a.agentID, "tool", block.Name, "error", err)
	}
	// Mark opened and wake waiting permission requests after OpenToolSpan
	// completes (even on persistence error, so a waiting request never starves).
	a.mu.Lock()
	tool.opened = true
	a.mu.Unlock()
	a.bridge.noteToolCall()
}

// closeToolCall persists one tool result and closes its span.
func (a *Agent) closeToolCall(block ampBlock, row []byte) {
	if block.ToolUseID == "" {
		a.persistRaw(row)
		return
	}
	a.mu.Lock()
	if a.closedSpans.WasClosed(block.ToolUseID) {
		a.mu.Unlock()
		return
	}
	tool := a.tools[block.ToolUseID]
	delete(a.tools, block.ToolUseID)
	if a.turn.active {
		a.turn.toolUses++
	}
	a.mu.Unlock()

	name := ""
	if tool != nil {
		name = tool.name
	}
	if err := a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: row}, agent.SpanInfo{
		SpanID:   block.ToolUseID,
		SpanType: name,
		Closing:  true,
	}); err != nil {
		slog.Error("amp persist tool result", "agent_id", a.agentID, "tool", name, "error", err)
	}
	if tool == nil {
		return
	}
	if tool.subagent {
		a.closeSubagentRow(tool.id, subagentStatus(block.IsError))
	}
	a.noteShellResult(tool, toolResultText(block.Content), block.IsError)
}

// finishTurn ends the running turn with a completion the caller already knows.
// resultLine is the `result` Amp printed, or nil for a turn that ended inside
// the process, whose row the worker writes itself.
func (a *Agent) finishTurn(completion agent.MessageCompletion, resultLine []byte) {
	a.endTurn(false, func(turnState) (agent.MessageCompletion, []byte, bool) { return completion, resultLine, true })
}

// endTurn ends the running turn when decide admits it under mu. It closes
// open tool calls and resets spans and progress on teardown or interruption.
// Normal and non-exiting error turns preserve open tool spans.
//
// The Worker persists the end row before it publishes the cleared turn state.
// That publication spends the turn's tool count. See
// agent.TranscriptServices.PersistTurnEnd.
func (a *Agent) endTurn(closeOnTeardown bool, decide func(turn turnState) (agent.MessageCompletion, []byte, bool)) {
	a.endTurnWithRecovery(closeOnTeardown, false, decide)
}

func (a *Agent) endTurnWithRecovery(closeOnTeardown, prepareRecovery bool, decide func(turn turnState) (agent.MessageCompletion, []byte, bool)) {
	endedAt := a.now()
	a.mu.Lock()
	if !a.turn.active {
		a.mu.Unlock()
		return
	}
	turn := a.turn
	completion, resultLine, admitted := decide(turn)
	if !admitted {
		a.mu.Unlock()
		return
	}
	a.turn = turnState{}
	a.finishReplySteersLocked(turn.reply, completion)
	if prepareRecovery && !a.discarding() && !a.stopped && a.hasRecoverableSteerLocked() {
		a.reconciling = true
	}
	closeOpen := closeOnTeardown || completion == agent.MessageCompletionInterrupted
	var open []*openTool
	if closeOpen {
		open = a.takeOpenToolsLocked()
	}
	threadID := a.threadID
	usage := maps.Clone(a.contextUsage)
	a.mu.Unlock()

	if closeOpen {
		// Pending permission prompts cannot outlive tools that this turn end or teardown closes.
		a.bridge.cancelAll(errTurnEnded)
		a.closeIncompleteTools(open, completion)
	}
	if resultLine == nil {
		if completion == agent.MessageCompletionComplete {
			resultLine = successResultLine(threadID, turn)
		} else {
			resultLine = errorResultLine(threadID, interruptedMessage)
		}
	}
	if !a.discarding() {
		content := agent.MessageContent{
			Original:   resultLine,
			Completion: completion,
			Metadata:   turnMetadata(usage, providerkit.TurnDurationMillis(turn.startedAt, endedAt)),
		}
		// The turn made each call it outlived as well, so the count holds them beside
		// the calls that ended with a result: a stop that ended a running command
		// still states that the turn ran one.
		if err := a.sink.PersistTurnEnd(agent.WithToolUseCount(content, turn.toolUses+len(open)), agent.SpanInfo{}); err != nil {
			slog.Error("amp persist turn end", "agent_id", a.agentID, "error", err)
		}
	}
	if closeOpen {
		providerkit.ResetSpansAndProgress(a.sink)
	}
	a.PublishTurnActive()
	a.bumpExportGen()
	a.completeInputReply(turn.reply, completion)
}

// drainAndResetOpenTools closes every remaining open tool call with completion
// and resets spans and progress. The caller holds outputMu.
func (a *Agent) drainAndResetOpenTools(completion agent.MessageCompletion) {
	a.mu.Lock()
	open := a.takeOpenToolsLocked()
	a.mu.Unlock()
	a.closeIncompleteTools(open, completion)
	providerkit.ResetSpansAndProgress(a.sink)
}

// takeOpenToolsLocked removes every open tool call, in the order they started.
// The caller holds mu.
func (a *Agent) takeOpenToolsLocked() []*openTool {
	open := make([]*openTool, 0, len(a.tools))
	for _, tool := range a.tools {
		a.closedSpans.MarkClosed(tool.id)
		open = append(open, tool)
	}
	clear(a.tools)
	sort.Slice(open, func(i, j int) bool { return open[i].order < open[j].order })
	return open
}

// closeIncompleteTools closes each tool call its turn outlived. The closing row
// is the call's own opening row again, with the completion stating that the
// call did not finish, so the transcript never holds a line Amp did not print.
func (a *Agent) closeIncompleteTools(open []*openTool, completion agent.MessageCompletion) {
	for _, tool := range open {
		retained := false
		if !a.discarding() {
			err := a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
				Original:   tool.row,
				Completion: completion,
			}, agent.SpanInfo{SpanID: tool.id, SpanType: tool.name, Closing: true})
			if err != nil {
				slog.Error("amp persist incomplete tool", "agent_id", a.agentID, "tool", tool.name, "error", err)
			}
			retained = agent.OutputRetained(err)
		}
		if !retained {
			a.sink.CloseSpan(tool.id)
		}
		if tool.subagent {
			a.closeSubagentRow(tool.id, agent.IncompleteTaskStatus(completion))
		}
	}
}

// recordUsage broadcasts the context usage of one assistant message, and
// returns the metadata its row carries.
//
// Amp states no context window, so the reading holds the token counts and the
// context size alone. The context is every input token of the request:
// Amp's `input_tokens` counts only the uncached part, and is often zero.
func (a *Agent) recordUsage(usage *ampUsage) []byte {
	if usage == nil {
		return nil
	}
	reading := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{
		Input:      usage.InputTokens,
		CacheWrite: usage.CacheCreationInputTokens,
		CacheRead:  usage.CacheReadInputTokens,
		Output:     usage.OutputTokens,
	})
	reading[contracts.ContextUsageFieldContextTokens] = usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
	a.mu.Lock()
	changed := !maps.Equal(reading, a.contextUsage)
	a.contextUsage = reading
	a.mu.Unlock()
	if changed {
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: maps.Clone(reading)})
	}
	return turnMetadata(reading, nil)
}

// turnMetadata encodes the fields LeapMux calculates for a row: the context
// usage, and a turn's duration.
func turnMetadata(usage map[string]any, durationMs *int64) []byte {
	fields := map[string]any{}
	if len(usage) > 0 {
		fields[contracts.SessionInfoKeyContextUsage] = usage
	}
	if durationMs != nil {
		fields[contracts.MessageMetadataFieldDurationMs] = *durationMs
	}
	if len(fields) == 0 {
		return nil
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		slog.Warn("amp encode row metadata", "error", err)
		return nil
	}
	return encoded
}

// successResultLine is the `result` of a turn that ended inside a process.
func successResultLine(threadID string, turn turnState) []byte {
	return encodeResultLine(resultLine{
		Type:      contracts.AmpLineTypeResult,
		Subtype:   contracts.AmpResultSubtypeSuccess,
		NumTurns:  turn.assistantMessages,
		Result:    turn.lastText,
		SessionID: threadID,
	})
}

// errorResultLine is the `result` of a turn whose process ended with none.
func errorResultLine(threadID, message string) []byte {
	return encodeResultLine(resultLine{
		Type:      contracts.AmpLineTypeResult,
		Subtype:   contracts.AmpResultSubtypeErrorDuringExecution,
		IsError:   true,
		Error:     message,
		SessionID: threadID,
	})
}

func encodeResultLine(line resultLine) []byte {
	encoded, err := json.Marshal(line)
	if err != nil {
		// Every field is a string, a bool or an int, which always encodes.
		panic(err)
	}
	return encoded
}

// persistRaw persists a line this build cannot read, so the reader can still
// inspect it.
func (a *Agent) persistRaw(raw []byte) {
	sessionID := providerkit.StringField(raw, "session_id")
	a.mu.Lock()
	current := a.threadID
	a.mu.Unlock()
	if sessionID != "" && sessionID != current {
		slog.Debug("ignore an Amp frame from another session", "agent_id", a.agentID, "session_id", sessionID)
		return
	}
	if err := a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}, agent.SpanInfo{}); err != nil {
		slog.Error("amp persist an unknown line", "agent_id", a.agentID, "error", err)
	}
}

// blockRow is one content block, and the line cut down to it.
type blockRow struct {
	rawBlock json.RawMessage
	block    ampBlock
	line     []byte
}

// splitBlocks returns one row for each content block of an assistant or user
// line: Amp's own line, with `message.content` holding that block alone and
// every other field unchanged.
func splitBlocks(raw []byte) ([]blockRow, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	var message map[string]json.RawMessage
	if err := json.Unmarshal(top["message"], &message); err != nil {
		return nil, err
	}
	var blocks []json.RawMessage
	if len(message["content"]) > 0 {
		if err := json.Unmarshal(message["content"], &blocks); err != nil {
			return nil, err
		}
	}
	rows := make([]blockRow, 0, len(blocks))
	for _, rawBlock := range blocks {
		var block ampBlock
		if err := json.Unmarshal(rawBlock, &block); err != nil {
			return nil, err
		}
		message["content"] = json.RawMessage("[" + string(rawBlock) + "]")
		encodedMessage, err := json.Marshal(message)
		if err != nil {
			return nil, err
		}
		top["message"] = encodedMessage
		line, err := json.Marshal(top)
		if err != nil {
			return nil, err
		}
		rows = append(rows, blockRow{rawBlock: rawBlock, block: block, line: line})
	}
	return rows, nil
}
