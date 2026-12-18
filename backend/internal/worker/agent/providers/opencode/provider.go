package opencode

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// opencodeProvider is the wire-format plugin for OpenCode.
type opencodeProvider struct{ agent.ProviderDefaults }

func (opencodeProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	return validateOpenCodeAttachment(attachment)
}

func (opencodeProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: true}
}

func (opencodeProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	var frame struct {
		Type   string `json:"type"`
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return agent.NotificationClassification{}
	}
	if slices.Contains(contracts.OpenCodeNativeMetadataEventMembers, frame.Type) ||
		slices.Contains(contracts.OpenCodeNativeMetadataMessageTypeMembers, frame.Type) {
		return agent.StatusNotification()
	}
	switch frame.Type {
	case contracts.OpenCodeNativeEventRetryScheduled:
		return agent.APIRetryNotification()
	case contracts.OpenCodeNativeEventCompactionStarted, contracts.OpenCodeNativeEventCompactionDelta:
		return agent.StatusNotification()
	case contracts.OpenCodeNativeEventCompactionEnded:
		return agent.CompactionBoundaryNotification()
	case contracts.OpenCodeNativeEventCompactionFailed:
		return agent.IncompleteCompactionBoundaryNotification()
	case contracts.OpenCodeNativeMessageTypeCompaction:
		switch frame.Status {
		case contracts.OpenCodeNativeCompactionStatusRunning:
			return agent.StatusNotification()
		case contracts.OpenCodeNativeCompactionStatusCompleted:
			return agent.CompactionBoundaryNotification()
		case contracts.OpenCodeNativeCompactionStatusFailed:
			return agent.IncompleteCompactionBoundaryNotification()
		}
	}
	return agent.NotificationClassification{}
}

// SupportsFork reports that OpenCode supports native conversation-history
// forking via POST /api/session/<id>/fork.
func (opencodeProvider) SupportsFork() bool { return true }

// ListStoredSessions reads OpenCode's own session store; see sessions.go.
func (opencodeProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return opencodeStoredSessions(ctx, q)
}
