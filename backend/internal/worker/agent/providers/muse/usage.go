package muse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// nativeCounter distinguishes an absent field from an actual zero.
type nativeCounter struct {
	value   int64
	present bool
}

func (counter *nativeCounter) UnmarshalJSON(raw []byte) error {
	var value int64
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &value) != nil || value < 0 {
		return fmt.Errorf("the Muse usage counter must be a nonnegative integer")
	}
	counter.value = value
	counter.present = true
	return nil
}

type nativeCost struct {
	USD *float64 `json:"usd"`
}

func (c *nativeCost) valid() bool {
	return c != nil && c.USD != nil && !math.IsNaN(*c.USD) && !math.IsInf(*c.USD, 0) && *c.USD >= 0
}

func (c *nativeCost) malformed() bool {
	return c != nil && c.USD != nil && (math.IsNaN(*c.USD) || math.IsInf(*c.USD, 0) || *c.USD < 0)
}

type nativeContextUsage struct {
	SessionID    string        `json:"sessionId"`
	UsedTokens   nativeCounter `json:"usedTokens"`
	WindowTokens nativeCounter `json:"windowTokens"`
}

type nativeTokenCounts struct {
	InputTokens      nativeCounter `json:"inputTokens"`
	OutputTokens     nativeCounter `json:"outputTokens"`
	CachedTokens     nativeCounter `json:"cachedTokens"`
	ReasoningTokens  nativeCounter `json:"reasoningTokens"`
	CacheReadTokens  nativeCounter `json:"cacheReadTokens"`
	CacheWriteTokens nativeCounter `json:"cacheWriteTokens"`
}

func (c nativeTokenCounts) hasAnyField() bool {
	return c.InputTokens.present || c.OutputTokens.present || c.CachedTokens.present ||
		c.ReasoningTokens.present || c.CacheReadTokens.present || c.CacheWriteTokens.present
}

type nativeTokenUsage struct {
	SessionID    string            `json:"sessionId"`
	TurnID       string            `json:"turnId"`
	ModelID      string            `json:"modelId"`
	PromptTokens nativeCounter     `json:"promptTokens"`
	TotalTokens  nativeCounter     `json:"totalTokens"`
	Usage        nativeTokenCounts `json:"usage"`
	Cost         *nativeCost       `json:"cost"`
	Cumulative   struct {
		PromptTokens     nativeCounter `json:"promptTokens"`
		OutputTokens     nativeCounter `json:"outputTokens"`
		TotalTokens      nativeCounter `json:"totalTokens"`
		CacheReadTokens  nativeCounter `json:"cacheReadTokens"`
		CacheWriteTokens nativeCounter `json:"cacheWriteTokens"`
		Cost             *nativeCost   `json:"cost"`
	} `json:"cumulative"`
}

func (u nativeTokenUsage) hasAnyMetric() bool {
	return u.Usage.hasAnyField() || u.PromptTokens.present || u.TotalTokens.present ||
		u.Cumulative.PromptTokens.present || u.Cumulative.OutputTokens.present || u.Cumulative.TotalTokens.present ||
		u.Cumulative.CacheReadTokens.present || u.Cumulative.CacheWriteTokens.present ||
		u.Cost.valid() || u.Cumulative.Cost.valid()
}

// tokenBuckets derives the five mutually exclusive additive token buckets from
// one nativeTokenUsage payload.
//
// In Muse's tokenUsage schema:
//   - usage.inputTokens is cache-exclusive (promptTokens == inputTokens + cacheReadTokens + cacheWriteTokens).
//   - usage.outputTokens is reasoning-inclusive (totalTokens == promptTokens + outputTokens).
func (u nativeTokenUsage) tokenBuckets() (uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning int64) {
	if u.Usage.CacheReadTokens.present {
		cacheRead = u.Usage.CacheReadTokens.value
	} else if u.Usage.CachedTokens.present {
		cacheRead = u.Usage.CachedTokens.value
	}
	if u.Usage.CacheWriteTokens.present {
		cacheWrite = u.Usage.CacheWriteTokens.value
	}
	if u.Usage.InputTokens.present {
		uncachedInput = u.Usage.InputTokens.value
	} else if u.PromptTokens.present {
		uncachedInput = providerkit.NormalizeCacheInclusiveInput(u.PromptTokens.value, cacheRead, cacheWrite)
	}
	if u.Usage.ReasoningTokens.present {
		reasoning = u.Usage.ReasoningTokens.value
	}
	if u.Usage.OutputTokens.present {
		nonReasoningOutput = providerkit.NormalizeReasoningInclusiveOutput(u.Usage.OutputTokens.value, reasoning)
	} else if u.TotalTokens.present && u.PromptTokens.present && u.TotalTokens.value >= u.PromptTokens.value {
		nonReasoningOutput = providerkit.NormalizeReasoningInclusiveOutput(u.TotalTokens.value-u.PromptTokens.value, reasoning)
	}
	return uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning
}

// The caller holds stateMu. Every child must reach the current root through
// current, unretired parents. Malformed ancestry never supplies a live owner.
func (a *Agent) currentSessionState(id string, state *sessionState) bool {
	seen := make(map[string]bool)
	for {
		if id == "" || state == nil || state.retired || a.sessions[id] != state || seen[id] {
			return false
		}
		if id == a.sessionID {
			return true
		}
		if state.childID == "" {
			return false
		}
		seen[id] = true
		id = state.parentSessionID
		state = a.sessions[id]
	}
}

func (state *sessionState) normalizedContextUsage() map[string]any {
	reading := make(map[string]any)
	if context := state.contextUsage; context != nil {
		reading[contracts.ContextUsageFieldContextTokens] = context.UsedTokens.value
		if context.WindowTokens.present {
			reading[contracts.ContextUsageFieldContextWindow] = context.WindowTokens.value
		}
	}
	if tokens := state.tokenUsage; tokens != nil {
		if tokens.Usage.InputTokens.present {
			reading[contracts.ContextUsageFieldInputTokens] = tokens.Usage.InputTokens.value
		}
		if tokens.Usage.OutputTokens.present {
			reading[contracts.ContextUsageFieldOutputTokens] = tokens.Usage.OutputTokens.value
		}
		if tokens.Usage.CacheReadTokens.present {
			reading[contracts.ContextUsageFieldCacheReadInputTokens] = tokens.Usage.CacheReadTokens.value
		}
		if tokens.Usage.CacheWriteTokens.present {
			reading[contracts.ContextUsageFieldCacheCreationInputTokens] = tokens.Usage.CacheWriteTokens.value
		}
	}
	return reading
}

func (a *Agent) handleContextUsage(raw []byte, state *sessionState) {
	var event nativeContextUsage
	if json.Unmarshal(raw, &event) != nil || !event.UsedTokens.present {
		return
	}
	a.stateMu.Lock()
	if !a.currentSessionState(event.SessionID, state) {
		a.stateMu.Unlock()
		return
	}
	state.contextUsage = &event
	reading := state.normalizedContextUsage()
	a.stateMu.Unlock()
	state.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: reading})
}

func (a *Agent) handleTokenUsage(raw []byte, state *sessionState) {
	var event nativeTokenUsage
	if json.Unmarshal(raw, &event) != nil || event.TurnID == "" ||
		event.Cost.malformed() || event.Cumulative.Cost.malformed() || !event.hasAnyMetric() {
		return
	}

	hasContextFields := event.Usage.hasAnyField()
	var (
		reading         map[string]any
		modelID         string
		workingDir      string
		accountKey      string
		parentSessionID string
		subagentRole    string
		turnCostUSD     float64
		hasTurnCost     bool
	)

	a.stateMu.Lock()
	if !a.currentSessionState(event.SessionID, state) {
		a.stateMu.Unlock()
		return
	}
	if hasContextFields {
		state.tokenUsage = &event
		reading = state.normalizedContextUsage()
	}
	modelID = strings.TrimSpace(event.ModelID)
	if modelID == "" {
		modelID = a.settings[agent.OptionIDModel]
	}
	workingDir = a.opts.WorkingDir
	accountKey = a.accountIdentityKey
	if state.childID != "" {
		parentSessionID = state.parentSessionID
		subagentRole = state.subagentID
		if subagentRole == "" {
			subagentRole = "subagent"
		}
	}
	switch {
	case event.Cost.valid():
		turnCostUSD = *event.Cost.USD
		hasTurnCost = true
	case event.Cumulative.Cost.valid():
		curr := *event.Cumulative.Cost.USD
		if state.hasCumulativeCostUSD && curr >= state.lastCumulativeCostUSD {
			turnCostUSD = curr - state.lastCumulativeCostUSD
		} else {
			turnCostUSD = curr
		}
		state.lastCumulativeCostUSD = curr
		state.hasCumulativeCostUSD = true
		hasTurnCost = true
	}
	a.stateMu.Unlock()

	broadcastInfo := map[string]any{}
	if hasContextFields {
		broadcastInfo[contracts.SessionInfoKeyContextUsage] = reading
	}
	if event.Cumulative.Cost.valid() {
		broadcastInfo[contracts.SessionInfoKeyTotalCostUsd] = *event.Cumulative.Cost.USD
	} else if event.Cost.valid() {
		broadcastInfo[contracts.SessionInfoKeyTotalCostUsd] = *event.Cost.USD
	}
	if len(broadcastInfo) > 0 {
		state.sink.BroadcastSessionInfo(broadcastInfo)
	}

	if a.IsDiscardingOutput() {
		return
	}
	uncachedInput, cacheRead, cacheWrite, nonReasoningOut, reasoning := event.tokenBuckets()
	costMicros := int64(0)
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if hasTurnCost && turnCostUSD > 0 {
		costMicros = providerkit.FloatToMicros(turnCostUSD)
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}
	rec := agent.UsageRecord{
		DedupKey:                 event.SessionID + ":" + event.TurnID,
		AgentSessionID:           event.SessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountKey,
		ModelID:                  modelID,
		WorkingDir:               workingDir,
		OccurredAt:               a.Clock().Now().UTC(),
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoningOut,
		ReasoningTokens:          reasoning,
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
	}
	if rec.TotalTokens() > 0 || rec.CostUSDMicros > 0 {
		state.sink.RecordUsage(rec)
	}
}

type nativeQuotaWindow struct {
	UsedPercent        nativeCounter `json:"usedPercent"`
	ResetsAtMs         nativeCounter `json:"resetsAtMs"`
	WindowDurationMins nativeCounter `json:"windowDurationMins"`
}

func (window *nativeQuotaWindow) valid() bool {
	return window != nil && window.UsedPercent.present && window.ResetsAtMs.present
}

func (window *nativeQuotaWindow) normalized(kind string) map[string]any {
	return map[string]any{
		contracts.RateLimitFieldRateLimitType: kind,
		contracts.RateLimitFieldUtilization:   float64(window.UsedPercent.value) / 100,
		contracts.RateLimitFieldResetsAt:      float64(window.ResetsAtMs.value) / 1000,
	}
}

type nativeUsagePayload struct {
	Tier         string             `json:"tier"`
	ObservedAtMs nativeCounter      `json:"observedAtMs"`
	Weekly       *nativeQuotaWindow `json:"weekly"`
	Window       *nativeQuotaWindow `json:"window"`
}

func (event nativeUsagePayload) validWindows(requireObservedAt bool) bool {
	if requireObservedAt && !event.ObservedAtMs.present {
		return false
	}
	if event.Window == nil && event.Weekly == nil {
		return false
	}
	if event.Window != nil {
		if !event.Window.valid() || !event.Window.WindowDurationMins.present || event.Window.WindowDurationMins.value == 0 {
			return false
		}
	}
	if event.Weekly != nil {
		if !event.Weekly.valid() {
			return false
		}
	}
	return true
}

func (event nativeUsagePayload) toQuotaObservations(provenance leapmuxv1.UsageQuotaProvenance, fallbackNow time.Time) []agent.UsageQuotaObservation {
	observedAt := fallbackNow.UTC()
	if event.ObservedAtMs.present && event.ObservedAtMs.value > 0 {
		observedAt = time.UnixMilli(event.ObservedAtMs.value).UTC()
	}
	var obs []agent.UsageQuotaObservation
	if event.Window != nil {
		util := float64(event.Window.UsedPercent.value) / 100
		resetsAt := time.UnixMilli(event.Window.ResetsAtMs.value).UTC()
		label := "5-hour window"
		if event.Window.WindowDurationMins.value > 0 && event.Window.WindowDurationMins.value != 300 {
			label = fmt.Sprintf("%dm window", event.Window.WindowDurationMins.value)
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:          contracts.RateLimitTypeFiveHour,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              label,
			RateLimitType:      contracts.RateLimitTypeFiveHour,
			Utilization:        &util,
			Status:             museQuotaStatus(util),
			ResetsAt:           &resetsAt,
			SourceProvenance:   provenance,
			WindowDurationSecs: event.Window.WindowDurationMins.value * 60,
			ObservedAt:         observedAt,
		})
	}
	if event.Weekly != nil {
		util := float64(event.Weekly.UsedPercent.value) / 100
		resetsAt := time.UnixMilli(event.Weekly.ResetsAtMs.value).UTC()
		windowSecs := int64(7 * 24 * 3600)
		if event.Weekly.WindowDurationMins.present && event.Weekly.WindowDurationMins.value > 0 {
			windowSecs = event.Weekly.WindowDurationMins.value * 60
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:          contracts.RateLimitTypeSevenDay,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              "Weekly limit",
			RateLimitType:      contracts.RateLimitTypeSevenDay,
			Utilization:        &util,
			Status:             museQuotaStatus(util),
			ResetsAt:           &resetsAt,
			SourceProvenance:   provenance,
			WindowDurationSecs: windowSecs,
			ObservedAt:         observedAt,
		})
	}
	return obs
}

func museQuotaStatus(utilization float64) leapmuxv1.UsageQuotaStatus {
	return providerkit.UsageQuotaStatusForUtilization(utilization)
}

func (a *Agent) handleUsage(raw []byte, sink agent.ProviderServices) {
	var event nativeUsagePayload
	if json.Unmarshal(raw, &event) != nil || !event.validWindows(true) {
		return
	}
	a.stateMu.Lock()
	if event.Window != nil {
		w := *event.Window
		a.quotaWindow = &w
	}
	if event.Weekly != nil {
		w := *event.Weekly
		a.quotaWeekly = &w
	}
	cachedWindow := a.quotaWindow
	cachedWeekly := a.quotaWeekly
	accountKey := a.accountIdentityKey
	a.stateMu.Unlock()

	// Cancel a pending usage-limit retry only when both windows are known and
	// below 100%; an omitted sibling window is never treated as recovered.
	recovered := cachedWindow != nil && cachedWindow.UsedPercent.value < 100 &&
		cachedWeekly != nil && cachedWeekly.UsedPercent.value < 100
	if recovered && !a.IsDiscardingOutput() {
		observed, tier := event.ObservedAtMs.value, event.Tier
		sink.CancelUsageLimitRetry(func(source []byte, updated time.Time) bool {
			if observed <= updated.UnixMilli() {
				return false
			}
			var report struct {
				Quota struct {
					Tier string `json:"tier"`
				} `json:"quota"`
			}
			return json.Unmarshal(source, &report) == nil && (report.Quota.Tier == "" || report.Quota.Tier == tier)
		})
	}
	windows := make(map[string]any, 2)
	if cachedWindow != nil {
		windows[contracts.RateLimitTypeFiveHour] = cachedWindow.normalized(contracts.RateLimitTypeFiveHour)
	}
	if cachedWeekly != nil {
		windows[contracts.RateLimitTypeSevenDay] = cachedWeekly.normalized(contracts.RateLimitTypeSevenDay)
	}
	providerkit.ReplaceRateLimits(sink, windows)

	if a.IsDiscardingOutput() {
		return
	}
	obs := event.toQuotaObservations(leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, a.Clock().Now())
	if len(obs) > 0 {
		if event.Window != nil && event.Weekly != nil {
			for i := range obs {
				obs[i].CompleteSnapshot = true
			}
		}
		sink.RecordUsageQuota(accountKey, obs)
	}
}

func (a *Agent) handleAccountChanged(raw []byte, sink agent.ProviderServices) {
	info := parseMuseAccountInfo(raw)
	if info == nil {
		return
	}
	a.stateMu.Lock()
	a.accountIdentityKey = info.IdentityKey
	a.stateMu.Unlock()
	if !a.IsDiscardingOutput() {
		sink.RecordUsageAccount(*info)
	}
}

func parseMuseAccountInfo(raw []byte) *agent.UsageAccountInfo {
	type accountFields struct {
		AccountID    string `json:"accountId"`
		ID           string `json:"id"`
		UserID       string `json:"userId"`
		Email        string `json:"email"`
		DisplayName  string `json:"displayName"`
		Name         string `json:"name"`
		PlanTier     string `json:"planTier"`
		Plan         string `json:"plan"`
		Tier         string `json:"tier"`
		AuthMode     string `json:"authMode"`
		AuthType     string `json:"authType"`
		OrgName      string `json:"orgName"`
		Organization string `json:"organization"`
	}
	var payload struct {
		accountFields
		Account *accountFields `json:"account"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	fields := payload.accountFields
	if payload.Account != nil {
		a := *payload.Account
		if a.AccountID != "" {
			fields.AccountID = a.AccountID
		}
		if a.ID != "" {
			fields.ID = a.ID
		}
		if a.UserID != "" {
			fields.UserID = a.UserID
		}
		if a.Email != "" {
			fields.Email = a.Email
		}
		if a.DisplayName != "" {
			fields.DisplayName = a.DisplayName
		}
		if a.Name != "" {
			fields.Name = a.Name
		}
		if a.PlanTier != "" {
			fields.PlanTier = a.PlanTier
		}
		if a.Plan != "" {
			fields.Plan = a.Plan
		}
		if a.Tier != "" {
			fields.Tier = a.Tier
		}
		if a.AuthMode != "" {
			fields.AuthMode = a.AuthMode
		}
		if a.AuthType != "" {
			fields.AuthType = a.AuthType
		}
		if a.OrgName != "" {
			fields.OrgName = a.OrgName
		}
		if a.Organization != "" {
			fields.Organization = a.Organization
		}
	}

	id := providerkit.FirstNonEmpty(fields.AccountID, fields.ID, fields.UserID)
	email := strings.TrimSpace(fields.Email)
	planTier := providerkit.FirstNonEmpty(fields.PlanTier, fields.Plan, fields.Tier)
	authMode := providerkit.FirstNonEmpty(fields.AuthMode, fields.AuthType)
	orgName := providerkit.FirstNonEmpty(fields.OrgName, fields.Organization)
	label := providerkit.FirstNonEmpty(fields.DisplayName, fields.Name)
	redacted := providerkit.RedactEmail(email)

	identityKey := ""
	switch {
	case id != "":
		identityKey = "muse:" + id
	case email != "":
		identityKey = "muse:" + providerkit.HashEmailForIdentity(email)
	case planTier != "":
		identityKey = "muse:tier:" + planTier
	default:
		return nil
	}
	if strings.Contains(label, "@") {
		label = providerkit.RedactEmail(label)
	}
	if label == "" {
		label = providerkit.FirstNonEmpty(redacted, planTier, id)
	}
	return &agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  label,
		EmailRedacted: redacted,
		PlanTier:      planTier,
		AuthMode:      authMode,
		OrgName:       orgName,
	}
}

func (a *Agent) settleUsageRetry(completion agent.MessageCompletion, raw json.RawMessage) {
	if a.IsDiscardingOutput() {
		return
	}
	if completion == agent.MessageCompletionComplete {
		a.sink.CancelUsageLimitRetry(nil)
		return
	}
	var failure struct {
		Kind      string `json:"kind"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
		Quota     *struct {
			Reset int64  `json:"resetsAtMs"`
			Kind  string `json:"limitKind"`
		} `json:"quota"`
	}
	if completion != agent.MessageCompletionError || json.Unmarshal(raw, &failure) != nil || failure.Kind != "modelError" {
		return
	}
	// Muse marks the current call non-retryable while a tier is exhausted.
	// The typed reset is the earliest instant a new turn can use it again.
	if quota := failure.Quota; quota != nil {
		if quota.Kind == "tierLimit" && quota.Reset > 0 {
			a.sink.ScheduleUsageLimitRetry(time.UnixMilli(quota.Reset), raw)
		}
		return
	}
	if failure.Retryable && strings.HasPrefix(failure.Message, "API error 429:") {
		providerkit.ScheduleReportedQuotaReset(a.sink, failure.Message, a.Clock().Now(), raw)
	}
}
