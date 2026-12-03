package acp

import (
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ToolCallIDSpanForMethods returns a ControlRequestSpanID hook that reads the
// params.toolCallId field for any of the listed JSON-RPC methods.
func ToolCallIDSpanForMethods(methods ...string) func(*providerkit.ParsedLine) string {
	return func(line *providerkit.ParsedLine) string {
		if slices.Contains(methods, line.Method) {
			return providerkit.StringField(line.Params, "toolCallId")
		}
		return ""
	}
}

// WithOptionValue claims approvals while the effective option retains its value.
// The callback must not wait for delivery or acquire the settings lock again.
func (b *Base) WithOptionValue(id, value string, claim func()) {
	b.WithPresetOptions(map[string]string{id: value}, claim)
}

// WithPresetOptions claims approvals while every option of preset retains its
// value. It claims nothing for an empty preset, for an empty value, and after the
// agent stopped. The callback must not wait for delivery or acquire the settings
// lock again.
func (b *Base) WithPresetOptions(preset map[string]string, claim func()) {
	b.Mu.Lock()
	defer b.Mu.Unlock()
	if len(preset) == 0 || b.StoppedLocked() {
		return
	}
	for id, value := range preset {
		if value == "" || b.effectiveOptionLocked(id) != value {
			return
		}
	}
	claim()
}

// BypassPresetHook returns the WithBypassPermission hook of a provider whose Bypass
// preset sets options that this Base holds: the standing approval holds while every
// option of the preset retains its value. The hook reads the provider's Registration,
// so the preset and the standing approval state Bypass once.
func (b *Base) BypassPresetHook(presets agent.PermissionPresets) func(claim func()) {
	bypass := presets[agent.PermissionPresetBypass]
	return func(claim func()) { b.WithPresetOptions(bypass, claim) }
}

// effectiveOptionLocked returns the value that option id takes effect with: a
// deferred write wins over the reported value, and the permission mode lives in
// its own field. Caller holds b.Mu.
func (b *Base) effectiveOptionLocked(id string) string {
	if id == agent.OptionIDPermissionMode {
		return b.permissionMode
	}
	if deferred, exists := b.options.deferredWrites[id]; exists {
		return deferred
	}
	return b.options.values[id]
}

func (b *Base) approvePendingPermissions() {
	if b.hooks.WithBypassPermission != nil {
		b.hooks.WithBypassPermission(func() { b.ApproveOutstandingControlRequests(nil) })
	}
}

// PublishSessionControlRequest checks ownership before publication or automatic approval.
// Foreign and retired sessions receive a refusal because their work appears in no transcript.
// Accepted requests retain their owning session. The Worker accepts answers only in that session.
// Streamed text is stored first so the reader sees it before the request.
// The provider observer runs before publication, so a later withdrawal finds the registered request.
func (b *Base) PublishSessionControlRequest(line *providerkit.ParsedLine, cancelAnswer any) {
	sessionID := controlRequestSessionID(line.Params)
	if !b.ServesSession(sessionID) {
		b.refuseControlRequest(line, sessionID, cancelAnswer)
		return
	}
	needsTurn := cancelAnswer != nil || !b.hooks.AnswerlessControlsOutliveTurns
	var sink agent.ControlServices = b.sink
	owner := providerkit.ControlRequestOwner{SessionID: b.agentSessionOfControlRequest(sessionID)}
	if b.hooks.ControlOwner != nil {
		resolved, err := b.hooks.ControlOwner(sessionID, line, needsTurn)
		if err != nil {
			slog.Warn("resolve the control request owner", "agent_id", b.AgentID(), "session_id", sessionID, "error", err)
			b.replyToRefusedControlRequest(line, cancelAnswer, err.Error())
			return
		}
		if resolved.SessionID != "" && resolved.SessionID != sessionID {
			if !b.ServesSession(resolved.SessionID) {
				b.refuseControlRequest(line, resolved.SessionID, cancelAnswer)
				return
			}
			sessionID = resolved.SessionID
			owner.SessionID = b.agentSessionOfControlRequest(sessionID)
		}
		if resolved.Refuse {
			b.refuseControlRequest(line, sessionID, cancelAnswer)
			return
		}
		if resolved.Sink != nil {
			sink = resolved.Sink
			if sessionID != "" {
				owner.SessionID = sessionID
			}
		}
		if needsTurn && resolved.TurnID != "" {
			owner.TurnID = resolved.TurnID
			owner.InputIDs = resolved.InputIDs
		}
	}
	if needsTurn && owner.TurnID == "" {
		owner.TurnID = b.controlRequestTurnID(sessionID, line)
	}
	b.storeTextBeforeControlRequest(sessionID)
	if b.hooks.ControlRequestObserver != nil {
		b.hooks.ControlRequestObserver(sessionID, line)
	}
	var spanID string
	if b.hooks.ControlRequestSpanID != nil {
		spanID = b.hooks.ControlRequestSpanID(line)
	}
	if spanID == "" && line.Method == acpMethodSessionRequestPermission {
		spanID = permissionParamsToolSpanID(line.Params)
	}
	var answer any
	if line.Method == acpMethodSessionRequestPermission && b.hooks.WithBypassPermission != nil &&
		b.hooks.PermissionAllowsBypass != nil && b.hooks.PermissionAllowsBypass(line) {
		answer = permissionApprovalAnswer(line.Params)
	}
	request := providerkit.ControlRequestPublication{
		Owner: owner, Content: line.Raw, SpanID: spanID, CancelAnswer: cancelAnswer, ApproveAnswer: answer,
	}
	if answer == nil {
		publication := b.PublishControlRequest(sink, request)
		b.bindURLElicitation(line, publication)
		return
	}
	queued := false
	b.hooks.WithBypassPermission(func() {
		queued = b.ApproveUnpublishedControlRequest(sink, request)
	})
	if queued {
		return
	}
	publication := b.PublishControlRequest(sink, request)
	// A mode change can finish between the first check and request registration.
	b.hooks.WithBypassPermission(func() { b.ApproveOutstandingControlRequest(publication) })
}

func permissionParamsToolSpanID(params json.RawMessage) string {
	var request struct {
		ToolCall struct {
			ToolCallID string `json:"toolCallId"`
		} `json:"toolCall"`
	}
	if json.Unmarshal(params, &request) != nil {
		return ""
	}
	return request.ToolCall.ToolCallID
}

// permissionApprovalAnswer selects one offered approval without granting a lasting rule.
// Ambiguous or absent options require a manual decision.
func permissionApprovalAnswer(params json.RawMessage) any {
	var request struct {
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(params, &request) != nil {
		return nil
	}
	selected := ""
	ids := make(map[string]bool, len(request.Options))
	for _, option := range request.Options {
		if option.ID == "" || ids[option.ID] {
			return nil
		}
		ids[option.ID] = true
		if option.Kind == contracts.ACPPermissionKindAllowOnce {
			if selected != "" {
				return nil
			}
			selected = option.ID
		}
	}
	if selected == "" {
		return nil
	}
	return map[string]any{"outcome": map[string]string{"outcome": contracts.ACPPermissionOutcomeSelected, "optionId": selected}}
}
