package grok

import (
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText delegates standard ACP frames to acp.ExtractSearchText and
// handles Grok Build session notifications.
func (grokProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if parts := acp.ExtractSearchText(message); len(parts) > 0 {
		return parts
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	if providerkit.ObjectString(frame, "method") == contracts.GrokMethodSessionNotification {
		params, ok := providerkit.RawObject(frame["params"])
		if !ok {
			return nil
		}
		update, ok := providerkit.RawObject(params["update"])
		if !ok {
			return nil
		}
		switch providerkit.ObjectString(update, "sessionUpdate") {
		case contracts.GrokNotificationRetryState, contracts.GrokNotificationAutoCompactFailed:
			if msg := providerkit.JoinSearchLines(
				providerkit.ObjectString(update, "message"),
				providerkit.ObjectString(update, "error"),
			); msg != "" {
				return []agent.SearchPart{{Field: agent.SearchFieldError, Text: msg}}
			}
		}
	}
	return nil
}
