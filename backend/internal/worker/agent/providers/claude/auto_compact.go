package claude

import (
	"encoding/json"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
)

// claudeContextUsageRequest asks for the context window that the session uses and for the token count at which Claude
// Code compacts the context by itself. The full detail also counts the tokens of each category, which costs up to
// about 30 requests to the count_tokens API. The summary makes none (verified against Claude Code 2.1.355).
const claudeContextUsageRequest = `{"subtype":"get_context_usage","detail":"summary"}`

const claudeAutoCompactWorkKey = "auto-compact"

// claudeContextUsageReply holds the fields of a get_context_usage reply that state the automatic compaction.
type claudeContextUsageReply struct {
	MaxTokens            int64 `json:"maxTokens"`
	AutoCompactThreshold int64 `json:"autoCompactThreshold"`
	IsAutoCompactEnabled bool  `json:"isAutoCompactEnabled"`
}

// autoCompactInfo returns the auto_compact value that the reply states, or an empty value for a reply without a window.
func (r claudeContextUsageReply) autoCompactInfo() map[string]any {
	info := map[string]any{}
	if r.MaxTokens <= 0 {
		return info
	}
	info[contracts.AutoCompactFieldWindow] = r.MaxTokens
	if r.IsAutoCompactEnabled && r.AutoCompactThreshold > 0 {
		info[contracts.AutoCompactFieldThreshold] = r.AutoCompactThreshold
	}
	return info
}

// refreshAutoCompact publishes when Claude Code compacts the context by itself. It returns at once, and the request
// runs in the background, so it delays neither a turn nor the output of the CLI.
//
// No other message states these values. A result reports the window of the model in modelUsage, and not the smaller
// window that the user or Claude Code selects for the compaction. get_settings reports a window that a settings file
// sets, but not the default.
//
// Call it after each event that can change the values: the startup, a change of the settings, and the end of each turn.
// A turn can change them because it runs a command such as /autocompact or /model. The first turn also loads the
// default window of the account: Claude Code 2.1.355 can report 1M before that turn, and 400K after it.
func (a *Agent) refreshAutoCompact() {
	if a.Context() == nil {
		// No process runs that could answer.
		return
	}
	a.autoCompactWork.Run(claudeAutoCompactWorkKey, a.publishAutoCompact)
}

// publishAutoCompact runs only as the one operation of autoCompactWork, which also guards autoCompactModel.
func (a *Agent) publishAutoCompact() {
	a.Mu.Lock()
	model := a.model
	a.Mu.Unlock()

	resp, err := a.sendControlAndWait(a.Context(), claudeContextUsageRequest, a.APITimeout())
	if a.IsStopped() {
		return
	}
	var reply claudeContextUsageReply
	if err == nil {
		err = json.Unmarshal(resp.RawResponse, &reply)
	}
	if err != nil {
		// A CLI that does not support the request refuses it after each turn, so this is no warning.
		slog.Debug("get_context_usage failed", "agent_id", a.AgentID(), "error", err)
		if a.autoCompactModel == model {
			// The last reply still describes this model.
			return
		}
		reply = claudeContextUsageReply{}
	}
	a.autoCompactModel = model
	a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyAutoCompact: reply.autoCompactInfo()})
}
