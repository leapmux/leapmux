package devin

import (
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText delegates standard ACP frames to acp.ExtractSearchText and
// handles Devin-specific error notification frames.
func (devinProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if parts := acp.ExtractSearchText(message); len(parts) > 0 {
		return parts
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	if providerkit.ObjectString(frame, "method") == contracts.DevinMethodAgentNotification {
		if params, ok := providerkit.RawObject(frame["params"]); ok {
			if msg := providerkit.JoinSearchLines(
				providerkit.ObjectString(params, "message"),
				providerkit.ObjectString(params, "error"),
			); msg != "" {
				return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
			}
		}
	}
	return nil
}
