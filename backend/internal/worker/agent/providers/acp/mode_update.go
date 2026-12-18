package acp

import (
	"encoding/json"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// handleACPModeUpdate preserves the native record and updates the provider's mode axis.
func (b *Base) handleACPModeUpdate(update json.RawMessage) {
	if err := b.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: update}, agent.SpanInfo{}); agent.OutputFailed(err) {
		slog.Error("persist ACP mode update", "provider", b.ProviderName(), "agent_id", b.AgentID(), "error", err)
	}
	var mode struct {
		CurrentModeID string `json:"currentModeId"`
	}
	if err := json.Unmarshal(update, &mode); err != nil {
		slog.Warn("decode ACP mode update", "provider", b.ProviderName(), "agent_id", b.AgentID(), "error", err)
		return
	}
	b.ObserveCurrentMode(mode.CurrentModeID)
}

// ObserveCurrentMode records a mode that the agent reports it entered, on the
// secondary axis of the provider. The base reads the standard
// current_mode_update. A provider whose agent reports a mode change on a
// notification of its own calls this for it, so both reports reach one
// setting and one broadcast. An empty mode states nothing and changes
// nothing.
func (b *Base) ObserveCurrentMode(modeID string) {
	if modeID == "" {
		return
	}
	b.Mu.Lock()
	changed := b.observeCurrentModeLocked(modeID)
	b.Mu.Unlock()
	if changed {
		b.BroadcastSettingsRefresh()
	}
}

// ObserveCurrentModeForSession records a mode only for its original session.
// Call the returned notification after releasing every provider mutex.
// A nil notification means that the session expired or the mode did not change.
func (b *Base) ObserveCurrentModeForSession(sessionID, modeID string) func() {
	if sessionID == "" || modeID == "" {
		return nil
	}
	b.Mu.Lock()
	if b.sessionID != sessionID {
		b.Mu.Unlock()
		return nil
	}
	changed := b.observeCurrentModeLocked(modeID)
	b.Mu.Unlock()
	if !changed {
		return nil
	}
	return b.BroadcastSettingsRefresh
}

// observeCurrentModeLocked requires Mu and changes no publisher state.
func (b *Base) observeCurrentModeLocked(modeID string) bool {
	axis := b.secondaryChannel()
	b.nativeModeID = modeID
	b.secondaryReports++
	changed := *axis.field != modeID
	*axis.field = modeID
	return changed
}
