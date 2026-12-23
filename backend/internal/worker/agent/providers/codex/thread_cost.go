package codex

import (
	"encoding/json"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
)

const threadCostWork = "thread-cost"

// refreshThreadCost asks Codex for the cost of the main thread and publishes it.
// The request runs off the read loop, because the read loop delivers its reply.
//
// Codex asks the ChatGPT backend for the usage of the thread. The backend states
// US dollars only for some accounts: Codex 0.179.0 documents the cost for
// ChatGPT Enterprise workspaces. An API key gets an error.
//
// A turn that LeapMux stops for a retry asks nothing: the replacement turn asks
// at its own end.
func (a *Agent) refreshThreadCost() {
	a.Mu.Lock()
	retrying := a.retry != nil
	a.Mu.Unlock()
	if retrying {
		return
	}
	a.costWork.Run(threadCostWork, a.readThreadCost)
}

func (a *Agent) readThreadCost() {
	threadID := a.currentThreadID()
	if threadID == "" || a.IsStopped() {
		return
	}
	params, err := json.Marshal(map[string]string{"threadId": threadID})
	if err != nil {
		return
	}
	reply, err := a.SendRequestContext(a.Context(), codexMethodAccountUsageRead, params, a.APITimeout())
	if err != nil {
		slog.Debug("codex stated no usage of the thread", "agent_id", a.AgentID(), "error", err)
		return
	}
	costMicros, ok := decodeThreadCost(reply, threadID)
	if !ok {
		return
	}
	a.Mu.Lock()
	changed := a.threadID == threadID && (a.costThreadID != threadID || a.costMicros != costMicros)
	if changed {
		a.costThreadID, a.costMicros = threadID, costMicros
	}
	a.Mu.Unlock()
	if changed {
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyTotalCostUsd: float64(costMicros) / 1e6})
	}
}

// decodeThreadCost returns the cost of the thread in millionths of a US dollar.
// The native cost is the billed one, so it wins over the estimate that the
// backend derives from the credits. A cost of zero is no cost: an account
// without a price in US dollars must not show "$0.0000".
func decodeThreadCost(reply json.RawMessage, threadID string) (int64, bool) {
	var usage struct {
		ThreadUsage *struct {
			ThreadID                string `json:"threadId"`
			NativeUsageUSDMicros    *int64 `json:"nativeUsageUsdMicros"`
			EstimatedUsageUSDMicros *int64 `json:"estimatedUsageUsdMicros"`
		} `json:"threadUsage"`
	}
	if json.Unmarshal(reply, &usage) != nil || usage.ThreadUsage == nil || usage.ThreadUsage.ThreadID != threadID {
		return 0, false
	}
	for _, micros := range []*int64{usage.ThreadUsage.NativeUsageUSDMicros, usage.ThreadUsage.EstimatedUsageUSDMicros} {
		if micros != nil && *micros > 0 {
			return *micros, true
		}
	}
	return 0, false
}
