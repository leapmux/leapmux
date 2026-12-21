package codex

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// codexRateLimitSlotState caches the latest normalized chat windows and
// account-block status for one Codex rate-limit slot (for example, "primary"
// or "codex_spark") so updates for one limitId never clobber another.
type codexRateLimitSlotState struct {
	windows      map[string]map[string]any
	accountBlock map[string]any
	usingOverage bool
}

type codexRateLimitCredits struct {
	HasCredits bool            `json:"hasCredits"`
	Unlimited  bool            `json:"unlimited"`
	Balance    json.RawMessage `json:"balance"`
}

type codexRateLimitSnapshot struct {
	LimitID              string                 `json:"limitId"`
	LimitName            string                 `json:"limitName"`
	PlanType             string                 `json:"planType"`
	Primary              *codexRateLimitTier    `json:"primary"`
	Secondary            *codexRateLimitTier    `json:"secondary"`
	Credits              *codexRateLimitCredits `json:"credits"`
	BankedResets         *int32                 `json:"bankedResets"`
	BankedResetsSnake    *int32                 `json:"banked_resets"`
	RateLimitReachedType *string                `json:"rateLimitReachedType"`
}

type codexRateLimitsEnvelope struct {
	RateLimits          *codexRateLimitSnapshot            `json:"rateLimits"`
	RateLimitsByLimitID map[string]*codexRateLimitSnapshot `json:"rateLimitsByLimitId"`
	Account             json.RawMessage                    `json:"account"`
	PlanType            string                             `json:"planType"`
	// Flat fallback fields for account/usage/read payloads that omit a nested rateLimits wrapper.
	LimitID      string                 `json:"limitId"`
	LimitName    string                 `json:"limitName"`
	Primary      *codexRateLimitTier    `json:"primary"`
	Secondary    *codexRateLimitTier    `json:"secondary"`
	Credits      *codexRateLimitCredits `json:"credits"`
	BankedResets *int32                 `json:"bankedResets"`
}

// handleRateLimitsUpdated publishes merged per-limitId account state to live
// session surfaces, records durable quota observations, and schedules or
// cancels the usage-limit retry. Account snapshots never become transcript rows.
func (a *Agent) handleRateLimitsUpdated(content []byte, params json.RawMessage) {
	snaps, env, err := decodeCodexRateLimitsEnvelope(params)
	if err != nil {
		slog.Warn("codex rate limit unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	if len(snaps) == 0 {
		if info, ok := parseCodexAccountInfo(env.Account); ok {
			a.recordAccountInfo(info)
		}
		a.Mu.Lock()
		a.rateLimitsByLimitID = make(map[string]codexRateLimitSlotState)
		merged := buildMergedCodexRateLimitsLocked(a.rateLimitsByLimitID)
		a.Mu.Unlock()
		if a.sink != nil {
			providerkit.ReplaceRateLimits(a.sink, merged)
		}
		return
	}

	if info, ok := parseCodexAccountInfo(env.Account); ok {
		a.recordAccountInfo(info)
	}

	now := a.Clock().Now().UTC()
	merged, observations, summaries := a.mergeAndSummarizeCodexRateLimits(
		snaps,
		leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
		now,
	)

	if a.sink == nil {
		return
	}
	providerkit.ReplaceRateLimits(a.sink, merged)
	if len(observations) > 0 {
		for i := range observations {
			observations[i].CompleteSnapshot = true
		}
		a.sink.RecordUsageQuota(a.currentAccountIdentityKey(), observations)
	}

	// Process untimed billing blocks first so a timed reset on another limitId
	// never suppresses cancelling an untimed block, and a global untimed block
	// supersedes any timed retry.
	globalUntimedBlock := false
	for _, entry := range summaries {
		untimedBlock := entry.reachedType != "" && entry.reachedType != codexRateLimitReachedTimeWindow
		if !untimedBlock {
			continue
		}
		if entry.limitID == "" {
			a.sink.CancelUsageLimitRetry(nil)
			globalUntimedBlock = true
			break
		}
		id := entry.limitID
		a.sink.CancelUsageLimitRetry(func(source []byte, _ time.Time) bool {
			return codexRetrySourceMatchesLimitID(source, id)
		})
	}
	if globalUntimedBlock {
		return
	}

	var latestResume *time.Time
	for _, entry := range summaries {
		if resumeReset := codexRateLimitResumeReset(entry.reachedType, entry.summary); resumeReset != nil {
			if latestResume == nil || resumeReset.After(*latestResume) {
				t := *resumeReset
				latestResume = &t
			}
		}
	}
	if latestResume != nil {
		a.sink.ScheduleUsageLimitRetry(*latestResume, append([]byte(nil), content...))
		return
	}

	// Without a new block, cancel only when reported windows confirm recovery.
	for _, entry := range summaries {
		recovered := entry.reachedType == "" && entry.summary.recovered
		if recovered {
			id := entry.limitID
			a.sink.CancelUsageLimitRetry(func(source []byte, _ time.Time) bool {
				return codexRetrySourceMatchesLimitID(source, id)
			})
		}
	}
}

type codexSummarizedSnapshot struct {
	limitID     string
	reachedType string
	summary     codexRateLimitSummary
}

func decodeCodexRateLimitsEnvelope(params json.RawMessage) ([]codexRateLimitSnapshot, codexRateLimitsEnvelope, error) {
	var env codexRateLimitsEnvelope
	if err := json.Unmarshal(params, &env); err != nil {
		return nil, codexRateLimitsEnvelope{}, err
	}

	var snaps []codexRateLimitSnapshot
	seenSlots := make(map[string]struct{})

	if len(env.RateLimitsByLimitID) > 0 {
		keys := make([]string, 0, len(env.RateLimitsByLimitID))
		for k := range env.RateLimitsByLimitID {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			entry := env.RateLimitsByLimitID[k]
			if entry == nil {
				continue
			}
			snap := *entry
			if strings.TrimSpace(snap.LimitID) == "" {
				snap.LimitID = k
			}
			snaps = append(snaps, snap)
			seenSlots[codexRateLimitSlotKey(snap.LimitID)] = struct{}{}
		}
	}

	if env.RateLimits != nil {
		snap := *env.RateLimits
		slot := codexRateLimitSlotKey(snap.LimitID)
		if _, exists := seenSlots[slot]; !exists {
			snaps = append(snaps, snap)
			seenSlots[slot] = struct{}{}
		}
	}

	if len(snaps) == 0 && (env.Primary != nil || env.Secondary != nil || env.Credits != nil) {
		snaps = append(snaps, codexRateLimitSnapshot{
			LimitID:      env.LimitID,
			LimitName:    env.LimitName,
			PlanType:     env.PlanType,
			Primary:      env.Primary,
			Secondary:    env.Secondary,
			Credits:      env.Credits,
			BankedResets: env.BankedResets,
		})
	}

	return snaps, env, nil
}

// mergeAndSummarizeCodexRateLimits updates the agent's per-limitId cache under
// a.Mu and returns the merged chat UI map, durable UsageQuotaObservations, and
// per-snapshot summaries for retry scheduling. Never calls a.sink while holding a.Mu.
func (a *Agent) mergeAndSummarizeCodexRateLimits(
	snaps []codexRateLimitSnapshot,
	provenance leapmuxv1.UsageQuotaProvenance,
	observedAt time.Time,
) (map[string]any, []agent.UsageQuotaObservation, []codexSummarizedSnapshot) {
	summaries := make([]codexSummarizedSnapshot, 0, len(snaps))
	observations := make([]agent.UsageQuotaObservation, 0, len(snaps)*2)

	a.Mu.Lock()
	if a.rateLimitsByLimitID == nil {
		a.rateLimitsByLimitID = make(map[string]codexRateLimitSlotState)
	}
	for i := range snaps {
		snap := &snaps[i]
		reachedType := ""
		if snap.RateLimitReachedType != nil {
			reachedType = *snap.RateLimitReachedType
		}
		summary := summarizeCodexRateLimits([]*codexRateLimitTier{snap.Primary, snap.Secondary}, reachedType, snap.Credits)
		summaries = append(summaries, codexSummarizedSnapshot{
			limitID:     snap.LimitID,
			reachedType: reachedType,
			summary:     summary,
		})

		if snap.Primary != nil || snap.Secondary != nil || reachedType != "" || snap.Credits == nil || len(a.rateLimitsByLimitID) == 0 {
			slot := codexRateLimitSlotKey(snap.LimitID)
			isPrimary := isCodexPrimaryLimitID(snap.LimitID)
			slotWindows := make(map[string]map[string]any, len(summary.rateLimits))
			var accountBlock map[string]any
			for k, v := range summary.rateLimits {
				m, ok := v.(map[string]any)
				if !ok {
					continue
				}
				if k == codexRateLimitAccountBlockKey {
					if len(m) > 0 {
						accountBlock = maps.Clone(m)
					}
					continue
				}
				outKey := k
				if !isPrimary {
					outKey = strings.TrimSpace(snap.LimitID) + ":" + k
				}
				slotWindows[outKey] = maps.Clone(m)
			}
			a.rateLimitsByLimitID[slot] = codexRateLimitSlotState{
				windows:      slotWindows,
				accountBlock: accountBlock,
				usingOverage: summary.usingOverage,
			}
		}

		observations = append(observations, codexSnapshotToQuotaObservations(snap, summary, provenance, observedAt)...)
	}

	merged := buildMergedCodexRateLimitsLocked(a.rateLimitsByLimitID)
	a.Mu.Unlock()

	return merged, observations, summaries
}

func (a *Agent) isUsingOverageLocked() bool {
	for _, state := range a.rateLimitsByLimitID {
		if state.usingOverage {
			return true
		}
	}
	return false
}

func buildMergedCodexRateLimitsLocked(slots map[string]codexRateLimitSlotState) map[string]any {
	merged := make(map[string]any)
	keys := make([]string, 0, len(slots))
	for k := range slots {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var accountBlock map[string]any
	for _, slotKey := range keys {
		state := slots[slotKey]
		for winKey, winVal := range state.windows {
			merged[winKey] = maps.Clone(winVal)
		}
		if len(state.accountBlock) > 0 && (accountBlock == nil || slotKey == "primary") {
			accountBlock = maps.Clone(state.accountBlock)
		}
	}
	if accountBlock == nil {
		accountBlock = map[string]any{}
	}
	merged[codexRateLimitAccountBlockKey] = accountBlock
	return merged
}

func isCodexPrimaryLimitID(limitID string) bool {
	switch strings.TrimSpace(limitID) {
	case "", "primary", "codex":
		return true
	default:
		return false
	}
}

func codexRateLimitSlotKey(limitID string) string {
	if isCodexPrimaryLimitID(limitID) {
		return "primary"
	}
	return strings.TrimSpace(limitID)
}

func codexQuotaLimitID(limitID string) string {
	trimmed := strings.TrimSpace(limitID)
	if trimmed == "" {
		return "primary"
	}
	return trimmed
}

func codexTierBankedResets(tier *codexRateLimitTier, snap *codexRateLimitSnapshot) int32 {
	if tier != nil {
		if tier.BankedResets != nil && *tier.BankedResets > 0 {
			return *tier.BankedResets
		}
		if tier.BankedResetsSnake != nil && *tier.BankedResetsSnake > 0 {
			return *tier.BankedResetsSnake
		}
	}
	if snap != nil {
		if snap.BankedResets != nil && *snap.BankedResets > 0 {
			return *snap.BankedResets
		}
		if snap.BankedResetsSnake != nil && *snap.BankedResetsSnake > 0 {
			return *snap.BankedResetsSnake
		}
	}
	return 0
}

func codexRateLimitStatusToProto(status string) leapmuxv1.UsageQuotaStatus {
	switch status {
	case contracts.RateLimitStatusAllowed:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	case contracts.RateLimitStatusAllowedWarning:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	case contracts.RateLimitStatusExceeded:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	default:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
	}
}

func codexQuotaBucketLabel(limitID, limitName, rateLimitType string) string {
	windowLabel := rateLimitType
	fullWindowLabel := rateLimitType
	switch rateLimitType {
	case contracts.RateLimitTypeFiveHour:
		windowLabel = "5h"
		fullWindowLabel = "5-hour window"
	case contracts.RateLimitTypeSevenDay:
		windowLabel = "7d"
		fullWindowLabel = "7-day window"
	}
	prefix := strings.TrimSpace(limitName)
	if prefix == "" && !isCodexPrimaryLimitID(limitID) {
		prefix = strings.TrimSpace(limitID)
	}
	if prefix == "" || strings.EqualFold(prefix, rateLimitType) {
		return fullWindowLabel
	}
	return prefix + " " + windowLabel
}

func codexSnapshotToQuotaObservations(
	snap *codexRateLimitSnapshot,
	summary codexRateLimitSummary,
	provenance leapmuxv1.UsageQuotaProvenance,
	observedAt time.Time,
) []agent.UsageQuotaObservation {
	if snap == nil {
		return nil
	}
	quotaLimitID := codexQuotaLimitID(snap.LimitID)
	var out []agent.UsageQuotaObservation
	for _, tier := range []*codexRateLimitTier{snap.Primary, snap.Secondary} {
		if tier == nil {
			continue
		}
		rateLimitType := codexWindowToType(tier.WindowDurationMins)
		var utilPtr *float64
		if tier.UsedPercent != nil && *tier.UsedPercent >= 0 {
			u := *tier.UsedPercent / 100.0
			utilPtr = &u
		}
		status := leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
		if info, ok := summary.rateLimits[rateLimitType].(map[string]any); ok {
			if s, ok := info[contracts.RateLimitFieldStatus].(string); ok {
				status = codexRateLimitStatusToProto(s)
			}
		}
		banked := codexTierBankedResets(tier, snap)
		if utilPtr == nil && status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN && banked == 0 {
			continue
		}
		var resetsAt *time.Time
		if tier.ResetsAt != nil && *tier.ResetsAt > 0 {
			t := time.Unix(*tier.ResetsAt, 0).UTC()
			resetsAt = &t
		}
		out = append(out, agent.UsageQuotaObservation{
			BucketKey:          quotaLimitID + ":" + rateLimitType,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              codexQuotaBucketLabel(snap.LimitID, snap.LimitName, rateLimitType),
			RateLimitType:      rateLimitType,
			Utilization:        utilPtr,
			Status:             status,
			ResetsAt:           resetsAt,
			IsUsingOverage:     summary.usingOverage && status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED,
			SourceProvenance:   provenance,
			WindowDurationSecs: int64(max(0, tier.WindowDurationMins)) * 60,
			BankedResets:       banked,
			ObservedAt:         observedAt,
		})
	}
	if snap.Credits != nil && snap.Credits.HasCredits {
		balanceMicros, hasBalance := parseCodexCreditBalanceMicros(snap.Credits.Balance)
		if hasBalance || snap.Credits.Unlimited {
			status := leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
			if !snap.Credits.Unlimited && balanceMicros == 0 {
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
			}
			var remPtr *int64
			if hasBalance {
				remMicros := balanceMicros
				remPtr = &remMicros
			}
			out = append(out, agent.UsageQuotaObservation{
				BucketKey:             quotaLimitID + ":credits",
				PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
				Label:                 "Credits",
				AmountRemainingMicros: remPtr,
				AmountCurrency:        "USD",
				Status:                status,
				IsUsingOverage:        summary.usingOverage,
				IsUnlimited:           snap.Credits.Unlimited,
				SourceProvenance:      provenance,
				ObservedAt:            observedAt,
			})
		}
	}
	return out
}

func parseCodexCreditBalanceMicros(raw json.RawMessage) (int64, bool) {
	if providerkit.RawKindOf(raw) != providerkit.RawValue {
		return 0, false
	}
	var floatVal float64
	if err := json.Unmarshal(raw, &floatVal); err == nil && !math.IsNaN(floatVal) && !math.IsInf(floatVal, 0) {
		return providerkit.FloatToMicros(floatVal), true
	}
	var strVal string
	if err := json.Unmarshal(raw, &strVal); err == nil {
		cleaned := strings.TrimPrefix(strings.TrimSpace(strVal), "$")
		if f, err := strconv.ParseFloat(cleaned, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return providerkit.FloatToMicros(f), true
		}
	}
	return 0, false
}

func codexRetrySourceMatchesLimitID(source []byte, id string) bool {
	var envelope struct {
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(source, &envelope) != nil || len(envelope.Params) == 0 {
		return false
	}
	var prev codexRateLimitsEnvelope
	if json.Unmarshal(envelope.Params, &prev) != nil {
		return false
	}
	if prev.RateLimits != nil && prev.RateLimits.LimitID == id {
		return true
	}
	if len(prev.RateLimitsByLimitID) == 0 {
		return false
	}
	// When the stored retry source carries multiple slots in rateLimitsByLimitId,
	// match only slots that actually triggered a timed resume so recovery on an
	// unrelated healthy slot never cancels another slot's scheduled retry.
	hasAnyTriggeringSlot := false
	matchedTriggering := false
	matchedAnyID := false
	for key, entry := range prev.RateLimitsByLimitID {
		if entry == nil {
			continue
		}
		entryID := entry.LimitID
		if entryID == "" {
			entryID = key
		}
		if entryID == id {
			matchedAnyID = true
		}
		reachedType := ""
		if entry.RateLimitReachedType != nil {
			reachedType = *entry.RateLimitReachedType
		}
		summary := summarizeCodexRateLimits([]*codexRateLimitTier{entry.Primary, entry.Secondary}, reachedType, entry.Credits)
		if codexRateLimitResumeReset(reachedType, summary) != nil {
			hasAnyTriggeringSlot = true
			if entryID == id {
				matchedTriggering = true
			}
		}
	}
	if hasAnyTriggeringSlot {
		return matchedTriggering
	}
	return matchedAnyID
}

type codexRateLimitSummary struct {
	recovered    bool
	usingOverage bool
	// The session-info map includes a stable account-block member. An empty
	// member clears a prior billing or workspace block in the frontend store.
	rateLimits map[string]interface{}
	// These three resets keep scheduling policy separate from presentation.
	latestExceededReset *time.Time
	latestReset         *time.Time
	bindingReset        *time.Time
}

func codexCreditsHasHeadroom(credits *codexRateLimitCredits) bool {
	if credits == nil || !credits.HasCredits {
		return false
	}
	if credits.Unlimited {
		return true
	}
	balanceMicros, ok := parseCodexCreditBalanceMicros(credits.Balance)
	return ok && balanceMicros > 0
}

func summarizeCodexRateLimits(
	tiers []*codexRateLimitTier,
	reachedType string,
	credits *codexRateLimitCredits,
) codexRateLimitSummary {
	summary := codexRateLimitSummary{rateLimits: map[string]interface{}{}}
	overageAbsorbed := reachedType == "" && codexCreditsHasHeadroom(credits)

	var incomplete, exceeded bool
	var bindingTierKey string
	bindingPct := -1.0
	for _, tier := range tiers {
		if tier == nil {
			continue
		}
		// A timed block can state its reset without reporting a percentage.
		// Keep that deadline, but never infer recovery from missing usage.
		var tierReset *time.Time
		if tier.ResetsAt != nil && *tier.ResetsAt > 0 {
			resetAt := time.Unix(*tier.ResetsAt, 0).UTC()
			tierReset = &resetAt
			if summary.latestReset == nil || resetAt.After(*summary.latestReset) {
				summary.latestReset = tierReset
			}
		}
		if tier.UsedPercent == nil || *tier.UsedPercent < 0 {
			incomplete = true
			if reachedType == codexRateLimitReachedTimeWindow && tierReset != nil && tier.WindowDurationMins > 0 {
				kind := codexWindowToType(tier.WindowDurationMins)
				summary.rateLimits[kind] = map[string]any{
					contracts.RateLimitFieldRateLimitType: kind, contracts.RateLimitFieldStatus: contracts.RateLimitStatusExceeded,
					contracts.RateLimitFieldResetsAt: *tier.ResetsAt,
				}
				exceeded = true
			}
			continue
		}
		used := *tier.UsedPercent
		rateLimitType := codexWindowToType(tier.WindowDurationMins)
		utilization := used / 100
		status := providerkit.RateLimitStatusForUtilization(utilization)
		if status == contracts.RateLimitStatusExceeded {
			exceeded = true
		}
		info := map[string]interface{}{
			contracts.RateLimitFieldRateLimitType: rateLimitType,
			contracts.RateLimitFieldUtilization:   utilization,
			contracts.RateLimitFieldStatus:        status,
		}
		if status == contracts.RateLimitStatusExceeded && overageAbsorbed {
			info[contracts.RateLimitFieldIsUsingOverage] = true
			info[contracts.RateLimitFieldOverageStatus] = contracts.RateLimitStatusAllowed
		}
		if tierReset != nil {
			info[contracts.RateLimitFieldResetsAt] = *tier.ResetsAt
			if status == contracts.RateLimitStatusExceeded && !overageAbsorbed &&
				(summary.latestExceededReset == nil || tierReset.After(*summary.latestExceededReset)) {
				summary.latestExceededReset = tierReset
			}
		}
		if used > bindingPct {
			bindingPct = used
			bindingTierKey = rateLimitType
			summary.bindingReset = tierReset
		}
		summary.rateLimits[rateLimitType] = info
	}

	summary.usingOverage = exceeded && overageAbsorbed
	summary.recovered = bindingTierKey != "" && !incomplete && (!exceeded || overageAbsorbed)
	if reachedType == codexRateLimitReachedTimeWindow && !exceeded && bindingTierKey != "" {
		if info, ok := summary.rateLimits[bindingTierKey].(map[string]interface{}); ok {
			info[contracts.RateLimitFieldStatus] = contracts.RateLimitStatusExceeded
		}
	}
	accountBlock := map[string]interface{}{}
	if reachedType != "" && reachedType != codexRateLimitReachedTimeWindow {
		accountBlock[contracts.RateLimitFieldRateLimitType] = reachedType
		accountBlock[contracts.RateLimitFieldStatus] = contracts.RateLimitStatusExceeded
	}
	summary.rateLimits[codexRateLimitAccountBlockKey] = accountBlock
	return summary
}

type codexRateLimitTier struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins int      `json:"windowDurationMins"`
	ResetsAt           *int64   `json:"resetsAt"`
	BankedResets       *int32   `json:"bankedResets"`
	BankedResetsSnake  *int32   `json:"banked_resets"`
}

// codexRateLimitReachedTimeWindow identifies the Codex limit that the rolling-window timer clears.
// The other limits require a billing or usage change.
const codexRateLimitReachedTimeWindow = "rate_limit_reached"

// codexRateLimitAccountBlockKey identifies a billing or workspace block independently from the rolling windows.
const codexRateLimitAccountBlockKey = "account_block"

func codexRateLimitResumeReset(reachedType string, summary codexRateLimitSummary) *time.Time {
	switch reachedType {
	case "":
		return summary.latestExceededReset
	case codexRateLimitReachedTimeWindow:
		if summary.latestExceededReset != nil {
			return summary.latestExceededReset
		}
		if summary.bindingReset != nil {
			return summary.bindingReset
		}
		return summary.latestReset
	default:
		return nil
	}
}

func codexWindowToType(mins int) string {
	switch mins {
	case 300:
		return contracts.RateLimitTypeFiveHour
	case 10080:
		return contracts.RateLimitTypeSevenDay
	default:
		if mins >= 1440 {
			return fmt.Sprintf("%d_day", (mins+720)/1440)
		}
		return fmt.Sprintf("%d_hour", (mins+30)/60)
	}
}
