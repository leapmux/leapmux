package grok

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Grok reports both request throttles and exhausted subscriptions as -32003.
// Only the latter identifies a weekly window. The API-key path flattens the
// failure into text, while the subscription path sends structured data.
func rateLimitMessage(data json.RawMessage) string {
	if message, ok := providerkit.RawString(data); ok {
		message = strings.TrimSpace(message)
		message = strings.TrimPrefix(message, contracts.GrokRateLimitAPIError+": ")
		message = strings.TrimPrefix(message, contracts.GrokRateLimitUsagePricingRequired+": ")
		if !strings.HasPrefix(message, "{") {
			return message
		}
		data = json.RawMessage(message)
	}
	var detail struct {
		Failure string `json:"failure"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &detail) != nil || detail.Failure != contracts.GrokRateLimitUsagePricingRequired {
		return ""
	}
	return strings.TrimSpace(detail.Message)
}

// A weekly reset cannot be more than one week away. Require a complete
// duration so that "1 day 2 hours" never becomes an early one-day retry.
var weeklyReset = regexp.MustCompile(`^(?:It resets|Resets) in ([0-9]+) (day|hour|minute|second)s?(?:\.|$)`)

func weeklyResetDelay(message string) time.Duration {
	parts := weeklyReset.FindStringSubmatch(message)
	if parts == nil {
		return 0
	}
	n, err := strconv.Atoi(parts[1])
	unit := map[string]time.Duration{
		"day":    24 * time.Hour,
		"hour":   time.Hour,
		"minute": time.Minute,
		"second": time.Second,
	}[parts[2]]
	if err != nil || n <= 0 || n > int(7*24*time.Hour/unit) {
		return 0
	}
	return time.Duration(n) * unit
}

func (a *Agent) reportUsageLimit(err error) {
	var rpc *providerkit.JSONRPCResponseError
	if a.IsDiscardingOutput() || !errors.As(err, &rpc) || strconv.Itoa(rpc.Code) != contracts.GrokRateLimitCode {
		return
	}
	resetText, weekly := strings.CutPrefix(rateLimitMessage(rpc.Data), "Weekly usage limit reached.")
	if !weekly {
		return
	}
	now := a.Clock().Now().UTC()
	window := map[string]any{
		contracts.RateLimitFieldRateLimitType: contracts.RateLimitTypeSevenDay,
		contracts.RateLimitFieldStatus:        contracts.RateLimitStatusExceeded,
	}
	label := "7-day rate limit"
	var resetsAt *time.Time
	if delay := weeklyResetDelay(strings.TrimSpace(resetText)); delay > 0 {
		reset := now.Add(delay)
		resetsAt = &reset
		label = "7-day rate limit (estimated reset)"
		window[contracts.RateLimitFieldResetsAt] = reset.Unix()
		window[contracts.RateLimitFieldLabel] = label
		a.Sink().ScheduleUsageLimitRetry(reset, rpc.Data)
	}
	providerkit.ReplaceRateLimits(a.Sink(), map[string]any{contracts.RateLimitTypeSevenDay: window})
	util := 1.0
	a.Sink().RecordUsageQuota("", []agent.UsageQuotaObservation{{
		BucketKey:          contracts.RateLimitTypeSevenDay,
		PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
		Label:              label,
		RateLimitType:      contracts.RateLimitTypeSevenDay,
		Utilization:        &util,
		Status:             leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED,
		ResetsAt:           resetsAt,
		SourceProvenance:   leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_REACTIVE_ERROR,
		WindowDurationSecs: int64((7 * 24 * time.Hour).Seconds()),
		ObservedAt:         now,
	}})
}

func (a *Agent) clearUsageLimit() {
	if a.IsDiscardingOutput() {
		return
	}
	a.Sink().CancelUsageLimitRetry(nil)
	providerkit.ReplaceRateLimits(a.Sink(), map[string]any{})
}
