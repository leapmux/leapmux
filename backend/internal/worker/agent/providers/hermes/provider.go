package hermes

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// hermesProvider is the wire-format plugin for Hermes.
type hermesProvider struct{ agent.ProviderDefaults }

// ResolveProviderData adds the part that a row of a stored message shows.
func (hermesProvider) ResolveProviderData(content agent.MessageContent) []byte {
	if len(content.Supplemental) == 0 {
		return content.Original
	}
	var original, supplement map[string]json.RawMessage
	if json.Unmarshal(content.Original, &original) != nil || original == nil || json.Unmarshal(content.Supplemental, &supplement) != nil {
		return content.Original
	}
	var index *int
	raw := supplement[contracts.HermesSupplementToolCallIndex]
	if json.Unmarshal(raw, &index) != nil || index == nil || *index < 0 {
		return content.Original
	}
	original[contracts.HermesSupplementToolCallIndex] = raw
	merged, err := json.Marshal(original)
	if err != nil {
		return content.Original
	}
	return merged
}

// Classify reads the notices that the agent persists.
func (hermesProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	var event struct {
		Type    string `json:"type"`
		Payload struct {
			Kind      string `json:"kind"`
			Text      string `json:"text"`
			Operation string `json:"operation"`
			Summary   *struct {
				Noop    bool `json:"noop"`
				Aborted bool `json:"aborted"`
				Refused bool `json:"refused_would_grow"`
				Blocked bool `json:"blocked_by_data_policy"`
			} `json:"summary"`
		} `json:"payload"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return agent.NotificationClassification{}
	}
	switch event.Type {
	case contracts.HermesEventStatusUpdate:
		switch {
		case event.Payload.Kind == contracts.HermesStatusKindCompacted:
			return agent.CompactionBoundaryNotification()
		case isRetryStatus(event.Payload.Kind, event.Payload.Text):
			return agent.APIRetryNotification()
		}
	case contracts.HermesEventWaitLine:
		if callAttempt.MatchString(event.Payload.Text) {
			return agent.APIRetryNotification()
		}
	case contracts.HermesEventSessionUpdated:
		if event.Payload.Operation != contracts.HermesSessionOperationCompress {
			break
		}
		if summary := event.Payload.Summary; summary != nil && (summary.Noop || summary.Aborted || summary.Refused || summary.Blocked) {
			return agent.IncompleteCompactionBoundaryNotification()
		}
		return agent.CompactionBoundaryNotification()
	}
	return agent.NotificationClassification{}
}

// retryCount matches the counter that Hermes puts into each notice of a retry,
// such as "(attempt 2/3)" and "(cycle 1/5)".
var retryCount = regexp.MustCompile(`\((?:attempt|cycle) \d+/\d+\)`)

// callAttempt matches the counter of a repeated model call. Hermes states a cycle
// on the wait line also, but a status update holds that notice already.
var callAttempt = regexp.MustCompile(`\(attempt \d+/\d+\)`)

// isRetryStatus reports whether a status text announces another attempt.
func isRetryStatus(kind, text string) bool {
	return kind == contracts.HermesStatusKindLifecycle && retryCount.MatchString(text)
}

// TurnEndToolUses reads the count that the Worker merged into the turn-end row.
func (hermesProvider) TurnEndToolUses(raw []byte) (int32, bool) {
	var event struct {
		Type     string `json:"type"`
		ToolUses *int32 `json:"num_tool_uses"`
	}
	if json.Unmarshal(raw, &event) != nil || event.Type != contracts.HermesEventMessageComplete || event.ToolUses == nil || *event.ToolUses < 0 {
		return 0, false
	}
	return *event.ToolUses, true
}

// ChildCapabilities permits a message and an interrupt for every child. Both
// work only while the child runs, and the agent refuses them after the end.
func (hermesProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: true}
}

// SupportsFork is true: Hermes copies a conversation without a running turn.
func (hermesProvider) SupportsFork() bool { return true }

// ListStoredSessions reads the sessions of the active profile.
func (hermesProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return storedSessions(ctx, q)
}
