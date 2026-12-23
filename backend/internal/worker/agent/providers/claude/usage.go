package claude

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	claudeUsageDedupCap       = 4096
	claudeHeadMetadataBytes   = 32 << 10
	claudeAuthStatusTimeout   = 10 * time.Second
	claudeAuthStatusMaxOutput = 256 << 10
	claudeGetUsageTimeout     = 15 * time.Second
)

var _ agent.LiveQuotaRefresher = (*Agent)(nil)

// claudeMessageUsage mirrors Claude Code's message.usage payload across live
// stream-json envelopes and persisted JSONL transcripts.
type claudeMessageUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokensDetails      *struct {
		ThinkingTokens  int64 `json:"thinking_tokens"`
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type claudeNormalizedTokenBuckets struct {
	uncachedInput      int64
	cacheRead          int64
	cacheWrite         int64
	nonReasoningOutput int64
	reasoning          int64
}

func (b claudeNormalizedTokenBuckets) total() int64 {
	return b.uncachedInput + b.cacheRead + b.cacheWrite + b.nonReasoningOutput + b.reasoning
}

func claudeUsageBuckets(u *claudeMessageUsage) claudeNormalizedTokenBuckets {
	if u == nil {
		return claudeNormalizedTokenBuckets{}
	}
	var reasoning int64
	if u.OutputTokensDetails != nil {
		reasoning = max(0, u.OutputTokensDetails.ThinkingTokens)
		if reasoning == 0 && u.OutputTokensDetails.ReasoningTokens > 0 {
			reasoning = u.OutputTokensDetails.ReasoningTokens
		}
	}
	return claudeNormalizedTokenBuckets{
		uncachedInput:      max(0, u.InputTokens),
		cacheRead:          max(0, u.CacheReadInputTokens),
		cacheWrite:         max(0, u.CacheCreationInputTokens),
		nonReasoningOutput: providerkit.NormalizeReasoningInclusiveOutput(u.OutputTokens, reasoning),
		reasoning:          reasoning,
	}
}

func claudeUsageDedupKey(sessionID, msgID, requestID, frameUUID string) string {
	msgID = strings.TrimSpace(msgID)
	requestID = strings.TrimSpace(requestID)
	frameUUID = strings.TrimSpace(frameUUID)
	sessionID = strings.TrimSpace(sessionID)
	if msgID != "" && requestID != "" {
		return msgID + ":" + requestID
	}
	if msgID != "" && sessionID != "" {
		return sessionID + ":" + msgID
	}
	if frameUUID != "" {
		return frameUUID
	}
	if msgID != "" {
		return msgID
	}
	return ""
}

func (e *messageEnvelope) usageSessionID() string {
	return providerkit.FirstNonEmpty(e.SessionID, e.SessionIDCamel)
}

func (e *messageEnvelope) usageRequestID() string {
	return providerkit.FirstNonEmpty(e.RequestID, e.RequestIDSnake)
}

// claudeUsageAccountFromInfo normalizes Claude account fields into a canonical
// non-secret UsageAccountInfo. Returns ok=false when no stable account
// identifier or email is present.
func claudeUsageAccountFromInfo(acct *claudeCodeAccountInfo) (agent.UsageAccountInfo, bool) {
	if acct == nil {
		return agent.UsageAccountInfo{}, false
	}
	orgID := providerkit.FirstNonEmpty(acct.OrgID, acct.OrganizationID, acct.OrganizationUUID)
	accountID := providerkit.FirstNonEmpty(acct.AccountID, acct.AccountUUID)
	email := strings.TrimSpace(acct.Email)
	orgName := providerkit.FirstNonEmpty(acct.OrgName, acct.OrganizationName, acct.Organization)
	planTier := providerkit.FirstNonEmpty(acct.PlanTier, acct.SubscriptionType, acct.RateLimitTier)
	authMode := providerkit.FirstNonEmpty(acct.AuthMode, acct.AuthMethod, acct.TokenSource, acct.APIKeySource)

	var identityKey string
	switch {
	case orgID != "" && accountID != "":
		identityKey = "claude:org:" + orgID + ":acct:" + accountID
	case accountID != "":
		identityKey = "claude:acct:" + accountID
	case orgID != "" && email != "":
		identityKey = "claude:org:" + orgID + ":email:" + providerkit.HashEmailForIdentity(email)
	case orgID != "":
		identityKey = "claude:org:" + orgID
	case email != "":
		identityKey = "claude:email:" + providerkit.HashEmailForIdentity(email)
	default:
		return agent.UsageAccountInfo{}, false
	}

	emailRedacted := providerkit.RedactEmail(email)
	displayLabel := providerkit.FirstNonEmpty(orgName, emailRedacted, planTier)
	return agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  displayLabel,
		EmailRedacted: emailRedacted,
		PlanTier:      planTier,
		AuthMode:      authMode,
		OrgName:       orgName,
	}, true
}

func (a *Agent) setUsageAccount(info agent.UsageAccountInfo) {
	cp := info
	a.Mu.Lock()
	a.usageAccount = &cp
	a.Mu.Unlock()
}

func (a *Agent) usageAccountSnapshot() (string, *agent.UsageAccountInfo) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.usageAccount == nil {
		return "", nil
	}
	cp := *a.usageAccount
	return cp.IdentityKey, &cp
}

func (a *Agent) recordInitializeAccount(acct *claudeCodeAccountInfo) {
	info, ok := claudeUsageAccountFromInfo(acct)
	if !ok {
		return
	}
	a.setUsageAccount(info)
	if a.sink != nil {
		a.sink.RecordUsageAccount(info)
	}
}

func (a *Agent) markUsageDedup(key string, totalTokens int64) bool {
	if key == "" {
		return false
	}
	a.usageDedupMu.Lock()
	defer a.usageDedupMu.Unlock()
	if a.usageDedup.Cap() == 0 {
		a.usageDedup = providerkit.NewCappedMap[string, int64](claudeUsageDedupCap)
	}
	if prev, ok := a.usageDedup.Get(key); ok && totalTokens <= prev {
		return false
	}
	a.usageDedup.Set(key, totalTokens)
	return true
}

func (a *Agent) setRateLimitOverage(rateLimitType string, active bool) {
	key := strings.TrimSpace(rateLimitType)
	if key == "" {
		key = "unknown"
	}
	a.Mu.Lock()
	if active {
		if a.activeOverageByTier == nil {
			a.activeOverageByTier = make(map[string]bool)
		}
		a.activeOverageByTier[key] = true
	} else if a.activeOverageByTier != nil {
		delete(a.activeOverageByTier, key)
	}
	a.Mu.Unlock()
}

func (a *Agent) isUsingOverageLocked() bool {
	for _, active := range a.activeOverageByTier {
		if active {
			return true
		}
	}
	return false
}

func (a *Agent) recordClaudeAssistantUsage(sink agent.ProviderServices, env *messageEnvelope, sessionID, parentSessionID, subagentRole string) {
	if sink == nil || env == nil || env.Message.Usage == nil || env.IsSynthetic || env.IsAPIErrorMessage {
		return
	}
	buckets := claudeUsageBuckets(env.Message.Usage)
	totalTokens := buckets.total()
	if totalTokens == 0 {
		return
	}

	a.Mu.Lock()
	fallbackModel := a.model
	fallbackSessionID := a.sessionID
	workingDir := a.workingDir
	var accountIdentityKey string
	if a.usageAccount != nil {
		accountIdentityKey = a.usageAccount.IdentityKey
	}
	isOverage := a.isUsingOverageLocked()
	a.Mu.Unlock()

	if sessionID == "" {
		sessionID = providerkit.FirstNonEmpty(env.usageSessionID(), fallbackSessionID)
	}
	dedupKey := claudeUsageDedupKey(sessionID, env.Message.ID, env.usageRequestID(), env.UUID)
	if !a.markUsageDedup(dedupKey, totalTokens) {
		return
	}

	occurredAt, ok := parseClaudeTimestamp(env.Timestamp)
	if !ok {
		occurredAt = a.Clock().Now().UTC()
	}

	modelID := providerkit.FirstNonEmpty(env.Message.Model, fallbackModel)
	sink.RecordUsage(agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountIdentityKey,
		ModelID:                  modelID,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      buckets.uncachedInput,
		CacheReadTokens:          buckets.cacheRead,
		CacheWriteTokens:         buckets.cacheWrite,
		NonReasoningOutputTokens: buckets.nonReasoningOutput,
		ReasoningTokens:          buckets.reasoning,
		CostUSDMicros:            0,
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
		IsOverage:                isOverage,
		UpdateIfHigher:           true,
	})
}

func (a *Agent) recordClaudeChildAssistantUsage(sink agent.ProviderServices, env *messageEnvelope, childID, spawnSpanID, taskID string) {
	if sink == nil || env == nil || env.Message.Usage == nil {
		return
	}
	parentSessionID := providerkit.FirstNonEmpty(a.nativeTranscriptSession(), env.usageSessionID())
	childSessionID := providerkit.FirstNonEmpty(taskID, spawnSpanID, childID)
	subagentRole := providerkit.FirstNonEmpty(a.tasks.subagentRoleFor(spawnSpanID, taskID), env.TaskDescription)
	a.recordClaudeAssistantUsage(sink, env, childSessionID, parentSessionID, subagentRole)
}

func (a *Agent) recordClaudeRateLimitQuota(rateLimitType, status string, utilization *float64, resetsAtUnix *int64, isUsingOverage bool) {
	if a.sink == nil {
		return
	}
	bucketKey := strings.TrimSpace(rateLimitType)
	if bucketKey == "" {
		bucketKey = "unknown"
	}
	var utilPtr *float64
	if utilization != nil {
		v := max(0.0, *utilization)
		utilPtr = &v
	}
	var resetsAt *time.Time
	if resetsAtUnix != nil && *resetsAtUnix > 0 {
		t := time.Unix(*resetsAtUnix, 0).UTC()
		resetsAt = &t
	}
	obs := agent.UsageQuotaObservation{
		BucketKey:          bucketKey,
		PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
		Label:              claudeQuotaBucketLabel(bucketKey),
		RateLimitType:      bucketKey,
		Utilization:        utilPtr,
		Status:             claudeQuotaStatusFromString(status, utilPtr),
		ResetsAt:           resetsAt,
		IsUsingOverage:     isUsingOverage,
		SourceProvenance:   leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
		WindowDurationSecs: claudeWindowDurationSecs(bucketKey),
		ObservedAt:         a.Clock().Now().UTC(),
	}
	accountIdentityKey, _ := a.usageAccountSnapshot()
	a.sink.RecordUsageQuota(accountIdentityKey, []agent.UsageQuotaObservation{obs})
}

func claudeQuotaStatusFromString(raw string, utilization *float64) leapmuxv1.UsageQuotaStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case contracts.RateLimitStatusAllowed:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	case contracts.RateLimitStatusAllowedWarning, "warning":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	case "rejected", "exceeded", "blocked":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	}
	if utilization != nil {
		return providerkit.UsageQuotaStatusForUtilization(*utilization)
	}
	return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
}

func claudeQuotaBucketLabel(bucketKey string) string {
	switch bucketKey {
	case contracts.RateLimitTypeFiveHour:
		return "5-hour window"
	case contracts.RateLimitTypeSevenDay:
		return "7-day window"
	case "seven_day_opus":
		return "7-day Opus"
	case "seven_day_sonnet":
		return "7-day Sonnet"
	case "seven_day_oauth_apps":
		return "7-day OAuth apps"
	case "seven_day_cowork":
		return "7-day Cowork"
	case "extra_usage":
		return "Extra usage"
	case "spend_cap":
		return "Spend cap"
	case "overage":
		return "Overage"
	default:
		return bucketKey
	}
}

func claudeWindowDurationSecs(bucketKey string) int64 {
	switch bucketKey {
	case contracts.RateLimitTypeFiveHour:
		return 5 * 3600
	case contracts.RateLimitTypeSevenDay, "seven_day_opus", "seven_day_sonnet", "seven_day_oauth_apps", "seven_day_cowork":
		return 7 * 24 * 3600
	default:
		return 0
	}
}

// RefreshUsageQuota queries the live Claude Code process over its control
// channel using `{"subtype":"get_usage"}` and returns parsed rolling-window,
// extra-usage, and spend-cap quota observations.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	if a.IsStopped() {
		return agent.UsageQuotaPollResult{}, errors.New("agent is stopped")
	}
	timeout := a.APITimeout()
	if timeout <= 0 {
		timeout = claudeGetUsageTimeout
	}
	resp, err := a.sendControlAndWait(ctx, `{"subtype":"get_usage"}`, timeout)
	if err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	now := a.Clock().Now().UTC()
	snapshots, parsedAcct, err := parseClaudeGetUsageResponse(resp.RawResponse, now)
	if err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	if parsedAcct != nil {
		a.setUsageAccount(*parsedAcct)
	}
	_, acct := a.usageAccountSnapshot()
	if acct == nil && parsedAcct != nil {
		acct = parsedAcct
	}
	return agent.UsageQuotaPollResult{
		Account:   acct,
		Snapshots: snapshots,
	}, nil
}

type claudeGetUsageWindow struct {
	Utilization *float64        `json:"utilization"`
	PercentUsed *float64        `json:"percent_used"`
	ResetsAt    json.RawMessage `json:"resets_at"`
	ResetsAtCC  json.RawMessage `json:"resetsAt"`
	Status      string          `json:"status"`
	Label       string          `json:"label"`
}

type claudeGetUsageExtra struct {
	IsEnabled       *bool           `json:"is_enabled"`
	Enabled         *bool           `json:"enabled"`
	MonthlyLimit    *float64        `json:"monthly_limit"`
	UsedCredits     *float64        `json:"used_credits"`
	MonthlyLimitUSD *float64        `json:"monthly_limit_usd"`
	UsedUSD         *float64        `json:"used_usd"`
	LimitUSD        *float64        `json:"limit_usd"`
	SpendUSD        *float64        `json:"spend_usd"`
	LimitCents      *float64        `json:"limit_cents"`
	UsedCents       *float64        `json:"used_cents"`
	Utilization     *float64        `json:"utilization"`
	Currency        string          `json:"currency"`
	ResetsAt        json.RawMessage `json:"resets_at"`
	ResetsAtCC      json.RawMessage `json:"resetsAt"`
	ResetsOn        string          `json:"resets_on"`
	Status          string          `json:"status"`
	Label           string          `json:"label"`
	Scope           string          `json:"scope"`
	ID              string          `json:"id"`
}

type claudeGetUsagePayload struct {
	Usage             json.RawMessage        `json:"usage"`
	Data              json.RawMessage        `json:"data"`
	Account           *claudeCodeAccountInfo `json:"account"`
	FiveHour          *claudeGetUsageWindow  `json:"five_hour"`
	FiveHourCC        *claudeGetUsageWindow  `json:"fiveHour"`
	SevenDay          *claudeGetUsageWindow  `json:"seven_day"`
	SevenDayCC        *claudeGetUsageWindow  `json:"sevenDay"`
	Weekly            *claudeGetUsageWindow  `json:"weekly"`
	SevenDayOpus      *claudeGetUsageWindow  `json:"seven_day_opus"`
	SevenDayOpusCC    *claudeGetUsageWindow  `json:"sevenDayOpus"`
	SevenDaySonnet    *claudeGetUsageWindow  `json:"seven_day_sonnet"`
	SevenDaySonnetCC  *claudeGetUsageWindow  `json:"sevenDaySonnet"`
	SevenDayOAuthApps *claudeGetUsageWindow  `json:"seven_day_oauth_apps"`
	SevenDayCowork    *claudeGetUsageWindow  `json:"seven_day_cowork"`
	ExtraUsage        *claudeGetUsageExtra   `json:"extra_usage"`
	ExtraUsageCC      *claudeGetUsageExtra   `json:"extraUsage"`
	SpendCap          *claudeGetUsageExtra   `json:"spend_cap"`
	SpendCapCC        *claudeGetUsageExtra   `json:"spendCap"`
	SpendCaps         []claudeGetUsageExtra  `json:"spend_caps"`
	SpendCapsCC       []claudeGetUsageExtra  `json:"spendCaps"`
}

func parseClaudeGetUsageResponse(raw json.RawMessage, now time.Time) ([]agent.UsageQuotaObservation, *agent.UsageAccountInfo, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil, nil
	}
	var payload claudeGetUsagePayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, nil, fmt.Errorf("parse claude get_usage response: %w", err)
	}

	var acct *agent.UsageAccountInfo
	if info, ok := claudeUsageAccountFromInfo(payload.Account); ok {
		acct = &info
	}

	// Unwrap nested `usage` or `data` objects if the CLI wrapped the detached payload.
	if nested := firstJSONObject(payload.Usage, payload.Data); len(nested) > 0 {
		var inner claudeGetUsagePayload
		if err := json.Unmarshal(nested, &inner); err == nil {
			if acct == nil {
				if info, ok := claudeUsageAccountFromInfo(inner.Account); ok {
					acct = &info
				}
			}
			payload = inner
		}
	}

	var observations []agent.UsageQuotaObservation
	addWindow := func(bucketKey string, w *claudeGetUsageWindow) {
		if w == nil {
			return
		}
		rawUtil := w.Utilization
		if rawUtil == nil {
			rawUtil = w.PercentUsed
		}
		var utilPtr *float64
		if rawUtil != nil {
			v := normalizeClaudeGetUsageUtilization(*rawUtil)
			utilPtr = &v
		}
		resetsAt := parseClaudeResetTime(firstJSONValue(w.ResetsAt, w.ResetsAtCC))
		if utilPtr == nil && resetsAt == nil && strings.TrimSpace(w.Status) == "" {
			return
		}
		label := providerkit.FirstNonEmpty(w.Label, claudeQuotaBucketLabel(bucketKey))
		observations = append(observations, agent.UsageQuotaObservation{
			BucketKey:          bucketKey,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              label,
			RateLimitType:      bucketKey,
			Utilization:        utilPtr,
			Status:             claudeQuotaStatusFromString(w.Status, utilPtr),
			ResetsAt:           resetsAt,
			SourceProvenance:   leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
			WindowDurationSecs: claudeWindowDurationSecs(bucketKey),
			ObservedAt:         now,
		})
	}

	addWindow(contracts.RateLimitTypeFiveHour, cmp.Or(payload.FiveHour, payload.FiveHourCC))
	addWindow(contracts.RateLimitTypeSevenDay, cmp.Or(payload.SevenDay, payload.SevenDayCC, payload.Weekly))
	addWindow("seven_day_opus", cmp.Or(payload.SevenDayOpus, payload.SevenDayOpusCC))
	addWindow("seven_day_sonnet", cmp.Or(payload.SevenDaySonnet, payload.SevenDaySonnetCC))
	addWindow("seven_day_oauth_apps", payload.SevenDayOAuthApps)
	addWindow("seven_day_cowork", payload.SevenDayCowork)

	addSpend := func(defaultKey string, extra *claudeGetUsageExtra) {
		if extra == nil {
			return
		}
		if obs, ok := buildClaudeSpendObservation(defaultKey, extra, now); ok {
			observations = append(observations, obs)
		}
	}
	addSpend("extra_usage", cmp.Or(payload.ExtraUsage, payload.ExtraUsageCC))
	addSpend("spend_cap", cmp.Or(payload.SpendCap, payload.SpendCapCC))
	for i, capItem := range append(slices.Clone(payload.SpendCaps), payload.SpendCapsCC...) {
		item := capItem
		key := "spend_cap"
		if suffix := providerkit.FirstNonEmpty(item.ID, item.Scope); suffix != "" {
			key = "spend_cap:" + suffix
		} else if i > 0 {
			key = fmt.Sprintf("spend_cap:%d", i+1)
		}
		addSpend(key, &item)
	}

	return observations, acct, nil
}

func buildClaudeSpendObservation(bucketKey string, extra *claudeGetUsageExtra, now time.Time) (agent.UsageQuotaObservation, bool) {
	if extra.IsEnabled != nil && !*extra.IsEnabled {
		return agent.UsageQuotaObservation{}, false
	}
	if extra.Enabled != nil && !*extra.Enabled {
		return agent.UsageQuotaObservation{}, false
	}

	var usedMicros, limitMicros int64
	switch {
	case extra.UsedUSD != nil || extra.LimitUSD != nil || extra.MonthlyLimitUSD != nil || extra.SpendUSD != nil:
		if extra.UsedUSD != nil {
			usedMicros = dollarsToMicros(*extra.UsedUSD)
		} else if extra.SpendUSD != nil {
			usedMicros = dollarsToMicros(*extra.SpendUSD)
		}
		if extra.MonthlyLimitUSD != nil {
			limitMicros = dollarsToMicros(*extra.MonthlyLimitUSD)
		} else if extra.LimitUSD != nil {
			limitMicros = dollarsToMicros(*extra.LimitUSD)
		}
	case extra.UsedCents != nil || extra.LimitCents != nil:
		if extra.UsedCents != nil {
			usedMicros = centsToMicros(*extra.UsedCents)
		}
		if extra.LimitCents != nil {
			limitMicros = centsToMicros(*extra.LimitCents)
		}
	default:
		// Anthropic's /api/oauth/usage reports extra_usage.used_credits and
		// extra_usage.monthly_limit in cents (e.g. 5000 = $50.00).
		if extra.UsedCredits != nil {
			usedMicros = centsToMicros(*extra.UsedCredits)
		}
		if extra.MonthlyLimit != nil {
			limitMicros = centsToMicros(*extra.MonthlyLimit)
		}
	}

	var utilPtr *float64
	if extra.Utilization != nil {
		v := normalizeClaudeGetUsageUtilization(*extra.Utilization)
		utilPtr = &v
	} else if limitMicros > 0 {
		v := max(0.0, float64(usedMicros)/float64(limitMicros))
		utilPtr = &v
	}

	if usedMicros == 0 && limitMicros == 0 && utilPtr == nil {
		return agent.UsageQuotaObservation{}, false
	}

	currency := strings.ToUpper(providerkit.FirstNonEmpty(extra.Currency, "USD"))
	label := providerkit.FirstNonEmpty(extra.Label, claudeQuotaBucketLabel(bucketKey))
	return agent.UsageQuotaObservation{
		BucketKey:         bucketKey,
		PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
		Label:             label,
		RateLimitType:     bucketKey,
		Utilization:       utilPtr,
		AmountUsedMicros:  usedMicros,
		AmountLimitMicros: limitMicros,
		AmountCurrency:    currency,
		Status:            claudeQuotaStatusFromString(extra.Status, utilPtr),
		ResetsAt:          parseClaudeResetTime(firstJSONValue(extra.ResetsAt, extra.ResetsAtCC)),
		ResetsOn:          strings.TrimSpace(extra.ResetsOn),
		SourceProvenance:  leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
		ObservedAt:        now,
	}, true
}

func dollarsToMicros(v float64) int64 {
	return providerkit.FloatToMicros(v)
}

func centsToMicros(v float64) int64 {
	return providerkit.FloatToMicros(v / 100.0)
}

func normalizeClaudeGetUsageUtilization(v float64) float64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v > 1.0 {
		return v / 100.0
	}
	return v
}

func firstJSONValue(values ...json.RawMessage) json.RawMessage {
	for _, v := range values {
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return trimmed
		}
	}
	return nil
}

func firstJSONObject(values ...json.RawMessage) json.RawMessage {
	for _, v := range values {
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			return trimmed
		}
	}
	return nil
}

func parseClaudeResetTime(raw json.RawMessage) *time.Time {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			if t, ok := parseClaudeTimestamp(s); ok {
				return &t
			}
		}
		return nil
	}
	var num float64
	if err := json.Unmarshal(trimmed, &num); err == nil && num > 0 && !math.IsNaN(num) && !math.IsInf(num, 0) {
		// Millisecond timestamps exceed 1e12; seconds are below.
		if num >= 1e12 {
			t := time.UnixMilli(int64(num)).UTC()
			return &t
		}
		t := time.Unix(int64(num), 0).UTC()
		return &t
	}
	return nil
}

func parseClaudeTimestamp(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil && sec > 0 {
		if sec >= 1e12 {
			return time.UnixMilli(sec).UTC(), true
		}
		return time.Unix(sec, 0).UTC(), true
	}
	return time.Time{}, false
}

// PollUsageQuota runs read-only `claude auth status --json` via
// providerkit.RunCLI to discover authenticated account metadata without
// prompting macOS Keychain. Missing binaries and unauthenticated installs skip
// cleanly with an empty result and nil error.
func (claudeProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	locator := claudeLocator
	if q.RuntimeLocator != nil {
		locator = *q.RuntimeLocator
	}
	var envFn func([]string) []string
	if q.EnvEntries != nil {
		envEntries := q.Environ()
		envFn = func([]string) []string {
			return providerkit.FinalizeAgentEnv(envEntries, agent.Options{})
		}
	}
	out, err := providerkit.RunCLI(ctx, providerkit.CLIRun{
		Locator:      locator,
		Label:        "Claude Code",
		Shell:        q.Shell,
		LoginShell:   q.LoginShell,
		WorkingDir:   q.WorkingDir,
		StripEnvKeys: []string{"CLAUDECODE"},
		SetEnv:       []string{claudeDisableAutoUpdaterEnv},
		Env:          envFn,
		Args:         []string{"auth", "status", "--json"},
		Timeout:      claudeAuthStatusTimeout,
		MaxOutput:    claudeAuthStatusMaxOutput,
	})
	if err != nil {
		if ctx.Err() != nil {
			return agent.UsageQuotaPollResult{}, ctx.Err()
		}
		return agent.UsageQuotaPollResult{}, nil
	}
	acct, ok := parseClaudeAuthStatusJSON(out)
	if !ok {
		return agent.UsageQuotaPollResult{}, nil
	}
	return agent.UsageQuotaPollResult{Account: &acct}, nil
}

func parseClaudeAuthStatusJSON(raw []byte) (agent.UsageAccountInfo, bool) {
	trimmed := bytes.TrimSpace(raw)
	if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
		trimmed = trimmed[idx:]
	}
	if len(trimmed) == 0 {
		return agent.UsageAccountInfo{}, false
	}
	var payload struct {
		LoggedIn      *bool `json:"loggedIn"`
		Authenticated *bool `json:"authenticated"`
		claudeCodeAccountInfo
		Account *claudeCodeAccountInfo `json:"account"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return agent.UsageAccountInfo{}, false
	}
	if payload.LoggedIn != nil && !*payload.LoggedIn {
		return agent.UsageAccountInfo{}, false
	}
	if payload.Authenticated != nil && !*payload.Authenticated {
		return agent.UsageAccountInfo{}, false
	}
	if info, ok := claudeUsageAccountFromInfo(&payload.claudeCodeAccountInfo); ok {
		return info, true
	}
	return claudeUsageAccountFromInfo(payload.Account)
}

type claudeScanTarget struct {
	path            string
	sessionID       string
	parentSessionID string
	parentPath      string
}

type claudeSessionMeta struct {
	accountIdentityKey string
	workingDir         string
}

type claudeScanLine struct {
	Type              string `json:"type"`
	UUID              string `json:"uuid"`
	RequestID         string `json:"requestId"`
	RequestIDSnake    string `json:"request_id"`
	SessionID         string `json:"sessionId"`
	SessionIDSnake    string `json:"session_id"`
	AgentID           string `json:"agentId"`
	AgentIDSnake      string `json:"agent_id"`
	AgentType         string `json:"agentType"`
	AgentTypeSnake    string `json:"agent_type"`
	SubagentType      string `json:"subagent_type"`
	SubagentTypeCamel string `json:"subagentType"`
	AgentName         string `json:"agentName"`
	Slug              string `json:"slug"`
	Cwd               string `json:"cwd"`
	Timestamp         string `json:"timestamp"`
	IsSidechain       bool   `json:"isSidechain"`
	IsSynthetic       bool   `json:"isSynthetic"`
	IsAPIErrorMessage bool   `json:"is_api_error_message"`
	Message           struct {
		ID    string              `json:"id"`
		Model string              `json:"model"`
		Usage *claudeMessageUsage `json:"usage"`
	} `json:"message"`
	// Session-owner account fields (inline or nested).
	claudeCodeAccountInfo
	Account *claudeCodeAccountInfo `json:"account"`
	Owner   *claudeCodeAccountInfo `json:"owner"`
}

func (l *claudeScanLine) sessionOwnerAccount() (agent.UsageAccountInfo, bool) {
	if info, ok := claudeUsageAccountFromInfo(&l.claudeCodeAccountInfo); ok {
		return info, true
	}
	if info, ok := claudeUsageAccountFromInfo(l.Account); ok {
		return info, true
	}
	return claudeUsageAccountFromInfo(l.Owner)
}

// ScanUsageHistory incrementally walks Claude Code transcripts under
// `<claudeConfigDir>/projects/*/*.jsonl` and `<claudeConfigDir>/projects/*/*/subagents/*.jsonl`
// using byte-offset + FileGuardHash cursors, deduplicating multi-block assistant
// rows by (message.id, requestId) and reading `session-owner` metadata.
func (claudeProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	configDir := claudeConfigDir(q.StoredSessionQuery())
	if configDir == "" {
		return agent.UsageScanResult{}, nil
	}
	projectsDir := filepath.Join(configDir, claudeProjectsDirName)
	targets, err := collectClaudeUsageScanTargets(projectsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.UsageScanResult{}, nil
		}
		return agent.UsageScanResult{}, err
	}

	var result agent.UsageScanResult
	parentMeta := make(map[string]claudeSessionMeta)
	emittedAccounts := make(map[string]struct{})
	seenDedup := make(map[string]int64)

	recordAccount := func(info agent.UsageAccountInfo) error {
		if info.IdentityKey == "" || emitAccount == nil {
			return nil
		}
		if _, exists := emittedAccounts[info.IdentityKey]; exists {
			return nil
		}
		emittedAccounts[info.IdentityKey] = struct{}{}
		return emitAccount(info)
	}

	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		cursor, updated, meta, scanErr := scanClaudeTranscriptFile(ctx, target, q, parentMeta, seenDedup, emit, recordAccount)
		if target.parentSessionID == "" && updated {
			parentMeta[target.path] = meta
		}
		if updated {
			result.UpdatedCursors = append(result.UpdatedCursors, cursor)
		}
		if scanErr != nil {
			return result, scanErr
		}
	}
	return result, nil
}

func collectClaudeUsageScanTargets(projectsDir string) ([]claudeScanTarget, error) {
	projectEntries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil, err
	}
	var roots []claudeScanTarget
	var subagents []claudeScanTarget
	for _, projectEntry := range projectEntries {
		if !projectEntry.IsDir() {
			continue
		}
		projPath := filepath.Join(projectsDir, projectEntry.Name())
		entries, err := os.ReadDir(projPath)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if isClaudeTranscript(entry) {
				roots = append(roots, claudeScanTarget{
					path:      filepath.Join(projPath, entry.Name()),
					sessionID: strings.TrimSuffix(entry.Name(), ".jsonl"),
				})
				continue
			}
			if !entry.IsDir() {
				continue
			}
			parentSessionID := entry.Name()
			subDir := filepath.Join(projPath, parentSessionID, "subagents")
			subEntries, err := os.ReadDir(subDir)
			if err != nil {
				continue
			}
			for _, subEntry := range subEntries {
				if !isClaudeTranscript(subEntry) {
					continue
				}
				subagents = append(subagents, claudeScanTarget{
					path:            filepath.Join(subDir, subEntry.Name()),
					sessionID:       strings.TrimSuffix(subEntry.Name(), ".jsonl"),
					parentSessionID: parentSessionID,
					parentPath:      filepath.Join(projPath, parentSessionID+".jsonl"),
				})
			}
		}
	}
	slices.SortFunc(roots, func(a, b claudeScanTarget) int { return strings.Compare(a.path, b.path) })
	slices.SortFunc(subagents, func(a, b claudeScanTarget) int { return strings.Compare(a.path, b.path) })
	return append(roots, subagents...), nil
}

func scanClaudeTranscriptFile(
	ctx context.Context,
	target claudeScanTarget,
	q agent.UsageScanQuery,
	parentMeta map[string]claudeSessionMeta,
	seenDedup map[string]int64,
	emit func(agent.UsageRecord) error,
	recordAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanCursor, bool, claudeSessionMeta, error) {
	info, err := os.Stat(target.path)
	if err != nil || !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, claudeSessionMeta{}, nil
	}
	size := info.Size()
	mtimeNS := info.ModTime().UTC().UnixNano()

	prev, hasPrev := q.Cursors[target.path]
	if hasPrev && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		return agent.UsageScanCursor{}, false, claudeSessionMeta{}, nil
	}

	guardHash, err := providerkit.FileGuardHash(target.path)
	if err != nil {
		return agent.UsageScanCursor{}, false, claudeSessionMeta{}, nil
	}
	if hasPrev && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash == guardHash {
		return agent.UsageScanCursor{}, false, claudeSessionMeta{}, nil
	}

	offset := resolveClaudeResumeOffset(target.path, size, guardHash, prev, hasPrev)

	f, _, err := regularfile.Open(target.path)
	if err != nil {
		return agent.UsageScanCursor{}, false, claudeSessionMeta{}, nil
	}
	defer func() { _ = f.Close() }()

	var meta claudeSessionMeta
	if target.parentSessionID != "" {
		parentKey := target.parentPath
		if cached, ok := parentMeta[parentKey]; ok {
			meta = cached
		} else if parentKey != "" {
			headMeta, headAcct := loadClaudeParentHeadMetadata(parentKey)
			parentMeta[parentKey] = headMeta
			meta = headMeta
			if headAcct != nil {
				if err := recordAccount(*headAcct); err != nil {
					return agent.UsageScanCursor{}, false, meta, err
				}
			}
		}
	}
	var fileSubagentRole string

	// When resuming mid-file, peek the head for session-owner and cwd metadata
	// without re-emitting any records before offset.
	if offset > 0 {
		headMeta, headRole, headAcct := readClaudeHeadMetadata(f)
		if headMeta.workingDir != "" {
			meta.workingDir = headMeta.workingDir
		}
		if headMeta.accountIdentityKey != "" {
			meta.accountIdentityKey = headMeta.accountIdentityKey
		}
		if headRole != "" {
			fileSubagentRole = headRole
		}
		if headAcct != nil {
			if err := recordAccount(*headAcct); err != nil {
				return agent.UsageScanCursor{}, false, meta, err
			}
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, meta, nil
		}
	}

	reader := bufio.NewReader(f)
	pos := offset
	fallbackTime := info.ModTime().UTC()
	if fallbackTime.IsZero() {
		fallbackTime = q.Now()
	}

	for {
		if err := ctx.Err(); err != nil {
			posHash := guardHash
			if pos < size {
				if h, hErr := providerkit.FileGuardHashPrefix(target.path, pos); hErr == nil {
					posHash = h
				}
			}
			return agent.UsageScanCursor{
				SourcePath:  target.path,
				ByteOffset:  pos,
				FileMtimeNS: mtimeNS,
				GuardHash:   posHash,
			}, pos != prev.ByteOffset || !hasPrev, meta, err
		}

		rawLine, readErr := reader.ReadBytes('\n')
		if len(rawLine) == 0 {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if readErr != nil {
				return agent.UsageScanCursor{}, false, meta, nil
			}
			continue
		}

		endedWithNewline := rawLine[len(rawLine)-1] == '\n'
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			pos += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		var line claudeScanLine
		if unmarshalErr := json.Unmarshal(trimmed, &line); unmarshalErr != nil {
			// Leave an incomplete trailing line without newline unconsumed so
			// the next scan parses it once the writer finishes flushing.
			if !endedWithNewline && errors.Is(readErr, io.EOF) {
				break
			}
			pos += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}
		pos += int64(len(rawLine))

		if line.Cwd != "" {
			meta.workingDir = line.Cwd
		}
		if role := providerkit.FirstNonEmpty(line.SubagentType, line.SubagentTypeCamel, line.AgentType, line.AgentTypeSnake, line.AgentName, line.Slug); role != "" {
			fileSubagentRole = role
		}

		if line.Type == "session-owner" {
			if acctInfo, ok := line.sessionOwnerAccount(); ok {
				meta.accountIdentityKey = acctInfo.IdentityKey
				if err := recordAccount(acctInfo); err != nil {
					return agent.UsageScanCursor{}, false, meta, err
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		if line.Type == claudeMsgTypeAssistant && line.Message.Usage != nil && !line.IsSynthetic && !line.IsAPIErrorMessage {
			buckets := claudeUsageBuckets(line.Message.Usage)
			totalTokens := buckets.total()
			if totalTokens > 0 && emit != nil {
				agentSessionID, parentSessionID := resolveClaudeScanSessionIDs(target, &line)
				dedupSessionID := providerkit.FirstNonEmpty(agentSessionID, target.sessionID)
				dedupKey := claudeUsageDedupKey(dedupSessionID, line.Message.ID, providerkit.FirstNonEmpty(line.RequestID, line.RequestIDSnake), line.UUID)
				if dedupKey != "" {
					if prevTotal, dup := seenDedup[dedupKey]; !dup || totalTokens > prevTotal {
						seenDedup[dedupKey] = totalTokens
						occurredAt, ok := parseClaudeTimestamp(line.Timestamp)
						if !ok {
							occurredAt = fallbackTime
						}
						subagentRole := ""
						if parentSessionID != "" {
							subagentRole = fileSubagentRole
						}
						if err := emit(agent.UsageRecord{
							DedupKey:                 dedupKey,
							AgentSessionID:           agentSessionID,
							ParentSessionID:          parentSessionID,
							SubagentRole:             subagentRole,
							AccountIdentityKey:       meta.accountIdentityKey,
							ModelID:                  strings.TrimSpace(line.Message.Model),
							WorkingDir:               meta.workingDir,
							OccurredAt:               occurredAt,
							UncachedInputTokens:      buckets.uncachedInput,
							CacheReadTokens:          buckets.cacheRead,
							CacheWriteTokens:         buckets.cacheWrite,
							NonReasoningOutputTokens: buckets.nonReasoningOutput,
							ReasoningTokens:          buckets.reasoning,
							CostUSDMicros:            0,
							CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
							UpdateIfHigher:           true,
						}); err != nil {
							return agent.UsageScanCursor{}, false, meta, err
						}
					}
				}
			}
		}

		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			break
		}
	}

	finalHash := guardHash
	if pos < size {
		if h, hErr := providerkit.FileGuardHashPrefix(target.path, pos); hErr == nil {
			finalHash = h
		}
	}
	return agent.UsageScanCursor{
		SourcePath:  target.path,
		ByteOffset:  pos,
		FileMtimeNS: mtimeNS,
		GuardHash:   finalHash,
	}, true, meta, nil
}

func resolveClaudeScanSessionIDs(target claudeScanTarget, line *claudeScanLine) (agentSessionID, parentSessionID string) {
	lineSessionID := providerkit.FirstNonEmpty(line.SessionID, line.SessionIDSnake)
	lineAgentID := providerkit.FirstNonEmpty(line.AgentID, line.AgentIDSnake)
	if target.parentSessionID != "" {
		parent := target.parentSessionID
		if lineSessionID != "" && lineSessionID != target.sessionID && lineSessionID != lineAgentID {
			parent = lineSessionID
		}
		agentSess := providerkit.FirstNonEmpty(lineAgentID, target.sessionID)
		return agentSess, parent
	}
	if line.IsSidechain && lineSessionID != "" && lineSessionID != target.sessionID {
		return providerkit.FirstNonEmpty(lineAgentID, target.sessionID), lineSessionID
	}
	return providerkit.FirstNonEmpty(lineSessionID, target.sessionID), ""
}

// resolveClaudeResumeOffset determines whether a file can safely resume from
// prev.ByteOffset or must reset to 0 after truncation or rewrite.
func resolveClaudeResumeOffset(path string, size int64, guardHash string, prev agent.UsageScanCursor, hasPrev bool) int64 {
	if !hasPrev || prev.ByteOffset <= 0 || prev.ByteOffset > size {
		return 0
	}
	if prev.GuardHash == "" {
		return prev.ByteOffset
	}
	if providerkit.FileGuardMatches(path, prev.ByteOffset, prev.GuardHash, guardHash) {
		return prev.ByteOffset
	}
	return 0
}

func loadClaudeParentHeadMetadata(parentPath string) (claudeSessionMeta, *agent.UsageAccountInfo) {
	pf, _, err := regularfile.Open(parentPath)
	if err != nil {
		return claudeSessionMeta{}, nil
	}
	defer func() { _ = pf.Close() }()
	meta, _, acct := readClaudeHeadMetadata(pf)
	return meta, acct
}

func readClaudeHeadMetadata(f *os.File) (claudeSessionMeta, string, *agent.UsageAccountInfo) {
	var meta claudeSessionMeta
	var subagentRole string
	var acct *agent.UsageAccountInfo
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return meta, "", nil
	}
	reader := bufio.NewReader(io.LimitReader(f, claudeHeadMetadataBytes))
	for {
		rawLine, err := reader.ReadBytes('\n')
		if len(rawLine) > 0 {
			trimmed := bytes.TrimSpace(rawLine)
			var line claudeScanLine
			if len(trimmed) > 0 && json.Unmarshal(trimmed, &line) == nil {
				if meta.workingDir == "" && line.Cwd != "" {
					meta.workingDir = line.Cwd
				}
				if subagentRole == "" {
					subagentRole = providerkit.FirstNonEmpty(line.SubagentType, line.SubagentTypeCamel, line.AgentType, line.AgentTypeSnake, line.AgentName, line.Slug)
				}
				if line.Type == "session-owner" {
					if info, ok := line.sessionOwnerAccount(); ok {
						meta.accountIdentityKey = info.IdentityKey
						cp := info
						acct = &cp
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return meta, subagentRole, acct
}
