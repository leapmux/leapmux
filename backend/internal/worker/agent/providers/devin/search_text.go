package devin

import (
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText delegates standard ACP frames to acp.ExtractSearchText and
// handles Devin-specific retry, compaction, and agent notification frames.
func (devinProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if parts := acp.ExtractSearchText(message); len(parts) > 0 {
		return parts
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	params, ok := providerkit.RawObject(frame["params"])
	if !ok {
		return nil
	}
	switch providerkit.ObjectString(frame, "method") {
	case contracts.DevinMethodConnectionRetry:
		var b strings.Builder
		b.WriteString("API retry")
		if attempt, ok := providerkit.RawWholeNumber(params["attempt"]); ok && attempt >= 0 {
			fmt.Fprintf(&b, " %d", attempt)
			if maxAttempts, ok := providerkit.RawWholeNumber(params["maxAttempts"]); ok && maxAttempts >= 0 {
				fmt.Fprintf(&b, "/%d", maxAttempts)
			}
		}
		return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: b.String()}}
	case contracts.DevinMethodCompaction:
		switch providerkit.ObjectString(params, "status") {
		case contracts.DevinCompactionStatusCompleted:
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: "Context compacted"}}
		case contracts.DevinCompactionStatusFailed:
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: "Compaction failed"}}
		}
	case contracts.DevinMethodAgentNotification:
		if msg := joinDevinNotificationText(
			providerkit.ObjectString(params, "title"),
			providerkit.ObjectString(params, "body"),
		); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
		}
	}
	return nil
}

func joinDevinNotificationText(title, body string) string {
	var parts []string
	if t := agent.TrimJavaScriptSpace(title); t != "" {
		parts = append(parts, t)
	}
	if b := agent.TrimJavaScriptSpace(body); b != "" {
		parts = append(parts, b)
	}
	return strings.Join(parts, ": ")
}
