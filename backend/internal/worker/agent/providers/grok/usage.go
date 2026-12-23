package grok

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	// grokAccountUsageMethod is the ACP extension method for reading live xAI
	// account quota and balance information.
	grokAccountUsageMethod = "x.ai/account/usage"
	// grokAccountUsageUnderscoreMethod is the leading-underscore fallback when a
	// Grok Build daemon registers extension methods under `_x.ai/`.
	grokAccountUsageUnderscoreMethod = "_x.ai/account/usage"

	// grokCostTicksPerMicro converts xAI costUsdTicks (1e-10 USD) to USD micros (1e-6 USD).
	grokCostTicksPerMicro = 10000

	grokQuotaCLITimeout   = 15 * time.Second
	grokQuotaCLIMaxOutput = 1 << 20
	grokJSONLMaxLineBytes = 16 << 20
	grokGuardPrefixBytes  = 4096
)

var _ agent.LiveQuotaRefresher = (*Agent)(nil)

// grokTokenUsage holds token and cost metrics from either a top-level PromptUsage
// object or one per-model entry in modelUsage.
type grokTokenUsage struct {
	InputTokens               *int64 `json:"inputTokens"`
	InputTokensSnake          *int64 `json:"input_tokens"`
	PromptTokens              *int64 `json:"promptTokens"`
	PromptTokensSnake         *int64 `json:"prompt_tokens"`
	OutputTokens              *int64 `json:"outputTokens"`
	OutputTokensSnake         *int64 `json:"output_tokens"`
	CompletionTokens          *int64 `json:"completionTokens"`
	CompletionTokensSnake     *int64 `json:"completion_tokens"`
	CacheReadTokens           *int64 `json:"cacheReadTokens"`
	CacheReadTokensSnake      *int64 `json:"cache_read_tokens"`
	CacheReadInputTokens      *int64 `json:"cacheReadInputTokens"`
	CacheReadInputTokensSnake *int64 `json:"cache_read_input_tokens"`
	CachedPromptTokens        *int64 `json:"cachedPromptTokens"`
	CachedPromptTokensSnake   *int64 `json:"cached_prompt_tokens"`
	CachedInputTokens         *int64 `json:"cachedInputTokens"`
	CachedInputTokensSnake    *int64 `json:"cached_input_tokens"`
	CacheWriteTokens          *int64 `json:"cacheWriteTokens"`
	CacheWriteTokensSnake     *int64 `json:"cache_write_tokens"`
	CacheCreationTokens       *int64 `json:"cacheCreationTokens"`
	CacheCreationTokensSnake  *int64 `json:"cache_creation_tokens"`
	CacheCreationInputTokens  *int64 `json:"cacheCreationInputTokens"`
	CacheCreationInputSnake   *int64 `json:"cache_creation_input_tokens"`
	ReasoningTokens           *int64 `json:"reasoningTokens"`
	ReasoningTokensSnake      *int64 `json:"reasoning_tokens"`
	ThinkingTokens            *int64 `json:"thinkingTokens"`
	ThinkingTokensSnake       *int64 `json:"thinking_tokens"`

	CostUSDTicks           *int64   `json:"costUsdTicks"`
	CostUSDTicksSnake      *int64   `json:"cost_usd_ticks"`
	TotalCostUSDTicks      *int64   `json:"totalCostUsdTicks"`
	TotalCostUSDTicksSnake *int64   `json:"total_cost_usd_ticks"`
	CostUSD                *float64 `json:"costUsd"`
	CostUSDSnake           *float64 `json:"cost_usd"`
	TotalCostUSD           *float64 `json:"totalCostUsd"`
	TotalCostUSDSnake      *float64 `json:"total_cost_usd"`

	Model        string `json:"model"`
	ModelID      string `json:"modelId"`
	ModelIDSnake string `json:"model_id"`
}

// grokPromptUsage decodes Grok's `_meta.usage` payload on a session/prompt response.
type grokPromptUsage struct {
	grokTokenUsage
	ModelUsage      map[string]grokTokenUsage `json:"modelUsage"`
	ModelUsageSnake map[string]grokTokenUsage `json:"model_usage"`
}

func firstNonNilInt64(vals ...*int64) (int64, bool) {
	for _, v := range vals {
		if v != nil {
			return *v, true
		}
	}
	return 0, false
}

func firstNonNilFloat64(vals ...*float64) (float64, bool) {
	for _, v := range vals {
		if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
			return *v, true
		}
	}
	return 0, false
}

func (u grokTokenUsage) toRecord(
	dedupKey, sessionID, parentSessionID, subagentRole, modelID, workingDir string,
	occurredAt time.Time,
) (agent.UsageRecord, bool) {
	cacheRead, _ := firstNonNilInt64(
		u.CacheReadTokens, u.CacheReadTokensSnake,
		u.CacheReadInputTokens, u.CacheReadInputTokensSnake,
		u.CachedPromptTokens, u.CachedPromptTokensSnake,
		u.CachedInputTokens, u.CachedInputTokensSnake,
	)
	cacheWrite, _ := firstNonNilInt64(
		u.CacheWriteTokens, u.CacheWriteTokensSnake,
		u.CacheCreationTokens, u.CacheCreationTokensSnake,
		u.CacheCreationInputTokens, u.CacheCreationInputSnake,
	)
	var uncachedInput int64
	if input, ok := firstNonNilInt64(u.InputTokens, u.InputTokensSnake); ok {
		uncachedInput = max(0, input)
	} else if prompt, ok := firstNonNilInt64(u.PromptTokens, u.PromptTokensSnake); ok {
		uncachedInput = providerkit.NormalizeCacheInclusiveInput(prompt, cacheRead, cacheWrite)
	}
	// Grok's outputTokens is reasoning-exclusive, so output and reasoning are additive.
	output, _ := firstNonNilInt64(u.OutputTokens, u.OutputTokensSnake, u.CompletionTokens, u.CompletionTokensSnake)
	reasoning, _ := firstNonNilInt64(u.ReasoningTokens, u.ReasoningTokensSnake, u.ThinkingTokens, u.ThinkingTokensSnake)

	var costMicros int64
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if ticks, ok := firstNonNilInt64(u.CostUSDTicks, u.CostUSDTicksSnake, u.TotalCostUSDTicks, u.TotalCostUSDTicksSnake); ok && ticks > 0 {
		costMicros = ticks / grokCostTicksPerMicro
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	} else if usd, ok := firstNonNilFloat64(u.CostUSD, u.CostUSDSnake, u.TotalCostUSD, u.TotalCostUSDSnake); ok && usd > 0 {
		costMicros = providerkit.FloatToMicros(usd)
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}

	resolvedModel := cmp.Or(strings.TrimSpace(modelID), strings.TrimSpace(u.Model), strings.TrimSpace(u.ModelID), strings.TrimSpace(u.ModelIDSnake))
	rec := agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		ModelID:                  resolvedModel,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          max(0, cacheRead),
		CacheWriteTokens:         max(0, cacheWrite),
		NonReasoningOutputTokens: max(0, output),
		ReasoningTokens:          max(0, reasoning),
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
	}
	if rec.TotalTokens() == 0 && rec.CostUSDMicros == 0 {
		return agent.UsageRecord{}, false
	}
	return rec, true
}

func (u grokPromptUsage) modelBreakdown() map[string]grokTokenUsage {
	if len(u.ModelUsage) > 0 {
		return u.ModelUsage
	}
	return u.ModelUsageSnake
}

// buildGrokUsageRecords converts one PromptUsage object into one or more
// deduplicated UsageRecord entries and returns the turn's reported cost micros.
func buildGrokUsageRecords(
	usage grokPromptUsage,
	sessionID, parentSessionID, subagentRole, requestID, defaultModel, workingDir string,
	occurredAt time.Time,
) ([]agent.UsageRecord, int64) {
	if sessionID == "" || requestID == "" {
		return nil, 0
	}
	baseDedup := sessionID + ":" + requestID
	breakdown := usage.modelBreakdown()
	if len(breakdown) > 0 {
		models := slices.Sorted(maps.Keys(breakdown))
		records := make([]agent.UsageRecord, 0, len(models))
		var sumCost int64
		for _, modelID := range models {
			entry := breakdown[modelID]
			key := baseDedup
			if len(models) > 1 {
				key = baseDedup + ":" + modelID
			}
			rec, ok := entry.toRecord(key, sessionID, parentSessionID, subagentRole, modelID, workingDir, occurredAt)
			if !ok {
				continue
			}
			records = append(records, rec)
			sumCost += rec.CostUSDMicros
		}
		if len(records) > 0 {
			turnCost := sumCost
			if ticks, ok := firstNonNilInt64(usage.CostUSDTicks, usage.CostUSDTicksSnake, usage.TotalCostUSDTicks, usage.TotalCostUSDTicksSnake); ok && ticks > 0 {
				turnCost = ticks / grokCostTicksPerMicro
			} else if usd, ok := firstNonNilFloat64(usage.CostUSD, usage.CostUSDSnake, usage.TotalCostUSD, usage.TotalCostUSDSnake); ok && usd > 0 {
				turnCost = providerkit.FloatToMicros(usd)
			}
			return records, turnCost
		}
	}
	rec, ok := usage.toRecord(baseDedup, sessionID, parentSessionID, subagentRole, defaultModel, workingDir, occurredAt)
	if !ok {
		return nil, 0
	}
	return []agent.UsageRecord{rec}, rec.CostUSDMicros
}

// decodeGrokPromptMetaUsage defensively extracts `_meta.usage` from a raw ACP
// session/prompt response, ignoring absent or non-object `_meta` values.
func decodeGrokPromptMetaUsage(response json.RawMessage) (grokPromptUsage, bool) {
	trimmed := bytes.TrimSpace(response)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return grokPromptUsage{}, false
	}
	var env struct {
		Meta json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return grokPromptUsage{}, false
	}
	metaRaw := bytes.TrimSpace(env.Meta)
	if len(metaRaw) == 0 || metaRaw[0] != '{' {
		return grokPromptUsage{}, false
	}
	var meta struct {
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(metaRaw, &meta) != nil {
		return grokPromptUsage{}, false
	}
	usageRaw := bytes.TrimSpace(meta.Usage)
	if len(usageRaw) == 0 || usageRaw[0] != '{' {
		return grokPromptUsage{}, false
	}
	var usage grokPromptUsage
	if json.Unmarshal(usageRaw, &usage) != nil {
		return grokPromptUsage{}, false
	}
	return usage, true
}

// recordPromptUsage runs from Hooks.PromptEnded (under Base.sessionMu.RLock).
// It reads only RLock-safe Base getters and never holds stateMu across Base or
// Sink calls.
func (a *Agent) recordPromptUsage(outcome acp.PromptOutcome) {
	usage, ok := decodeGrokPromptMetaUsage(outcome.Response)
	if !ok {
		return
	}
	sessionID := a.CurrentSessionID()
	if sessionID == "" {
		return
	}
	records, turnCostMicros := buildGrokUsageRecords(
		usage,
		sessionID,
		"",
		"",
		strings.TrimSpace(outcome.RequestID),
		a.CurrentModel(),
		a.WorkingDir(),
		a.Clock().Now().UTC(),
	)
	for _, rec := range records {
		a.Sink().RecordUsage(rec)
	}
	if turnCostMicros > 0 {
		a.stateMu.Lock()
		a.turns.totalCostUSDMicros += turnCostMicros
		totalCostMicros := a.turns.totalCostUSDMicros
		a.stateMu.Unlock()
		a.Sink().BroadcastSessionInfo(map[string]any{
			contracts.SessionInfoKeyTotalCostUsd: float64(totalCostMicros) / 1e6,
		})
	}
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by calling Grok's
// `x.ai/account/usage` ACP extension method.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	raw, err := a.SendRequestContext(ctx, grokAccountUsageMethod, json.RawMessage(`{}`), a.APITimeout())
	if err != nil && providerkit.HasJSONRPCErrorCode(err, -32601) {
		raw, err = a.SendRequestContext(ctx, grokAccountUsageUnderscoreMethod, json.RawMessage(`{}`), a.APITimeout())
	}
	if err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	return parseGrokAccountUsage(raw, a.Clock().Now().UTC(), leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC)
}

// PollUsageQuota implements agent.Provider.PollUsageQuota by running
// `grok usage --json` through providerkit.RunCLI when no live session is active.
func (p grokProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	loc := Registration().Locator
	if p.locator != nil {
		loc = *p.locator
	}
	if q.RuntimeLocator != nil {
		loc = *q.RuntimeLocator
	}
	run := providerkit.CLIRun{
		Locator:    loc,
		Label:      "Grok Build",
		Shell:      q.Shell,
		LoginShell: q.LoginShell,
		Args:       []string{"usage", "--json"},
		WorkingDir: q.WorkingDir,
		Timeout:    grokQuotaCLITimeout,
		MaxOutput:  grokQuotaCLIMaxOutput,
	}
	if q.EnvEntries != nil {
		extra := q.Environ()
		run.Env = func(env []string) []string {
			return append(env, extra...)
		}
	}
	out, err := providerkit.RunCLI(ctx, run)
	if err != nil {
		if errors.Is(err, shellwrap.ErrNoCandidate) || errors.Is(err, launch.ErrProviderMissing) {
			return agent.UsageQuotaPollResult{}, nil
		}
		return agent.UsageQuotaPollResult{}, err
	}
	return parseGrokAccountUsage(out, time.Now().UTC(), leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP)
}

type grokAccountUsageWindow struct {
	Key                string   `json:"key"`
	Type               string   `json:"type"`
	RateLimitType      string   `json:"rateLimitType"`
	RateLimitTypeSnake string   `json:"rate_limit_type"`
	Label              string   `json:"label"`
	Utilization        *float64 `json:"utilization"`
	PercentUsed        *float64 `json:"percentUsed"`
	PercentUsedSnake   *float64 `json:"percent_used"`
	UsedPercent        *float64 `json:"usedPercent"`
	UsedPercentSnake   *float64 `json:"used_percent"`
	RemainingPercent   *float64 `json:"remainingPercent"`
	RemainingSnake     *float64 `json:"remaining_percent"`
	Used               *float64 `json:"used"`
	Limit              *float64 `json:"limit"`
	Status             string   `json:"status"`
	ResetsAt           any      `json:"resetsAt"`
	ResetsAtSnake      any      `json:"resets_at"`
	WindowSecs         int64    `json:"windowDurationSecs"`
	WindowSecsSnake    int64    `json:"window_duration_secs"`
	IsUsingOverage     bool     `json:"isUsingOverage"`
	IsUsingOverageSnk  bool     `json:"is_using_overage"`
}

func parseGrokAccountUsage(raw []byte, observedAt time.Time, provenance leapmuxv1.UsageQuotaProvenance) (agent.UsageQuotaPollResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return agent.UsageQuotaPollResult{}, nil
	}
	var payload struct {
		Account *struct {
			ID          string `json:"id"`
			AccountID   string `json:"accountId"`
			AccountSnk  string `json:"account_id"`
			UserID      string `json:"userId"`
			UserIDSnake string `json:"user_id"`
			TeamID      string `json:"teamId"`
			TeamIDSnake string `json:"team_id"`
			Email       string `json:"email"`
			Plan        string `json:"plan"`
			PlanTier    string `json:"planTier"`
			PlanSnk     string `json:"plan_tier"`
			Tier        string `json:"tier"`
			AuthMode    string `json:"authMode"`
			AuthModeSnk string `json:"auth_mode"`
			OrgName     string `json:"orgName"`
			OrgNameSnk  string `json:"org_name"`
			TeamName    string `json:"teamName"`
			TeamNameSnk string `json:"team_name"`
		} `json:"account"`
		AccountID   string `json:"accountId"`
		AccountSnk  string `json:"account_id"`
		UserID      string `json:"userId"`
		UserIDSnake string `json:"user_id"`
		TeamID      string `json:"teamId"`
		TeamIDSnake string `json:"team_id"`
		Email       string `json:"email"`
		Plan        string `json:"plan"`
		PlanTier    string `json:"planTier"`
		PlanSnk     string `json:"plan_tier"`
		Tier        string `json:"tier"`
		AuthMode    string `json:"authMode"`
		AuthModeSnk string `json:"auth_mode"`
		OrgName     string `json:"orgName"`
		OrgNameSnk  string `json:"org_name"`
		TeamName    string `json:"teamName"`
		TeamNameSnk string `json:"team_name"`

		Weekly        *grokAccountUsageWindow  `json:"weekly"`
		Daily         *grokAccountUsageWindow  `json:"daily"`
		FiveHour      *grokAccountUsageWindow  `json:"fiveHour"`
		FiveHourSnake *grokAccountUsageWindow  `json:"five_hour"`
		Windows       []grokAccountUsageWindow `json:"windows"`
		RateLimits    []grokAccountUsageWindow `json:"rateLimits"`
		RateLimitsSnk []grokAccountUsageWindow `json:"rate_limits"`

		Credits *struct {
			UsedUSD           *float64 `json:"usedUsd"`
			UsedUSDSnake      *float64 `json:"used_usd"`
			LimitUSD          *float64 `json:"limitUsd"`
			LimitUSDSnake     *float64 `json:"limit_usd"`
			RemainingUSD      *float64 `json:"remainingUsd"`
			RemainingUSDSnake *float64 `json:"remaining_usd"`
			BalanceUSD        *float64 `json:"balanceUsd"`
			BalanceUSDSnake   *float64 `json:"balance_usd"`
			Currency          string   `json:"currency"`
			IsUsingOverage    bool     `json:"isUsingOverage"`
			IsUsingOverageSnk bool     `json:"is_using_overage"`
		} `json:"credits"`
		SpentUSD          *float64 `json:"spentUsd"`
		SpentUSDSnake     *float64 `json:"spent_usd"`
		SpendLimitUSD     *float64 `json:"spendLimitUsd"`
		SpendLimitSnk     *float64 `json:"spend_limit_usd"`
		BalanceUSD        *float64 `json:"balanceUsd"`
		BalanceUSDSnake   *float64 `json:"balance_usd"`
		CreditBalanceUSD  *float64 `json:"creditBalanceUsd"`
		CreditBalanceSnk  *float64 `json:"credit_balance_usd"`
		MonthlySpendUSD   *float64 `json:"monthlySpendUsd"`
		MonthlySpendSnk   *float64 `json:"monthly_spend_usd"`
		CostUSDTicks      *int64   `json:"costUsdTicks"`
		CostUSDTicksSnake *int64   `json:"cost_usd_ticks"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("decode Grok account usage: %w", err)
	}

	var (
		accountID, userID, teamID, email, planTier, authMode, orgName string
	)
	if payload.Account != nil {
		accountID = cmp.Or(payload.Account.AccountID, payload.Account.AccountSnk, payload.Account.ID)
		userID = cmp.Or(payload.Account.UserID, payload.Account.UserIDSnake)
		teamID = cmp.Or(payload.Account.TeamID, payload.Account.TeamIDSnake)
		email = payload.Account.Email
		planTier = cmp.Or(payload.Account.PlanTier, payload.Account.PlanSnk, payload.Account.Plan, payload.Account.Tier)
		authMode = cmp.Or(payload.Account.AuthMode, payload.Account.AuthModeSnk)
		orgName = cmp.Or(payload.Account.OrgName, payload.Account.OrgNameSnk, payload.Account.TeamName, payload.Account.TeamNameSnk)
	}
	accountID = cmp.Or(accountID, payload.AccountID, payload.AccountSnk)
	userID = cmp.Or(userID, payload.UserID, payload.UserIDSnake)
	teamID = cmp.Or(teamID, payload.TeamID, payload.TeamIDSnake)
	email = cmp.Or(email, payload.Email)
	planTier = cmp.Or(planTier, payload.PlanTier, payload.PlanSnk, payload.Plan, payload.Tier)
	authMode = cmp.Or(authMode, payload.AuthMode, payload.AuthModeSnk)
	orgName = cmp.Or(orgName, payload.OrgName, payload.OrgNameSnk, payload.TeamName, payload.TeamNameSnk)

	var result agent.UsageQuotaPollResult
	identityKey := ""
	switch {
	case strings.TrimSpace(accountID) != "":
		identityKey = "grok:" + strings.TrimSpace(accountID)
	case strings.TrimSpace(userID) != "":
		identityKey = "grok:" + strings.TrimSpace(userID)
	case strings.TrimSpace(email) != "":
		identityKey = "grok:" + providerkit.HashEmailForIdentity(email)
	case strings.TrimSpace(teamID) != "":
		identityKey = "grok:team:" + strings.TrimSpace(teamID)
	case planTier != "" || authMode != "" || orgName != "":
		identityKey = "grok:default"
	}
	if identityKey != "" {
		redacted := providerkit.RedactEmail(email)
		display := cmp.Or(redacted, strings.TrimSpace(orgName), strings.TrimSpace(planTier), "Grok Build")
		result.Account = &agent.UsageAccountInfo{
			IdentityKey:   identityKey,
			DisplayLabel:  display,
			EmailRedacted: redacted,
			PlanTier:      strings.TrimSpace(planTier),
			AuthMode:      strings.TrimSpace(authMode),
			OrgName:       strings.TrimSpace(orgName),
		}
	}

	addWindow := func(defaultKey, defaultLabel string, defaultDuration int64, w *grokAccountUsageWindow) {
		if w == nil {
			return
		}
		obs, ok := w.toObservation(defaultKey, defaultLabel, defaultDuration, observedAt, provenance)
		if ok {
			result.Snapshots = append(result.Snapshots, obs)
		}
	}
	addWindow(contracts.RateLimitTypeSevenDay, "Weekly Usage", int64((7 * 24 * time.Hour).Seconds()), payload.Weekly)
	addWindow("daily", "Daily Usage", int64((24 * time.Hour).Seconds()), payload.Daily)
	addWindow(contracts.RateLimitTypeFiveHour, "5-Hour Usage", int64((5 * time.Hour).Seconds()), payload.FiveHour)
	addWindow(contracts.RateLimitTypeFiveHour, "5-Hour Usage", int64((5 * time.Hour).Seconds()), payload.FiveHourSnake)
	for i := range payload.Windows {
		addWindow("", "", 0, &payload.Windows[i])
	}
	for i := range payload.RateLimits {
		addWindow("", "", 0, &payload.RateLimits[i])
	}
	for i := range payload.RateLimitsSnk {
		addWindow("", "", 0, &payload.RateLimitsSnk[i])
	}

	if payload.Credits != nil {
		currency := cmp.Or(strings.TrimSpace(payload.Credits.Currency), "USD")
		usedUSD, hasUsed := firstNonNilFloat64(payload.Credits.UsedUSD, payload.Credits.UsedUSDSnake)
		limitUSD, hasLimit := firstNonNilFloat64(payload.Credits.LimitUSD, payload.Credits.LimitUSDSnake)
		remUSD, hasRem := firstNonNilFloat64(payload.Credits.RemainingUSD, payload.Credits.RemainingUSDSnake, payload.Credits.BalanceUSD, payload.Credits.BalanceUSDSnake)
		if !hasLimit && hasUsed && hasRem {
			limitUSD = usedUSD + remUSD
			hasLimit = true
		}
		if !hasUsed && hasLimit && hasRem {
			usedUSD = max(0, limitUSD-remUSD)
			hasUsed = true
		}
		if hasUsed || hasLimit || hasRem {
			var remMicrosPtr *int64
			if hasRem {
				v := providerkit.FloatToMicros(remUSD)
				remMicrosPtr = &v
			}
			obs := agent.UsageQuotaObservation{
				BucketKey:             "credits",
				PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
				Label:                 "Prepaid Credits",
				AmountUsedMicros:      providerkit.FloatToMicros(usedUSD),
				AmountLimitMicros:     providerkit.FloatToMicros(limitUSD),
				AmountRemainingMicros: remMicrosPtr,
				AmountCurrency:        currency,
				IsUsingOverage:        payload.Credits.IsUsingOverage || payload.Credits.IsUsingOverageSnk,
				SourceProvenance:      provenance,
				ObservedAt:            observedAt,
			}
			if obs.AmountLimitMicros > 0 {
				util := float64(obs.AmountUsedMicros) / float64(obs.AmountLimitMicros)
				obs.Utilization = &util
				obs.Status = grokQuotaStatusForUtilization(util)
			} else if remMicrosPtr != nil && *remMicrosPtr == 0 {
				obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
			} else {
				obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
			}
			result.Snapshots = append(result.Snapshots, obs)
		}
	} else if bal, ok := firstNonNilFloat64(payload.CreditBalanceUSD, payload.CreditBalanceSnk, payload.BalanceUSD, payload.BalanceUSDSnake); ok {
		remMicros := providerkit.FloatToMicros(bal)
		status := leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
		if remMicros == 0 {
			status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
		}
		result.Snapshots = append(result.Snapshots, agent.UsageQuotaObservation{
			BucketKey:             "credits",
			PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:                 "Prepaid Credits",
			AmountRemainingMicros: &remMicros,
			AmountCurrency:        "USD",
			Status:                status,
			SourceProvenance:      provenance,
			ObservedAt:            observedAt,
		})
	}

	spentUSD, hasSpent := firstNonNilFloat64(payload.SpentUSD, payload.SpentUSDSnake, payload.MonthlySpendUSD, payload.MonthlySpendSnk)
	spendLimitUSD, hasSpendLimit := firstNonNilFloat64(payload.SpendLimitUSD, payload.SpendLimitSnk)
	var spentMicros int64
	if hasSpent {
		spentMicros = providerkit.FloatToMicros(spentUSD)
	} else if ticks, ok := firstNonNilInt64(payload.CostUSDTicks, payload.CostUSDTicksSnake); ok && ticks > 0 {
		spentMicros = ticks / grokCostTicksPerMicro
		hasSpent = true
	}
	if hasSpent || hasSpendLimit {
		obs := agent.UsageQuotaObservation{
			BucketKey:         "payg_spend",
			PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND,
			Label:             "PAYG Spend",
			AmountUsedMicros:  spentMicros,
			AmountLimitMicros: providerkit.FloatToMicros(spendLimitUSD),
			AmountCurrency:    "USD",
			SourceProvenance:  provenance,
			ObservedAt:        observedAt,
		}
		if obs.AmountLimitMicros > 0 {
			util := float64(obs.AmountUsedMicros) / float64(obs.AmountLimitMicros)
			obs.Utilization = &util
			obs.Status = grokQuotaStatusForUtilization(util)
		} else {
			obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
		}
		result.Snapshots = append(result.Snapshots, obs)
	}

	return result, nil
}

func (w grokAccountUsageWindow) toObservation(
	defaultKey, defaultLabel string,
	defaultDuration int64,
	observedAt time.Time,
	provenance leapmuxv1.UsageQuotaProvenance,
) (agent.UsageQuotaObservation, bool) {
	rateType := cmp.Or(strings.TrimSpace(w.RateLimitType), strings.TrimSpace(w.RateLimitTypeSnake), strings.TrimSpace(w.Type), defaultKey)
	bucketKey := cmp.Or(strings.TrimSpace(w.Key), rateType)
	if bucketKey == "" {
		return agent.UsageQuotaObservation{}, false
	}
	var util *float64
	switch {
	case w.Utilization != nil && !math.IsNaN(*w.Utilization) && !math.IsInf(*w.Utilization, 0):
		v := *w.Utilization
		if v > 1 && v <= 100 {
			v /= 100
		}
		v = max(0, v)
		util = &v
	case w.PercentUsed != nil || w.PercentUsedSnake != nil || w.UsedPercent != nil || w.UsedPercentSnake != nil:
		if pct, ok := firstNonNilFloat64(w.PercentUsed, w.PercentUsedSnake, w.UsedPercent, w.UsedPercentSnake); ok {
			v := max(0, pct/100)
			util = &v
		}
	case w.RemainingPercent != nil || w.RemainingSnake != nil:
		if rem, ok := firstNonNilFloat64(w.RemainingPercent, w.RemainingSnake); ok {
			v := max(0, (100-rem)/100)
			util = &v
		}
	case w.Used != nil && w.Limit != nil:
		if v, ok := providerkit.SafeUtilization(*w.Used, *w.Limit); ok {
			util = &v
		}
	}
	resetsAt := parseFlexibleTime(w.ResetsAt)
	if resetsAt == nil {
		resetsAt = parseFlexibleTime(w.ResetsAtSnake)
	}
	status := parseGrokQuotaStatus(w.Status, util)
	if util == nil && status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN && resetsAt == nil {
		return agent.UsageQuotaObservation{}, false
	}
	label := cmp.Or(strings.TrimSpace(w.Label), defaultLabel, bucketKey)
	durationSecs := cmp.Or(w.WindowSecs, w.WindowSecsSnake, defaultDuration)
	return agent.UsageQuotaObservation{
		BucketKey:          bucketKey,
		PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
		Label:              label,
		RateLimitType:      rateType,
		Utilization:        util,
		Status:             status,
		ResetsAt:           resetsAt,
		IsUsingOverage:     w.IsUsingOverage || w.IsUsingOverageSnk,
		SourceProvenance:   provenance,
		WindowDurationSecs: max(0, durationSecs),
		ObservedAt:         observedAt,
	}, true
}

func grokQuotaStatusForUtilization(util float64) leapmuxv1.UsageQuotaStatus {
	return providerkit.UsageQuotaStatusForUtilization(util)
}

func parseGrokQuotaStatus(raw string, util *float64) leapmuxv1.UsageQuotaStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "exceeded", "exhausted", "blocked", "rate_limited":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	case "allowed_warning", "warning":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	case "allowed", "ok", "active":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	}
	if util != nil {
		return grokQuotaStatusForUtilization(*util)
	}
	return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
}

func parseFlexibleTime(v any) *time.Time {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			u := t.UTC()
			return &u
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			u := epochToUTC(n)
			return &u
		}
	case float64:
		if x > 0 {
			u := epochToUTC(int64(x))
			return &u
		}
	case int64:
		if x > 0 {
			u := epochToUTC(x)
			return &u
		}
	case json.Number:
		if n, err := x.Int64(); err == nil && n > 0 {
			u := epochToUTC(n)
			return &u
		}
	}
	return nil
}

func epochToUTC(n int64) time.Time {
	if n > 1e12 {
		return time.UnixMilli(n).UTC()
	}
	return time.Unix(n, 0).UTC()
}

// grokHomeDir resolves the Grok home directory from GROK_HOME or <home>/.grok.
func grokHomeDir(q agent.UsageScanQuery) string {
	if dir := strings.TrimSpace(q.Getenv("GROK_HOME")); filepath.IsAbs(dir) {
		return dir
	}
	if home := strings.TrimSpace(q.HomeDir); home != "" {
		return filepath.Join(home, ".grok")
	}
	return ""
}

type grokSessionMeta struct {
	SessionID       string
	WorkingDir      string
	ParentSessionID string
	SubagentRole    string
	ModelID         string
}

// ScanUsageHistory incrementally scans `~/.grok/agent-host*/sessions/<uuid>/`
// read-only, emitting deduplicated UsageRecord entries and returning updated
// resumable file cursors.
func (grokProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	baseDir := grokHomeDir(q)
	if baseDir == "" {
		return agent.UsageScanResult{}, nil
	}
	sessionDirs, err := filepath.Glob(filepath.Join(baseDir, "agent-host*", "sessions", "*"))
	if err != nil || len(sessionDirs) == 0 {
		return agent.UsageScanResult{}, nil
	}
	slices.Sort(sessionDirs)

	var result agent.UsageScanResult
	for _, sessionDir := range sessionDirs {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		info, err := os.Stat(sessionDir)
		if err != nil || !info.IsDir() {
			continue
		}
		meta := readGrokSessionMeta(sessionDir)
		entries, err := os.ReadDir(sessionDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			path := filepath.Join(sessionDir, name)
			switch strings.ToLower(filepath.Ext(name)) {
			case ".jsonl":
				cursor, changed, scanErr := scanGrokJSONLFile(ctx, path, meta, q.Cursors[path], emit)
				if scanErr != nil {
					if changed {
						result.UpdatedCursors = append(result.UpdatedCursors, cursor)
					}
					if ctx.Err() != nil {
						return result, ctx.Err()
					}
					var emitErr grokScanEmitError
					if errors.As(scanErr, &emitErr) {
						return result, emitErr.err
					}
					continue
				}
				if changed {
					result.UpdatedCursors = append(result.UpdatedCursors, cursor)
				}
			case ".json":
				cursor, changed, scanErr := scanGrokJSONFile(ctx, path, meta, q.Cursors[path], emit)
				if scanErr != nil {
					if ctx.Err() != nil {
						return result, ctx.Err()
					}
					var emitErr grokScanEmitError
					if errors.As(scanErr, &emitErr) {
						return result, emitErr.err
					}
					continue
				}
				if changed {
					result.UpdatedCursors = append(result.UpdatedCursors, cursor)
				}
			}
		}
	}
	return result, nil
}

func readGrokSessionMeta(sessionDir string) grokSessionMeta {
	meta := grokSessionMeta{SessionID: filepath.Base(sessionDir)}
	for _, name := range []string{"session.json", "metadata.json", "state.json"} {
		raw, err := regularfile.Read(filepath.Join(sessionDir, name), regularfile.ConfigLimit)
		if err != nil || len(raw) == 0 {
			continue
		}
		var doc struct {
			ID                   string `json:"id"`
			SessionID            string `json:"sessionId"`
			SessionIDSnake       string `json:"session_id"`
			Cwd                  string `json:"cwd"`
			WorkingDir           string `json:"workingDir"`
			WorkingDirSnake      string `json:"working_directory"`
			ParentSessionID      string `json:"parentSessionId"`
			ParentSessionIDSnake string `json:"parent_session_id"`
			SubagentRole         string `json:"subagentRole"`
			SubagentRoleSnake    string `json:"subagent_role"`
			Model                string `json:"model"`
			ModelID              string `json:"modelId"`
			ModelIDSnake         string `json:"model_id"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		meta.SessionID = cmp.Or(strings.TrimSpace(doc.SessionID), strings.TrimSpace(doc.SessionIDSnake), strings.TrimSpace(doc.ID), meta.SessionID)
		meta.WorkingDir = cmp.Or(strings.TrimSpace(doc.WorkingDir), strings.TrimSpace(doc.WorkingDirSnake), strings.TrimSpace(doc.Cwd), meta.WorkingDir)
		meta.ParentSessionID = cmp.Or(strings.TrimSpace(doc.ParentSessionID), strings.TrimSpace(doc.ParentSessionIDSnake), meta.ParentSessionID)
		meta.SubagentRole = cmp.Or(strings.TrimSpace(doc.SubagentRole), strings.TrimSpace(doc.SubagentRoleSnake), meta.SubagentRole)
		meta.ModelID = cmp.Or(strings.TrimSpace(doc.ModelID), strings.TrimSpace(doc.ModelIDSnake), strings.TrimSpace(doc.Model), meta.ModelID)
	}
	return meta
}

func scanGrokJSONLFile(
	ctx context.Context,
	path string,
	meta grokSessionMeta,
	cursor agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, err
	}
	mtimeNS := info.ModTime().UnixNano()
	size := info.Size()
	if cursor.SourcePath == path && cursor.FileMtimeNS == mtimeNS && cursor.ByteOffset == size && cursor.GuardHash != "" {
		return cursor, false, nil
	}
	guardHash, err := providerkit.FileGuardHash(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	offset := cursor.ByteOffset
	if cursor.SourcePath == path && cursor.FileMtimeNS == mtimeNS && cursor.ByteOffset == size && cursor.GuardHash == guardHash {
		return cursor, false, nil
	}
	if offset < 0 || offset > size {
		offset = 0
	} else if offset > 0 && cursor.GuardHash != "" {
		if !providerkit.FileGuardMatches(path, offset, cursor.GuardHash, guardHash) {
			offset = 0
		}
	}

	f, _, err := regularfile.Open(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	defer func() { _ = f.Close() }()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, err
		}
	}

	cursorHashForOffset := func(off int64) string {
		if off < size {
			if h, hErr := providerkit.FileGuardHashPrefix(path, off); hErr == nil {
				return h
			}
		}
		return guardHash
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	pos := offset
	lineIndex := int64(0)
	for {
		if ctx.Err() != nil {
			posHash := cursorHashForOffset(pos)
			return agent.UsageScanCursor{
				SourcePath:  path,
				ByteOffset:  pos,
				FileMtimeNS: mtimeNS,
				GuardHash:   posHash,
			}, pos != cursor.ByteOffset || posHash != cursor.GuardHash, ctx.Err()
		}
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if len(line) > grokJSONLMaxLineBytes {
				pos += int64(len(line))
				lineIndex++
				if readErr == io.EOF {
					break
				}
				continue
			}
			lineOffset := pos
			// If a partial line without trailing newline is at EOF, wait only if it isn't valid JSON.
			trimmed := bytes.TrimSpace(line)
			if readErr == io.EOF && len(trimmed) > 0 && !json.Valid(trimmed) {
				break
			}
			if len(trimmed) > 0 {
				records := parseGrokDiskUsageObject(trimmed, meta, fmt.Sprintf("off:%d", lineOffset), info.ModTime().UTC())
				for _, rec := range records {
					if err := emit(rec); err != nil {
						posHash := cursorHashForOffset(pos)
						return agent.UsageScanCursor{
							SourcePath:  path,
							ByteOffset:  pos,
							FileMtimeNS: mtimeNS,
							GuardHash:   posHash,
						}, pos != offset, grokScanEmitError{err: err}
					}
				}
			}
			pos += int64(len(line))
			lineIndex++
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return agent.UsageScanCursor{}, false, readErr
		}
	}

	updated := agent.UsageScanCursor{
		SourcePath:  path,
		ByteOffset:  pos,
		FileMtimeNS: mtimeNS,
		GuardHash:   cursorHashForOffset(pos),
	}
	changed := updated != cursor
	return updated, changed, nil
}

type grokScanEmitError struct {
	err error
}

func (e grokScanEmitError) Error() string { return e.err.Error() }
func (e grokScanEmitError) Unwrap() error { return e.err }

func scanGrokJSONFile(
	ctx context.Context,
	path string,
	meta grokSessionMeta,
	cursor agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > grokJSONLMaxLineBytes {
		return agent.UsageScanCursor{}, false, err
	}
	mtimeNS := info.ModTime().UnixNano()
	if cursor.SourcePath == path && cursor.FileMtimeNS == mtimeNS && cursor.ByteOffset == info.Size() && cursor.GuardHash != "" {
		return cursor, false, nil
	}
	guardHash, err := providerkit.FileGuardHash(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if cursor.SourcePath == path && cursor.FileMtimeNS == mtimeNS && cursor.GuardHash == guardHash {
		return cursor, false, nil
	}
	raw, err := regularfile.Read(path, grokJSONLMaxLineBytes)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return agent.UsageScanCursor{
			SourcePath:  path,
			ByteOffset:  info.Size(),
			FileMtimeNS: mtimeNS,
			GuardHash:   guardHash,
		}, true, nil
	}

	var doc struct {
		Turns    []json.RawMessage `json:"turns"`
		Messages []json.RawMessage `json:"messages"`
		Events   []json.RawMessage `json:"events"`
	}
	emittedFromItems := false
	if json.Unmarshal(trimmed, &doc) == nil {
		items := doc.Turns
		if len(items) == 0 {
			items = doc.Messages
		}
		if len(items) == 0 {
			items = doc.Events
		}
		for i, item := range items {
			if ctx.Err() != nil {
				return agent.UsageScanCursor{}, false, ctx.Err()
			}
			records := parseGrokDiskUsageObject(item, meta, fmt.Sprintf("%s:%d", filepath.Base(path), i), info.ModTime().UTC())
			for _, rec := range records {
				if err := emit(rec); err != nil {
					return agent.UsageScanCursor{}, false, grokScanEmitError{err: err}
				}
				emittedFromItems = true
			}
		}
	}
	// Only inspect the top-level document when no per-item records were emitted,
	// so session files carrying both an items array and a summary usage object
	// are never double-counted.
	if !emittedFromItems {
		for _, rec := range parseGrokDiskUsageObject(trimmed, meta, filepath.Base(path), info.ModTime().UTC()) {
			if err := emit(rec); err != nil {
				return agent.UsageScanCursor{}, false, grokScanEmitError{err: err}
			}
		}
	}

	updated := agent.UsageScanCursor{
		SourcePath:  path,
		ByteOffset:  info.Size(),
		FileMtimeNS: mtimeNS,
		GuardHash:   guardHash,
	}
	return updated, updated != cursor, nil
}

func parseGrokDiskUsageObject(raw []byte, meta grokSessionMeta, fallbackEventID string, fallbackTime time.Time) []agent.UsageRecord {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var entry struct {
		ID                   string          `json:"id"`
		UUID                 string          `json:"uuid"`
		RequestID            string          `json:"requestId"`
		RequestIDSnake       string          `json:"request_id"`
		PromptID             string          `json:"promptId"`
		PromptIDSnake        string          `json:"prompt_id"`
		TurnID               string          `json:"turnId"`
		TurnIDSnake          string          `json:"turn_id"`
		SessionID            string          `json:"sessionId"`
		SessionIDSnake       string          `json:"session_id"`
		ParentSessionID      string          `json:"parentSessionId"`
		ParentSessionIDSnake string          `json:"parent_session_id"`
		SubagentRole         string          `json:"subagentRole"`
		SubagentRoleSnake    string          `json:"subagent_role"`
		Cwd                  string          `json:"cwd"`
		WorkingDir           string          `json:"workingDir"`
		WorkingDirSnake      string          `json:"working_directory"`
		Model                string          `json:"model"`
		ModelID              string          `json:"modelId"`
		ModelIDSnake         string          `json:"model_id"`
		Timestamp            any             `json:"timestamp"`
		CreatedAt            any             `json:"createdAt"`
		CreatedAtSnake       any             `json:"created_at"`
		OccurredAt           any             `json:"occurredAt"`
		OccurredAtSnake      any             `json:"occurred_at"`
		Usage                json.RawMessage `json:"usage"`
		Meta                 json.RawMessage `json:"_meta"`
		MetaAlt              json.RawMessage `json:"meta"`
		Result               json.RawMessage `json:"result"`
	}
	if json.Unmarshal(trimmed, &entry) != nil {
		return nil
	}
	var usage grokPromptUsage
	found := false
	if rawUsage := bytes.TrimSpace(entry.Usage); len(rawUsage) > 0 && rawUsage[0] == '{' {
		if json.Unmarshal(rawUsage, &usage) == nil {
			found = true
		}
	}
	if !found && len(entry.Result) > 0 {
		usage, found = decodeGrokPromptMetaUsage(entry.Result)
	}
	if !found && len(entry.Meta) > 0 {
		usage, found = decodeGrokNestedUsage(entry.Meta)
	}
	if !found && len(entry.MetaAlt) > 0 {
		usage, found = decodeGrokNestedUsage(entry.MetaAlt)
	}
	if !found {
		return nil
	}

	sessionID := cmp.Or(strings.TrimSpace(entry.SessionID), strings.TrimSpace(entry.SessionIDSnake), meta.SessionID)
	parentSessionID := cmp.Or(strings.TrimSpace(entry.ParentSessionID), strings.TrimSpace(entry.ParentSessionIDSnake), meta.ParentSessionID)
	subagentRole := cmp.Or(strings.TrimSpace(entry.SubagentRole), strings.TrimSpace(entry.SubagentRoleSnake), meta.SubagentRole)
	workingDir := cmp.Or(strings.TrimSpace(entry.WorkingDir), strings.TrimSpace(entry.WorkingDirSnake), strings.TrimSpace(entry.Cwd), meta.WorkingDir)
	defaultModel := cmp.Or(strings.TrimSpace(entry.ModelID), strings.TrimSpace(entry.ModelIDSnake), strings.TrimSpace(entry.Model), meta.ModelID)
	eventID := cmp.Or(
		strings.TrimSpace(entry.RequestID),
		strings.TrimSpace(entry.RequestIDSnake),
		strings.TrimSpace(entry.PromptID),
		strings.TrimSpace(entry.PromptIDSnake),
		strings.TrimSpace(entry.TurnID),
		strings.TrimSpace(entry.TurnIDSnake),
		strings.TrimSpace(entry.UUID),
		strings.TrimSpace(entry.ID),
		fallbackEventID,
	)
	occurredAt := fallbackTime
	for _, ts := range []any{entry.OccurredAt, entry.OccurredAtSnake, entry.Timestamp, entry.CreatedAt, entry.CreatedAtSnake} {
		if parsed := parseFlexibleTime(ts); parsed != nil {
			occurredAt = *parsed
			break
		}
	}
	records, _ := buildGrokUsageRecords(usage, sessionID, parentSessionID, subagentRole, eventID, defaultModel, workingDir, occurredAt)
	return records
}

func decodeGrokNestedUsage(raw json.RawMessage) (grokPromptUsage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return grokPromptUsage{}, false
	}
	var env struct {
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return grokPromptUsage{}, false
	}
	usageRaw := bytes.TrimSpace(env.Usage)
	if len(usageRaw) == 0 || usageRaw[0] != '{' {
		return grokPromptUsage{}, false
	}
	var usage grokPromptUsage
	if json.Unmarshal(usageRaw, &usage) != nil {
		return grokPromptUsage{}, false
	}
	return usage, true
}
