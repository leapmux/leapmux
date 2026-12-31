package grok

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const grokRetryRateLimitPrefix = contracts.GrokRateLimitAPIError + ": " + contracts.GrokRateLimitUsagePricingRequired + ": "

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
	if providerkit.ObjectString(frame, "method") != contracts.GrokMethodSessionNotification {
		return nil
	}
	params, ok := providerkit.RawObject(frame["params"])
	if !ok {
		return nil
	}
	update, ok := providerkit.RawObject(params["update"])
	if !ok {
		return nil
	}
	switch providerkit.ObjectString(update, "sessionUpdate") {
	case contracts.GrokNotificationRetryState:
		if providerkit.ObjectString(update, "type") != "retrying" {
			return nil
		}
		return []agent.SearchPart{{
			Field: agent.SearchFieldNotification,
			Text:  formatGrokRetryNotification(update),
		}}
	case contracts.GrokNotificationAutoCompactCompleted:
		return []agent.SearchPart{{
			Field: agent.SearchFieldNotification,
			Text:  formatGrokCompactedNotification(update),
		}}
	case contracts.GrokNotificationAutoCompactFailed:
		text := "Compaction failed"
		if errText := agent.TrimJavaScriptSpace(providerkit.ObjectString(update, "error")); errText != "" {
			text = fmt.Sprintf("Compaction failed (%s)", errText)
		}
		return []agent.SearchPart{{
			Field: agent.SearchFieldNotification,
			Text:  text,
		}}
	case contracts.GrokNotificationAutoCompactCancelled:
		return []agent.SearchPart{{
			Field: agent.SearchFieldNotification,
			Text:  "Context compaction aborted",
		}}
	}
	return nil
}

func formatGrokRetryNotification(update map[string]json.RawMessage) string {
	var b strings.Builder
	b.WriteString("API retry")
	if attempt, ok := nonNegativeWholeNumber(update["attempt"]); ok {
		fmt.Fprintf(&b, " %d", attempt)
		if maxAttempts, ok := nonNegativeWholeNumber(update["max_retries"]); ok {
			fmt.Fprintf(&b, "/%d", maxAttempts)
		}
	}
	reason := providerkit.ObjectString(update, "reason")
	if strings.HasPrefix(reason, grokRetryRateLimitPrefix) {
		reason = "Rate limited"
	}
	if detail := agent.TrimJavaScriptSpace(reason); detail != "" {
		fmt.Fprintf(&b, " (%s)", detail)
	}
	return b.String()
}

func formatGrokCompactedNotification(update map[string]json.RawMessage) string {
	pre, hasPre := nonNegativeWholeNumber(update["tokens_before"])
	post, hasPost := nonNegativeWholeNumber(update["tokens_after"])
	switch {
	case hasPre && hasPost:
		return fmt.Sprintf("Context compacted (%s → %s)", formatGrokTokenCount(pre), formatGrokTokenCount(post))
	case hasPre:
		return fmt.Sprintf("Context compacted (%s)", formatGrokTokenCount(pre))
	case hasPost:
		return fmt.Sprintf("Context compacted (→ %s)", formatGrokTokenCount(post))
	default:
		return "Context compacted"
	}
}

func formatGrokTokenCount(n int64) string {
	if n >= 999950 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	}
	return strconv.FormatInt(n, 10)
}

func nonNegativeWholeNumber(raw json.RawMessage) (int64, bool) {
	v, ok := providerkit.RawWholeNumber(raw)
	if !ok || v < 0 {
		return 0, false
	}
	return v, true
}
