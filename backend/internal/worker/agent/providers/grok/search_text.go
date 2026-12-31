package grok

import (
	"encoding/json"
	"fmt"
	"math"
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
	case contracts.GrokNotificationAutoCompactFailed:
		text := "Compaction failed"
		if errText := agent.TrimJavaScriptSpace(providerkit.ObjectString(update, "error")); errText != "" {
			text = fmt.Sprintf("Compaction failed (%s)", errText)
		}
		return []agent.SearchPart{{
			Field: agent.SearchFieldNotification,
			Text:  text,
		}}
	}
	return nil
}

func formatGrokRetryNotification(update map[string]json.RawMessage) string {
	var b strings.Builder
	b.WriteString("API retry")
	if attempt, ok := safeNonNegativeInt(update["attempt"]); ok {
		fmt.Fprintf(&b, " %d", attempt)
		if maxAttempts, ok := safeNonNegativeInt(update["max_retries"]); ok {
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

func safeNonNegativeInt(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var n *float64
	if json.Unmarshal(raw, &n) != nil || n == nil {
		return 0, false
	}
	const maxSafeInteger = 1<<53 - 1
	v := *n
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > maxSafeInteger || math.Trunc(v) != v {
		return 0, false
	}
	return int64(v), true
}
