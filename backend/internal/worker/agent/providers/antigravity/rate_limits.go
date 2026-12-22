package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type antigravityQuotaSummary struct {
	Groups  []antigravityQuotaGroup  `json:"groups"`
	Buckets []antigravityQuotaBucket `json:"buckets"`
}

type antigravityQuotaGroup struct {
	DisplayName string                   `json:"displayName"`
	Buckets     []antigravityQuotaBucket `json:"buckets"`
}

// antigravityFlexibleFloat decodes a JSON number or numeric string.
type antigravityFlexibleFloat struct {
	Value float64
}

func (f *antigravityFlexibleFloat) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		parsed, parseErr := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if parseErr != nil {
			return parseErr
		}
		if math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return &json.UnmarshalTypeError{Value: text}
		}
		f.Value = parsed
		return nil
	}
	return json.Unmarshal(trimmed, &f.Value)
}

// antigravityFlexibleInt32 decodes a JSON integer or numeric string.
type antigravityFlexibleInt32 int32

func (v *antigravityFlexibleInt32) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*v = 0
		return nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		parsed, parseErr := strconv.ParseInt(strings.TrimSpace(text), 10, 32)
		if parseErr != nil {
			return parseErr
		}
		*v = antigravityFlexibleInt32(parsed)
		return nil
	}
	var number int32
	if err := json.Unmarshal(trimmed, &number); err != nil {
		return err
	}
	*v = antigravityFlexibleInt32(number)
	return nil
}

type antigravityQuotaBucket struct {
	ID                string                    `json:"bucketId"`
	DisplayName       string                    `json:"displayName"`
	Window            string                    `json:"window"`
	RemainingFraction *float64                  `json:"remainingFraction"`
	RemainingAmount   *antigravityFlexibleFloat `json:"remainingAmount"`
	TotalAmount       *antigravityFlexibleFloat `json:"totalAmount"`
	LimitAmount       *antigravityFlexibleFloat `json:"limitAmount"`
	UsedAmount        *antigravityFlexibleFloat `json:"usedAmount"`
	Unit              string                    `json:"unit"`
	Currency          string                    `json:"currency"`
	BankedResets      antigravityFlexibleInt32  `json:"bankedResets"`
	Disabled          bool                      `json:"disabled"`
	ResetTime         string                    `json:"resetTime"`
}

func (summary antigravityQuotaSummary) rateLimitValues() map[string]any {
	values := make(map[string]any)
	addBucket := func(group string, bucket antigravityQuotaBucket) {
		if bucket.ID == "" || bucket.Disabled || bucket.RemainingFraction == nil {
			return
		}
		if _, published := values[bucket.ID]; published {
			return
		}
		remaining := max(0, min(1, *bucket.RemainingFraction))
		status := contracts.RateLimitStatusAllowed
		if remaining == 0 {
			status = contracts.RateLimitStatusExceeded
		}
		value := map[string]any{
			contracts.RateLimitFieldLabel:       bucket.label(group),
			contracts.RateLimitFieldUtilization: 1 - remaining,
			contracts.RateLimitFieldStatus:      status,
		}
		if reset, err := time.Parse(time.RFC3339, bucket.ResetTime); err == nil {
			value[contracts.RateLimitFieldResetsAt] = reset.Unix()
		}
		values[bucket.ID] = value
	}
	// The grouped representation supplies the pool label when both lists contain a bucket.
	for _, group := range summary.Groups {
		for _, bucket := range group.Buckets {
			addBucket(strings.TrimSpace(group.DisplayName), bucket)
		}
	}
	for _, bucket := range summary.Buckets {
		addBucket("", bucket)
	}
	return values
}

func (bucket antigravityQuotaBucket) label(group string) string {
	window := strings.TrimSpace(bucket.DisplayName)
	switch bucket.Window {
	case "weekly":
		window = "Weekly"
	case "5h":
		window = "5-hour"
	}
	if window == "" {
		window = bucket.Window
	}
	if group != "" {
		if window == "" || window == group {
			return group
		}
		return group + " · " + window
	}
	if window == "" {
		return "Quota"
	}
	return window
}

func (summary antigravityQuotaSummary) quotaObservations(observedAt time.Time, provenance leapmuxv1.UsageQuotaProvenance) []agent.UsageQuotaObservation {
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	seen := make(map[string]struct{})
	var observations []agent.UsageQuotaObservation
	addBucket := func(group string, bucket antigravityQuotaBucket) {
		if bucket.ID == "" || bucket.Disabled {
			return
		}
		if _, dup := seen[bucket.ID]; dup {
			return
		}
		var resetsAt *time.Time
		if bucket.ResetTime != "" {
			if reset, err := time.Parse(time.RFC3339Nano, bucket.ResetTime); err == nil {
				resetUTC := reset.UTC()
				resetsAt = &resetUTC
			}
		}
		banked := max(int32(0), int32(bucket.BankedResets))
		if bucket.RemainingFraction != nil {
			seen[bucket.ID] = struct{}{}
			remaining := max(0, min(1, *bucket.RemainingFraction))
			utilization := 1 - remaining
			status := providerkit.UsageQuotaStatusForUtilization(utilization)
			rateLimitType, windowDurationSecs := antigravityWindowSpec(bucket.Window)
			observations = append(observations, agent.UsageQuotaObservation{
				BucketKey:          bucket.ID,
				PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
				Label:              bucket.label(group),
				RateLimitType:      rateLimitType,
				Utilization:        &utilization,
				Status:             status,
				ResetsAt:           resetsAt,
				SourceProvenance:   provenance,
				WindowDurationSecs: windowDurationSecs,
				BankedResets:       banked,
				ObservedAt:         observedAt,
			})
			return
		}
		if bucket.RemainingAmount != nil {
			seen[bucket.ID] = struct{}{}
			remainingMicros := providerkit.FloatToMicros(bucket.RemainingAmount.Value)
			var limitMicros, usedMicros int64
			total := bucket.TotalAmount
			if total == nil {
				total = bucket.LimitAmount
			}
			if total != nil {
				limitMicros = providerkit.FloatToMicros(total.Value)
				if bucket.UsedAmount != nil {
					usedMicros = providerkit.FloatToMicros(bucket.UsedAmount.Value)
				} else {
					usedMicros = max(0, limitMicros-remainingMicros)
				}
			} else if bucket.UsedAmount != nil {
				usedMicros = providerkit.FloatToMicros(bucket.UsedAmount.Value)
				limitMicros = usedMicros + remainingMicros
			}
			currency := strings.TrimSpace(bucket.Currency)
			if currency == "" {
				currency = strings.TrimSpace(bucket.Unit)
			}
			if currency == "" {
				currency = "AIC"
			}
			status := leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
			if remainingMicros == 0 {
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
			}
			remCopy := remainingMicros
			observations = append(observations, agent.UsageQuotaObservation{
				BucketKey:             bucket.ID,
				PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
				Label:                 bucket.label(group),
				AmountUsedMicros:      usedMicros,
				AmountLimitMicros:     limitMicros,
				AmountRemainingMicros: &remCopy,
				AmountCurrency:        currency,
				Status:                status,
				ResetsAt:              resetsAt,
				SourceProvenance:      provenance,
				BankedResets:          banked,
				ObservedAt:            observedAt,
			})
		}
	}
	for _, group := range summary.Groups {
		for _, bucket := range group.Buckets {
			addBucket(strings.TrimSpace(group.DisplayName), bucket)
		}
	}
	for _, bucket := range summary.Buckets {
		addBucket("", bucket)
	}
	return observations
}

func antigravityWindowSpec(window string) (rateLimitType string, durationSecs int64) {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "5h":
		return "five_hour", 5 * 3600
	case "weekly":
		return "seven_day", 7 * 24 * 3600
	default:
		return strings.TrimSpace(window), 0
	}
}

func (a *Agent) quotaRefreshWithinCooldown() bool {
	a.Mu.Lock()
	last := a.lastQuotaRefreshAt
	a.Mu.Unlock()
	if last.IsZero() {
		return false
	}
	return a.clock.Now().UTC().Sub(last) < antigravityQuotaRefreshCooldown
}

func (a *Agent) schedulePostTurnQuotaRefresh() {
	if a.quotaRefreshWithinCooldown() {
		return
	}
	a.accountRefreshWork.Run("quota", func() {
		if a.quotaRefreshWithinCooldown() {
			return
		}
		a.refreshAccountQuota()
	})
}

func (a *Agent) refreshAccountQuota() {
	ctx, generation, current := a.accountRefreshContext()
	if !current {
		return
	}
	summary, err := a.rpc.quotaSummary(ctx)
	if err != nil {
		slog.Debug("antigravity refresh account quota", "agent_id", a.AgentID(), "error", err)
		return
	}
	now := a.clock.Now().UTC()
	values := summary.rateLimitValues()
	observations := summary.quotaObservations(now, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM)
	a.Mu.Lock()
	current = a.accountRefreshCurrentLocked(ctx, generation)
	if current {
		a.lastQuotaRefreshAt = now
	}
	accountIdentityKey := a.accountIdentityKey
	a.Mu.Unlock()
	if !current {
		return
	}
	if len(observations) > 0 && accountIdentityKey == "" {
		if info, ok, infoErr := a.fetchAccountInfo(ctx); infoErr == nil && ok {
			accountIdentityKey = info.IdentityKey
			infoCopy := info
			a.Mu.Lock()
			if a.accountRefreshCurrentLocked(ctx, generation) {
				a.accountIdentityKey = info.IdentityKey
				a.usageAccount = &infoCopy
			} else {
				current = false
			}
			a.Mu.Unlock()
			if !current {
				return
			}
			if a.sink != nil {
				a.sink.RecordUsageAccount(info)
			}
		}
	}
	providerkit.ReplaceRateLimits(a.sink, values)
	if len(observations) > 0 {
		for i := range observations {
			observations[i].CompleteSnapshot = true
		}
		a.sink.RecordUsageQuota(accountIdentityKey, observations)
	}
}

func (a *Agent) accountRefreshContext() (context.Context, uint64, bool) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	ctx, generation := a.streamCtx, a.generation
	return ctx, generation, a.accountRefreshCurrentLocked(ctx, generation)
}

func (a *Agent) accountRefreshCurrentLocked(ctx context.Context, generation uint64) bool {
	return generation == a.generation && a.cascadeCurrentLocked(a.root) && ctx.Err() == nil && !a.IsDiscardingOutput()
}
