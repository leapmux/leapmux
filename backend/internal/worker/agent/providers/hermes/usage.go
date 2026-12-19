package hermes

import (
	"encoding/json"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// contextReading is the last published context use. Agent.mu guards it.
type contextReading struct {
	used int64
	max  int64
}

// quotaWindow is one request or token window that the model service reported in
// its response headers.
type quotaWindow struct {
	Limit        float64  `json:"limit"`
	Remaining    *float64 `json:"remaining"`
	ResetSeconds float64  `json:"reset_seconds"`
	CapturedAt   float64  `json:"captured_at"`
}

// planGauge is the use of a subscription plan.
type planGauge struct {
	ID string `json:"id"`
	// UsedBasisPoints is the used share, where 10000 is the whole plan.
	UsedBasisPoints *float64 `json:"used_bp"`
	Label           string   `json:"label"`
	ResetsAtMillis  *float64 `json:"resets_at_ms"`
}

// quotaWindows gives the windows of the header names that Hermes reads
// (agent/rate_limit_tracker.py).
var quotaWindows = []struct{ key, label string }{
	{"requests_min", "Requests per minute"},
	{"requests_hour", "Requests per hour"},
	{"tokens_min", "Tokens per minute"},
	{"tokens_hour", "Tokens per hour"},
}

func (a *Agent) applyUsage(payload json.RawMessage) {
	var report struct {
		Usage     *usageCounts               `json:"usage"`
		RateLimit map[string]json.RawMessage `json:"rate_limit"`
		PlanGauge *planGauge                 `json:"plan_gauge"`
	}
	if json.Unmarshal(payload, &report) != nil {
		return
	}
	if report.Usage != nil {
		a.publishContext(*report.Usage)
	}
	if windows, recovered := rateLimits(report.RateLimit, report.PlanGauge); len(windows) > 0 {
		if recovered && !a.discard.Load() {
			// The error surface identifies the blocked window only by its reset.
			// A different request or token counter cannot prove recovery.
			resets := make(map[int64]bool)
			for _, raw := range windows {
				if values, ok := raw.(map[string]any); ok {
					if reset, ok := values[contracts.RateLimitFieldResetsAt].(int64); ok {
						resets[reset] = true
					}
				}
			}
			a.sink.CancelUsageLimitRetry(func(source []byte, _ time.Time) bool {
				var end turnCompletion
				return json.Unmarshal(source, &end) == nil && end.ErrorSurface != nil && end.ErrorSurface.ResetsAt != nil && resets[int64(*end.ErrorSurface.ResetsAt)]
			})
		}
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyRateLimits: map[string]any{
			contracts.RateLimitUpdateFieldMode:   contracts.RateLimitUpdateModeReplace,
			contracts.RateLimitUpdateFieldValues: windows,
		}})
	}
}

// publishContext publishes the size of the context. Hermes states no token
// kinds for the current context: its other counters are totals of the session.
func (a *Agent) publishContext(usage usageCounts) {
	if usage.ContextUsed == nil || *usage.ContextUsed < 0 {
		return
	}
	a.mu.Lock()
	next := contextReading{used: *usage.ContextUsed, max: a.usage.max}
	if usage.ContextMax != nil && *usage.ContextMax > 0 {
		next.max = *usage.ContextMax
	}
	unchanged, shrank := next == a.usage, next.used < a.usage.used
	a.usage = next
	a.mu.Unlock()
	if shrank {
		a.work.Run(compactionReadWork, a.findCompaction)
	}
	if unchanged {
		return
	}
	values := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{})
	values[contracts.ContextUsageFieldContextTokens] = next.used
	if next.max > 0 {
		values[contracts.ContextUsageFieldContextWindow] = next.max
	}
	a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: values})
}

// rateLimits reports the usable windows and whether every reported window
// confirms recovery. An incomplete reading cannot cancel a pending retry.
func rateLimits(windows map[string]json.RawMessage, plan *planGauge) (map[string]any, bool) {
	recovered := true
	values := map[string]any{}
	for _, known := range quotaWindows {
		raw, reported := windows[known.key]
		if !reported {
			continue
		}
		var window quotaWindow
		if json.Unmarshal(raw, &window) != nil || window.Limit <= 0 || window.Remaining == nil || *window.Remaining < 0 {
			recovered = false
			continue
		}
		recovered = recovered && *window.Remaining > 0
		used := max(0, window.Limit-*window.Remaining) / window.Limit
		info := rateLimit(known.key, known.label, used)
		// Hermes reads a plain number of seconds, so a reset such as `20s` arrives as
		// 0. That is no reset time.
		if window.ResetSeconds > 0 && window.CapturedAt > 0 {
			info[contracts.RateLimitFieldResetsAt] = int64(window.CapturedAt + window.ResetSeconds)
		}
		values[known.key] = info
	}
	if plan != nil {
		if plan.ID == "" || plan.UsedBasisPoints == nil || *plan.UsedBasisPoints < 0 {
			return values, false
		}
		recovered = recovered && *plan.UsedBasisPoints < 10000
		key := "plan:" + plan.ID
		info := rateLimit(key, plan.Label, *plan.UsedBasisPoints/10000)
		if plan.ResetsAtMillis != nil && *plan.ResetsAtMillis > 0 {
			info[contracts.RateLimitFieldResetsAt] = time.UnixMilli(int64(*plan.ResetsAtMillis)).Unix()
		}
		values[key] = info
	}
	return values, len(values) > 0 && recovered
}

func rateLimit(kind, label string, used float64) map[string]any {
	return map[string]any{
		contracts.RateLimitFieldRateLimitType: kind,
		contracts.RateLimitFieldLabel:         label,
		contracts.RateLimitFieldUtilization:   used,
		contracts.RateLimitFieldStatus:        providerkit.RateLimitStatusForUtilization(used),
	}
}
