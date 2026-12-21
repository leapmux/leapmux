package copilot

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

type copilotQuotaSnapshot struct {
	IsUnlimitedEntitlement           bool            `json:"isUnlimitedEntitlement"`
	RemainingPercentage              *float64        `json:"remainingPercentage"`
	EntitlementRequests              *float64        `json:"entitlementRequests"`
	UsedRequests                     *float64        `json:"usedRequests"`
	RemainingRequests                *float64        `json:"remainingRequests"`
	HasQuota                         *bool           `json:"hasQuota"`
	UsageAllowedWithExhaustedQuota   bool            `json:"usageAllowedWithExhaustedQuota"`
	OverageAllowedWithExhaustedQuota *bool           `json:"overageAllowedWithExhaustedQuota"`
	Overage                          *float64        `json:"overage"`
	ResetDate                        string          `json:"resetDate"`
	WindowDurationSeconds            *int64          `json:"windowDurationSeconds"`
	WindowSeconds                    *int64          `json:"windowSeconds"`
	QuotaType                        string          `json:"quotaType"`
	Kind                             string          `json:"kind"`
	Unit                             string          `json:"unit"`
	UsedNanoAiu                      *copilotNanoAiu `json:"usedNanoAiu"`
	TotalNanoAiu                     *copilotNanoAiu `json:"totalNanoAiu"`
	RemainingNanoAiu                 *copilotNanoAiu `json:"remainingNanoAiu"`
	LimitNanoAiu                     *copilotNanoAiu `json:"limitNanoAiu"`
	EntitlementNanoAiu               *copilotNanoAiu `json:"entitlementNanoAiu"`
	UsedCredits                      *float64        `json:"usedCredits"`
	RemainingCredits                 *float64        `json:"remainingCredits"`
	LimitCredits                     *float64        `json:"limitCredits"`
	EntitlementCredits               *float64        `json:"entitlementCredits"`
	TotalCredits                     *float64        `json:"totalCredits"`
}

func validCopilotQuotaCount(value *float64) bool {
	return value == nil || (!math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0)
}

func validCopilotNanoAiu(value *copilotNanoAiu) bool {
	return value == nil || value.value >= 0
}

func floatToSafeMicros(value float64) int64 {
	return providerkit.FloatToMicros(value)
}

func isAICreditsResource(resource string, snapshot copilotQuotaSnapshot) bool {
	if snapshot.UsedNanoAiu != nil || snapshot.TotalNanoAiu != nil ||
		snapshot.RemainingNanoAiu != nil || snapshot.LimitNanoAiu != nil ||
		snapshot.EntitlementNanoAiu != nil || snapshot.UsedCredits != nil ||
		snapshot.RemainingCredits != nil || snapshot.LimitCredits != nil ||
		snapshot.EntitlementCredits != nil || snapshot.TotalCredits != nil {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(snapshot.Unit), copilotCreditsUnitAIC) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(resource))
	return strings.Contains(lower, "credit") || lower == "aic" || strings.Contains(lower, "aiu")
}

func copilotQuotaLabel(resource string) string {
	switch strings.ToLower(strings.TrimSpace(resource)) {
	case "premium_interactions":
		return "Premium Requests"
	case "ai_credits", "aic":
		return "AI Credits"
	case "chat":
		return "Chat"
	case "completions":
		return "Completions"
	default:
		return resource
	}
}

func parseCopilotReset(resetDate string) (*time.Time, string) {
	trimmed := strings.TrimSpace(resetDate)
	if trimmed == "" {
		return nil, ""
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		utc := ts.UTC()
		return &utc, ""
	}
	if _, err := time.Parse("2006-01-02", trimmed); err == nil {
		return nil, trimmed
	}
	return nil, ""
}

// extractCopilotQuotaSnapshots normalizes the quota snapshot map carried by
// assistant.usage, session.quota_observation, session.quota.get, and
// session.quota.refresh payloads.
func extractCopilotQuotaSnapshots(data json.RawMessage) map[string]json.RawMessage {
	var envelope struct {
		QuotaSnapshots map[string]json.RawMessage `json:"quotaSnapshots"`
		Snapshots      map[string]json.RawMessage `json:"snapshots"`
		AICredits      json.RawMessage            `json:"aiCredits"`
		Snapshot       json.RawMessage            `json:"snapshot"`
		QuotaKey       string                     `json:"quotaKey"`
		Resource       string                     `json:"resource"`
		Bucket         string                     `json:"bucket"`
		QuotaType      string                     `json:"quotaType"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return nil
	}
	out := make(map[string]json.RawMessage)
	for k, v := range envelope.Snapshots {
		if k != "" && len(v) > 0 {
			out[k] = v
		}
	}
	for k, v := range envelope.QuotaSnapshots {
		if k != "" && len(v) > 0 {
			out[k] = v
		}
	}
	if trimmed := bytes.TrimSpace(envelope.AICredits); len(trimmed) > 0 && trimmed[0] == '{' {
		if _, exists := out["ai_credits"]; !exists {
			out["ai_credits"] = trimmed
		}
	}
	if len(out) == 0 {
		key := sessionstore.FirstNonBlank(envelope.QuotaKey, envelope.Resource, envelope.Bucket, envelope.QuotaType)
		if key != "" {
			if trimmed := bytes.TrimSpace(envelope.Snapshot); len(trimmed) > 0 && trimmed[0] == '{' {
				out[key] = trimmed
			} else {
				out[key] = data
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// copilotQuotaInfo converts one actual native resource without inventing absent counters.
func copilotQuotaInfo(resource string, raw json.RawMessage) map[string]interface{} {
	if resource == "" {
		return nil
	}
	var snapshot copilotQuotaSnapshot
	if json.Unmarshal(raw, &snapshot) != nil || !validCopilotQuotaCount(snapshot.Overage) {
		return nil
	}
	info := map[string]interface{}{
		contracts.RateLimitFieldRateLimitType: resource,
		contracts.RateLimitFieldStatus:        contracts.RateLimitStatusAllowed,
	}
	if snapshot.IsUnlimitedEntitlement {
		return info
	}
	remaining := snapshot.RemainingPercentage
	if remaining == nil || !validCopilotQuotaCount(remaining) || *remaining > 100 ||
		!validCopilotQuotaCount(snapshot.EntitlementRequests) || !validCopilotQuotaCount(snapshot.UsedRequests) {
		return nil
	}
	info[contracts.RateLimitFieldUtilization] = (100 - *remaining) / 100
	blocked := *remaining == 0 || (snapshot.HasQuota != nil && !*snapshot.HasQuota)
	switch {
	case blocked && !snapshot.UsageAllowedWithExhaustedQuota:
		info[contracts.RateLimitFieldStatus] = contracts.RateLimitStatusExceeded
	case blocked || *remaining <= 20:
		info[contracts.RateLimitFieldStatus] = contracts.RateLimitStatusAllowedWarning
	}
	if snapshot.Overage != nil {
		info[contracts.RateLimitFieldIsUsingOverage] = *snapshot.Overage > 0
	}
	if snapshot.OverageAllowedWithExhaustedQuota != nil && *snapshot.OverageAllowedWithExhaustedQuota {
		info[contracts.RateLimitFieldOverageStatus] = contracts.RateLimitStatusAllowed
	}
	if reset, err := time.Parse(time.RFC3339Nano, snapshot.ResetDate); err == nil {
		info[contracts.RateLimitFieldResetsAt] = reset.Unix()
		if snapshot.Overage != nil && *snapshot.Overage > 0 {
			info[contracts.RateLimitFieldOverageResetsAt] = reset.Unix()
		}
	}
	return info
}

// copilotUsageQuotaObservation converts one native quota snapshot into a
// durable UsageQuotaObservation, distinguishing AI Credits and entitlement
// request balances (CREDIT_BALANCE) from rolling quota windows (ROLLING_WINDOW).
func copilotUsageQuotaObservation(
	resource string,
	raw json.RawMessage,
	provenance leapmuxv1.UsageQuotaProvenance,
	observedAt time.Time,
) (agent.UsageQuotaObservation, bool) {
	resource = strings.TrimSpace(resource)
	if resource == "" {
		return agent.UsageQuotaObservation{}, false
	}
	var snapshot copilotQuotaSnapshot
	if json.Unmarshal(raw, &snapshot) != nil {
		return agent.UsageQuotaObservation{}, false
	}
	if !validCopilotQuotaCount(snapshot.Overage) ||
		!validCopilotQuotaCount(snapshot.EntitlementRequests) ||
		!validCopilotQuotaCount(snapshot.UsedRequests) ||
		!validCopilotQuotaCount(snapshot.RemainingRequests) ||
		!validCopilotQuotaCount(snapshot.UsedCredits) ||
		!validCopilotQuotaCount(snapshot.RemainingCredits) ||
		!validCopilotQuotaCount(snapshot.LimitCredits) ||
		!validCopilotQuotaCount(snapshot.EntitlementCredits) ||
		!validCopilotQuotaCount(snapshot.TotalCredits) ||
		!validCopilotNanoAiu(snapshot.UsedNanoAiu) ||
		!validCopilotNanoAiu(snapshot.TotalNanoAiu) ||
		!validCopilotNanoAiu(snapshot.RemainingNanoAiu) ||
		!validCopilotNanoAiu(snapshot.LimitNanoAiu) ||
		!validCopilotNanoAiu(snapshot.EntitlementNanoAiu) {
		return agent.UsageQuotaObservation{}, false
	}
	if snapshot.RemainingPercentage != nil && (!validCopilotQuotaCount(snapshot.RemainingPercentage) || *snapshot.RemainingPercentage > 100) {
		return agent.UsageQuotaObservation{}, false
	}

	isAICredits := isAICreditsResource(resource, snapshot)
	hasEntitlementRequests := snapshot.EntitlementRequests != nil && *snapshot.EntitlementRequests > 0

	primitive := leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW
	if isAICredits || hasEntitlementRequests {
		primitive = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
	}

	obs := agent.UsageQuotaObservation{
		BucketKey:        resource,
		PrimitiveKind:    primitive,
		Label:            copilotQuotaLabel(resource),
		RateLimitType:    resource,
		Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
		SourceProvenance: provenance,
		ObservedAt:       observedAt,
	}
	if snapshot.WindowDurationSeconds != nil && *snapshot.WindowDurationSeconds > 0 {
		obs.WindowDurationSecs = *snapshot.WindowDurationSeconds
	} else if snapshot.WindowSeconds != nil && *snapshot.WindowSeconds > 0 {
		obs.WindowDurationSecs = *snapshot.WindowSeconds
	}
	obs.ResetsAt, obs.ResetsOn = parseCopilotReset(snapshot.ResetDate)
	if snapshot.Overage != nil && *snapshot.Overage > 0 {
		obs.IsUsingOverage = true
	}

	if snapshot.IsUnlimitedEntitlement {
		obs.IsUnlimited = true
		return obs, true
	}

	var hasFiniteSignal bool
	if isAICredits {
		obs.AmountCurrency = copilotCreditsUnitAIC
		var limitNano, usedNano int64
		var hasLimitNano, hasUsedNano bool
		if snapshot.LimitNanoAiu != nil {
			limitNano, hasLimitNano = snapshot.LimitNanoAiu.value, true
		} else if snapshot.EntitlementNanoAiu != nil {
			limitNano, hasLimitNano = snapshot.EntitlementNanoAiu.value, true
		}
		if snapshot.UsedNanoAiu != nil {
			usedNano, hasUsedNano = snapshot.UsedNanoAiu.value, true
		} else if snapshot.TotalNanoAiu != nil {
			usedNano, hasUsedNano = snapshot.TotalNanoAiu.value, true
		} else if hasLimitNano && snapshot.RemainingNanoAiu != nil {
			usedNano, hasUsedNano = max(0, limitNano-snapshot.RemainingNanoAiu.value), true
		}
		if hasLimitNano || hasUsedNano {
			obs.AmountLimitMicros = limitNano / 1000
			obs.AmountUsedMicros = usedNano / 1000
			hasFiniteSignal = true
		} else if snapshot.LimitCredits != nil || snapshot.EntitlementCredits != nil || snapshot.TotalCredits != nil || snapshot.UsedCredits != nil || snapshot.RemainingCredits != nil {
			var limitVal float64
			if snapshot.LimitCredits != nil {
				limitVal = *snapshot.LimitCredits
			} else if snapshot.EntitlementCredits != nil {
				limitVal = *snapshot.EntitlementCredits
			} else if snapshot.TotalCredits != nil {
				limitVal = *snapshot.TotalCredits
			}
			var usedVal float64
			if snapshot.UsedCredits != nil {
				usedVal = *snapshot.UsedCredits
			} else if limitVal > 0 && snapshot.RemainingCredits != nil {
				usedVal = max(0, limitVal-*snapshot.RemainingCredits)
			}
			obs.AmountLimitMicros = floatToSafeMicros(limitVal)
			obs.AmountUsedMicros = floatToSafeMicros(usedVal)
			hasFiniteSignal = true
		} else if hasEntitlementRequests {
			obs.AmountLimitMicros = floatToSafeMicros(*snapshot.EntitlementRequests)
			if snapshot.UsedRequests != nil {
				obs.AmountUsedMicros = floatToSafeMicros(*snapshot.UsedRequests)
			} else if snapshot.RemainingRequests != nil {
				obs.AmountUsedMicros = floatToSafeMicros(max(0, *snapshot.EntitlementRequests-*snapshot.RemainingRequests))
			}
			hasFiniteSignal = true
		}
	} else if hasEntitlementRequests {
		obs.AmountCurrency = "requests"
		obs.AmountLimitMicros = floatToSafeMicros(*snapshot.EntitlementRequests)
		if snapshot.UsedRequests != nil {
			obs.AmountUsedMicros = floatToSafeMicros(*snapshot.UsedRequests)
		} else if snapshot.RemainingRequests != nil {
			obs.AmountUsedMicros = floatToSafeMicros(max(0, *snapshot.EntitlementRequests-*snapshot.RemainingRequests))
		}
		hasFiniteSignal = true
	}

	if snapshot.RemainingPercentage != nil {
		util := (100 - *snapshot.RemainingPercentage) / 100
		obs.Utilization = &util
		hasFiniteSignal = true
	} else if obs.AmountLimitMicros > 0 {
		util := min(1.0, float64(obs.AmountUsedMicros)/float64(obs.AmountLimitMicros))
		obs.Utilization = &util
	}

	if !hasFiniteSignal {
		return agent.UsageQuotaObservation{}, false
	}

	exhausted := (snapshot.RemainingPercentage != nil && *snapshot.RemainingPercentage == 0) ||
		(snapshot.HasQuota != nil && !*snapshot.HasQuota) ||
		(snapshot.RemainingPercentage == nil && obs.AmountLimitMicros > 0 && obs.AmountUsedMicros >= obs.AmountLimitMicros)
	warning := exhausted ||
		(snapshot.RemainingPercentage != nil && *snapshot.RemainingPercentage <= 20) ||
		(obs.Utilization != nil && *obs.Utilization >= 0.80)

	switch {
	case exhausted && !snapshot.UsageAllowedWithExhaustedQuota:
		obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	case warning:
		obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	default:
		obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	}

	return obs, true
}

func parseCopilotQuotaObservations(
	data json.RawMessage,
	provenance leapmuxv1.UsageQuotaProvenance,
	observedAt time.Time,
) []agent.UsageQuotaObservation {
	snapshots := extractCopilotQuotaSnapshots(data)
	if len(snapshots) == 0 {
		return nil
	}
	observations := make([]agent.UsageQuotaObservation, 0, len(snapshots))
	for resource, raw := range snapshots {
		if obs, ok := copilotUsageQuotaObservation(resource, raw, provenance, observedAt); ok {
			observations = append(observations, obs)
		}
	}
	if len(observations) == 0 {
		return nil
	}
	slices.SortFunc(observations, func(a, b agent.UsageQuotaObservation) int {
		return cmp.Compare(a.BucketKey, b.BucketKey)
	})
	return observations
}

// reportNativeQuota publishes the native account snapshot to the transcript that
// owns its event and records durable passive quota observations for the usage store.
func (a *Agent) reportNativeQuota(sink agent.ProviderServices, data json.RawMessage) {
	snapshots := extractCopilotQuotaSnapshots(data)
	if len(snapshots) == 0 {
		return
	}
	values := map[string]interface{}{}
	for resource, raw := range snapshots {
		if info := copilotQuotaInfo(resource, raw); info != nil {
			values[resource] = info
		}
	}
	if len(values) > 0 {
		sink.BroadcastSessionInfo(map[string]interface{}{
			contracts.SessionInfoKeyRateLimits: map[string]interface{}{
				contracts.RateLimitUpdateFieldMode:   contracts.RateLimitUpdateModeMerge,
				contracts.RateLimitUpdateFieldValues: values,
			},
		})
	}
	if observations := parseCopilotQuotaObservations(data, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, time.Time{}); len(observations) > 0 {
		for i := range observations {
			observations[i].CompleteSnapshot = true
		}
		sink.RecordUsageQuota(a.currentAccountIdentityKey(), observations)
	}
}
