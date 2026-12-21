package grok

import (
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// turnState follows which prompt Grok runs now. Guarded by Agent.stateMu.
//
// Grok starts turns by itself: a background subagent or command that finished
// wakes the parent, a goal runs its next round, and a steer that reached an
// idle session becomes a front-of-queue prompt. None of them has a
// session/prompt, so no JSON-RPC response ends them. The queue notification
// states that a prompt started, with its id, and `turn_completed` states that
// it ended -- the only end such a turn has.
//
// LeapMux states the id of each prompt that it sends (adjustPromptParams), so a
// running prompt whose id it did not state is one that Grok started.
type turnState struct {
	// running is the prompt id Grok reported running last, in the main session.
	running string
	// own holds the ids of LeapMux's prompts that did not complete yet.
	own map[string]bool
	// agentTurn is the prompt id of the turn that GROK started, while it runs
	// or waits for the end of LeapMux's prompt before it.
	agentTurn string
	// agentTurnContent is the prompt id that the content of the agent turn
	// states, when it differs from agentTurn. Grok Build 2.0 names the turn
	// that a finished background task starts `remote-turn-<id>` in the queue,
	// and `task-completed-<call>#<id>` on its content and its turn_completed.
	agentTurnContent string
	// totalCostUSDMicros accumulates provider-reported turn costs for the
	// current session so SessionInfo broadcasts total_cost_usd cleanly.
	totalCostUSDMicros int64
}

// grokPromptIDKey is the `_meta` key of a prompt's id, which Grok takes from
// the client when the client states one.
const grokPromptIDKey = "promptId"

// adjustPromptParams states the id of a prompt that LeapMux sends.
func (a *Agent) adjustPromptParams(params map[string]any) {
	id := uuid.NewString()
	a.stateMu.Lock()
	if a.turns.own == nil {
		a.turns.own = make(map[string]bool)
	}
	a.turns.own[id] = true
	a.stateMu.Unlock()
	meta, _ := params["_meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta[grokPromptIDKey] = id
	params["_meta"] = meta
}

// handleQueueChanged reads the start of a turn. A prompt whose id LeapMux did
// not state is a turn the agent started by itself, so the base opens it: the
// reader sees the agent working, and the worker queues input behind it rather
// than starting a second turn inside it.
func (a *Agent) handleQueueChanged(params json.RawMessage) {
	var queue struct {
		SessionID       string `json:"sessionId"`
		RunningPromptID string `json:"runningPromptId"`
	}
	if err := json.Unmarshal(params, &queue); err != nil {
		slog.Warn("grok queue notification unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	if queue.RunningPromptID == "" {
		return
	}
	if !a.IsCurrentSession(queue.SessionID) {
		return
	}
	a.stateMu.Lock()
	if queue.RunningPromptID == a.turns.running {
		a.stateMu.Unlock()
		return
	}
	// A new prompt runs, so the one before it is over whatever reported it.
	delete(a.turns.own, a.turns.running)
	a.turns.running = queue.RunningPromptID
	own := a.turns.own[queue.RunningPromptID]
	a.stateMu.Unlock()
	if own {
		// A prompt of LeapMux's. Its own response ends the turn.
		return
	}
	// Begin outside the lock: it publishes the turn state, which broadcasts.
	if !a.BeginAgentTurn() {
		return
	}
	a.stateMu.Lock()
	a.turns.agentTurn = queue.RunningPromptID
	a.turns.agentTurnContent = ""
	a.stateMu.Unlock()
}

// handleTurnCompleted reads the end of a turn. In the main session it ends a
// turn that Grok started; the response of a prompt LeapMux sent ends that one.
// In a child session it ends the turn of a subagent, whose text then reaches
// its transcript.
func (a *Agent) handleTurnCompleted(notification grokNotification, raw []byte, main bool) {
	var completed struct {
		PromptID   string `json:"prompt_id"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(notification.Update, &completed); err != nil {
		slog.Warn("grok turn_completed unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	if !main {
		if rowKey := a.childRowForSession(notification.SessionID); rowKey != "" {
			a.clearPermissionChecks(notification.SessionID)
			a.FinishChildTurn(rowKey)
		}
		return
	}
	a.stateMu.Lock()
	delete(a.turns.own, completed.PromptID)
	agentTurn := a.turns.agentTurn
	if agentTurn != "" && (completed.PromptID == "" || completed.PromptID == agentTurn ||
		completed.PromptID == a.turns.agentTurnContent) {
		a.turns.agentTurn = ""
		a.turns.agentTurnContent = ""
	} else {
		agentTurn = ""
	}
	a.stateMu.Unlock()
	if agentTurn == "" {
		return
	}
	// The agent's own frame is the turn-end row. The browser plugin reads its
	// stop reason into the divider, as it reads the prompt response of a turn
	// LeapMux started.
	a.EndAgentTurn(json.RawMessage(raw))
	// A trusted repository that waited for the turn loads now.
	a.reopenTrustedSession()
}

func grokTurnEndCompletion(frame json.RawMessage) agent.MessageCompletion {
	var envelope struct {
		Params struct {
			Update struct {
				StopReason string `json:"stop_reason"`
			} `json:"update"`
		} `json:"params"`
	}
	if json.Unmarshal(frame, &envelope) != nil {
		return ""
	}
	switch envelope.Params.Update.StopReason {
	case "cancelled":
		return agent.MessageCompletionInterrupted
	case "error":
		return agent.MessageCompletionError
	default:
		return ""
	}
}

// grokActivePrompt reports the prompt that runs in sessionID, the current
// session, and whether it is a turn of Grok's own.
func (a *Agent) grokActivePrompt(sessionID string) (promptID string, agentInitiated bool) {
	if sessionID == "" || !a.IsCurrentSession(sessionID) {
		return "", false
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	promptID = a.turns.running
	return promptID, promptID != "" && promptID == a.turns.agentTurn
}

// readNotificationMetadata reads the metadata of one session update of the
// main session: the context in use (reportContextInUse) and the prompt that
// produced the update (nameAgentTurn).
func (a *Agent) readNotificationMetadata(_ string, metadata map[string]json.RawMessage) {
	a.reportContextInUse(metadata)
	a.nameAgentTurn(metadata)
}

// nameAgentTurn records the prompt id that the content of a running agent turn
// states, when it differs from the id that the queue reported (see
// turnState.agentTurnContent). The updates of one session arrive in order, and
// every update of the prompt before the agent turn precedes the queue change
// that started it, so the first prompt id after that change is the agent
// turn's own.
func (a *Agent) nameAgentTurn(metadata map[string]json.RawMessage) {
	promptID, _ := providerkit.RawString(metadata[grokPromptIDKey])
	if promptID == "" {
		return
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.turns.agentTurn != "" && a.turns.agentTurnContent == "" && promptID != a.turns.agentTurn {
		a.turns.agentTurnContent = promptID
	}
}

// grokContextTokensMeta names the field of a session update's notification
// metadata that states how many tokens the conversation fills after the
// latest model request. Grok's own TUI reads it as the context in use.
const grokContextTokensMeta = "totalTokens"

// reportContextInUse broadcasts the context that the conversation fills.
//
// Grok Build 2.0 states it after each model request, in the metadata of the
// available-commands update that follows the request. The per-request counts
// of its `response_completed` notification are all zero, so that notification
// states nothing about the context. The total has no breakdown, as an ACP
// `usage_update` has none, so it lands on the input count.
func (a *Agent) reportContextInUse(metadata map[string]json.RawMessage) {
	tokens, present := providerkit.RawInt64(metadata[grokContextTokensMeta])
	if !present || tokens < 0 {
		return
	}
	usage := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{Input: tokens})
	if window := a.CurrentModelContextWindow(); window > 0 {
		usage[contracts.ContextUsageFieldContextWindow] = window
	}
	a.Sink().BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: usage})
}

// reportCompaction reads one automatic compaction frame. The start is live
// state only: the running indicator draws it, and no row spins until an end
// arrives. Each end closes the buffered text, ends the live state, and stores
// its native frame as the boundary the reader sees.
func (a *Agent) reportCompaction(updateType string, update json.RawMessage, raw []byte) {
	switch updateType {
	case grokUpdateAutoCompactStarted:
		providerkit.PublishCompaction(a.Sink(), "auto")
	case contracts.GrokNotificationAutoCompactCompleted,
		contracts.GrokNotificationAutoCompactFailed,
		contracts.GrokNotificationAutoCompactCancelled:
		a.FlushBufferedOutput(agent.MessageCompletionComplete)
		sessionID := a.CurrentSessionID()
		if _, err := a.Sink().PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw, AgentSessionID: sessionID}); agent.OutputFailed(err) {
			slog.Error("grok persist compaction frame", "agent_id", a.AgentID(), "error", err)
		}
		providerkit.EndCompaction(a.Sink())
	default:
	}
}

// reportRetry reads a model request that Grok retries. The turn looks idle
// while Grok waits out its backoff, so the native frame itself becomes the
// retry row the reader watches. The failed attempt's buffered text is
// discarded, and the first genuine model output after the retry resolves the
// row (observeRetryContent).
//
// Only a retry in progress is stated. An exhausted or failed retry ends the
// turn with an error, which the turn's own end reports.
func (a *Agent) reportRetry(update json.RawMessage, raw []byte) {
	var retry struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(update, &retry); err != nil || retry.Type != "retrying" {
		return
	}
	a.DiscardBufferedOutput()
	sessionID := a.CurrentSessionID()
	if _, err := a.Sink().PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw, AgentSessionID: sessionID}); agent.OutputFailed(err) {
		slog.Error("grok persist retry frame", "agent_id", a.AgentID(), "error", err)
	}
	a.retryResolution.NoteRetry()
}

// observeRetryContent resolves a pending retry row at the first genuine model
// output after the retry frame: a message or thought chunk, or a tool call.
// Grok Build 2.0 sends the text of a failed attempt before its retry frame,
// whose discard drops it, so every content after the frame is the retried
// request's. It claims no update.
func (a *Agent) observeRetryContent(sessionID string, _ agent.ProviderServices, update json.RawMessage) bool {
	if !a.IsCurrentSession(sessionID) {
		return false
	}
	var header struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(update, &header) != nil {
		return false
	}
	switch header.SessionUpdate {
	case contracts.ACPUpdateAgentMessageChunk, contracts.ACPUpdateAgentThoughtChunk, contracts.ACPUpdateToolCall:
		a.retryResolution.Resolve(a.Sink())
	}
	return false
}
