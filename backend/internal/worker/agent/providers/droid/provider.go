package droid

import (
	"context"
	"encoding/json"

	"github.com/leapmux/leapmux/internal/util/optionmap"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// droidProvider is the stateless wire-format plugin for Factory Droid. It
// answers the questions the service layer asks without a running agent. A
// default the provider takes as it is needs no method here.
type droidProvider struct {
	agent.ProviderDefaults
}

// Classify identifies compaction boundaries and folds retry notices. It keeps the latest MCP failure set.
func (droidProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	switch providerkit.StringField(raw, "type") {
	case contracts.DroidNotificationMcpStatusChanged:
		return agent.ProviderScopedNotification("droid:mcp_status")
	case contracts.DroidNotificationLlmRetry:
		return agent.APIRetryNotification()
	case contracts.DroidNotificationSessionCompacted:
		return agent.CompactionBoundaryNotification()
	case contracts.DroidNotificationError:
		return agent.AgentErrorNotification()
	}
	return agent.NotificationClassification{}
}

// IsInterrupt recognizes the raw interrupt frame that SendRawInput takes. The
// browser interrupts through the InterruptAgent call; the frame is for a caller
// of SendAgentRawMessage.
func (droidProvider) IsInterrupt(content string) bool {
	return isDroidRawInterrupt([]byte(content))
}

// PlanModeControl reads Droid's review tools: the spec-mode exit, and the
// mission proposal, which Droid groups with it for the plan-file handoff.
func (droidProvider) PlanModeControl(toolName string) agent.PlanModeControlKind {
	if toolName == contracts.DroidToolExitSpecMode || toolName == contracts.DroidToolProposeMission {
		return agent.PlanModeControlExit
	}
	return agent.PlanModeControlNone
}

// PlanModePermissionMode states the mode an approved plan switches to. Droid
// leaves spec mode through its own tool, so no LeapMux mode change follows.
func (droidProvider) PlanModePermissionMode(agent.PlanModeControlKind) string { return "" }

// ResolveControlResponse turns the neutral answer into Droid's own answer.
func (droidProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	return droidResolveControlResponse(ctx)
}

// ListStoredSessions reads Factory Droid's own session store.
func (droidProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return droidStoredSessions(ctx, q)
}

// SupportsFork reports that Factory Droid supports native conversation-history
// forking via the droid.fork_session stream-jsonrpc request.
func (droidProvider) SupportsFork() bool { return true }

// ChildCapabilities states the native child operations that this provider supports.
// Messages use a separate process loaded with the child session; the root
// stream RPC process ignores params.sessionId when choosing where to execute.
// A native background child's running process cannot be interrupted through that route.
func (droidProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: false}
}
