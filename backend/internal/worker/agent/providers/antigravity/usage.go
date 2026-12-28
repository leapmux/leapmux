package antigravity

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"google.golang.org/protobuf/encoding/protowire"
)

var _ agent.LiveQuotaRefresher = (*Agent)(nil)

const (
	// Revisit completed steps once when the metadata used to identify models changes.
	usageModelGuard = "executor-model-id"

	antigravityCLITimeout  = 15 * time.Second
	antigravityCLIMaxBytes = 1 << 20

	// CortexStepType_CORTEX_STEP_TYPE_PLANNER_RESPONSE in Antigravity's
	// conversations/<id>.db SQLite store.
	antigravityProtoStepTypePlannerResponse = 15

	// Completed step statuses in Antigravity's conversations/<id>.db:
	// DONE = 3, ERROR = 4, CANCELED = 5.
	antigravityProtoStepStatusDone     = 3
	antigravityProtoStepStatusError    = 4
	antigravityProtoStepStatusCanceled = 5
)

func (antigravityProvider) SplitUsageModel(nativeID string) (string, string) {
	return splitModelEffort(nativeID)
}

func (antigravityProvider) UsageModelVariants(family string) []string {
	// A native ID supplied directly to the CLI selects only that variant.
	if _, effort := splitModelEffort(family); family == "" || effort != "" {
		return nil
	}
	variants := make([]string, 0, len(effortSuffixes))
	for _, suffix := range effortSuffixes {
		variants = append(variants, family+"-"+suffix)
	}
	return variants
}

// modelIDForToken resolves a wire model token (e.g. "NEONH" or "MODEL_PLACEHOLDER_M532")
// back to the catalog's human-readable model ID (e.g. "gemini-4-neon-high").
func (c antigravityCatalog) modelIDForToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	for _, fam := range c.families {
		for _, variant := range fam.variants {
			if variant.token == token || variant.modelID == token {
				if variant.modelID != "" {
					return variant.modelID
				}
			}
		}
	}
	return ""
}

func (a *Agent) resolveUsageModelLocked(state *cascadeState, servingModel string) (modelID, resolvedServing string) {
	resolvedServing = strings.TrimSpace(servingModel)
	if resolvedServing != "" {
		if mapped := a.catalog.modelIDForToken(resolvedServing); mapped != "" {
			modelID = mapped
		}
	}
	if modelID == "" && state != nil && state.turnModelID != "" {
		modelID = state.turnModelID
	}
	if modelID == "" && a.model != "" && !agent.UsesAccountDefaultModel(a.model) {
		if variant, _, err := a.catalog.resolveModel(a.model, a.effort); err == nil && variant.modelID != "" {
			modelID = variant.modelID
		} else {
			modelID = a.model
		}
	}
	if modelID == "" {
		modelID = resolvedServing
	}
	if resolvedServing == "" {
		resolvedServing = modelID
	}
	return modelID, resolvedServing
}

func (state *cascadeState) parentAttributionLocked() (parentSessionID, subagentRole string) {
	if state == nil || state.parent == nil {
		return "", ""
	}
	parentSessionID = state.parent.id
	if record := state.parent.childKeys[state.id]; record != nil {
		subagentRole = record.role
	}
	return parentSessionID, subagentRole
}

// stageCostSummaryLocked captures any positive delta from AgentStateUpdate.costSummary
// before the frame's steps run so a completed PLANNER_RESPONSE step in the same frame
// can carry the server-estimated cost directly. Caller holds a.Mu.
func (a *Agent) stageCostSummaryLocked(state *cascadeState, summary *antigravityCostSummary) {
	state.pendingCostDeltaMicros = 0
	state.pendingCostTotalMicros = 0
	if summary == nil || summary.TotalCostUSD == nil {
		return
	}
	totalMicros := usdToMicros(*summary.TotalCostUSD)
	if totalMicros > state.lastCostUSDMicros {
		state.pendingCostTotalMicros = totalMicros
		state.pendingCostDeltaMicros = totalMicros - state.lastCostUSDMicros
	}
}

// recordPlannerStepUsage records one deduplicated 5-bucket UsageRecord for a
// completed PLANNER_RESPONSE step. It must run BEFORE the :thinking split so a
// step containing both thinking and response text is never recorded twice.
func (a *Agent) recordPlannerStepUsage(state *cascadeState, index int, step antigravityStep) {
	if !step.Metadata.ModelUsage.hasTokens() {
		return
	}
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed || a.IsDiscardingOutput() {
		a.Mu.Unlock()
		return
	}
	record := state.steps[index]
	if record == nil {
		record = &stepState{status: step.Status, plannerResponse: true}
		state.steps[index] = record
	}
	if record.usageRecorded {
		a.Mu.Unlock()
		return
	}
	record.usageRecorded = true

	serving := providerkit.FirstNonEmpty(step.Metadata.ModelUsage.Model, step.Metadata.GeneratorModel)
	modelID, servingModelID := a.resolveUsageModelLocked(state, serving)
	parentSessionID, subagentRole := state.parentAttributionLocked()
	accountIdentityKey := a.accountIdentityKey
	workingDir := a.workingDir
	sink := state.sink

	var costMicros int64
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if state.pendingCostDeltaMicros > 0 {
		costMicros = state.pendingCostDeltaMicros
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE
		state.lastCostUSDMicros = state.pendingCostTotalMicros
		state.pendingCostDeltaMicros = 0
		state.pendingCostTotalMicros = 0
	}
	a.Mu.Unlock()

	usageRec := buildAntigravityUsageRecord(
		state.id,
		index,
		parentSessionID,
		subagentRole,
		accountIdentityKey,
		modelID,
		servingModelID,
		workingDir,
		step.Metadata.ModelUsage,
		step.Metadata.CreatedAt,
		step.Metadata.CompletedAt,
		a.clock.Now().UTC(),
		costMicros,
		costSource,
	)
	sink.RecordUsage(usageRec)
}

// flushPendingCostSummary emits a zero-token server-estimate cost delta record
// when AgentStateUpdate.costSummary arrived in a frame without a newly recorded
// PLANNER_RESPONSE step.
func (a *Agent) flushPendingCostSummary(state *cascadeState) {
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed || a.IsDiscardingOutput() || state.pendingCostDeltaMicros <= 0 {
		state.pendingCostDeltaMicros = 0
		state.pendingCostTotalMicros = 0
		a.Mu.Unlock()
		return
	}
	deltaMicros := state.pendingCostDeltaMicros
	totalMicros := state.pendingCostTotalMicros
	state.lastCostUSDMicros = totalMicros
	state.pendingCostDeltaMicros = 0
	state.pendingCostTotalMicros = 0

	modelID, servingModelID := a.resolveUsageModelLocked(state, "")
	parentSessionID, subagentRole := state.parentAttributionLocked()
	accountIdentityKey := a.accountIdentityKey
	workingDir := a.workingDir
	sink := state.sink
	a.Mu.Unlock()

	sink.RecordUsage(agent.UsageRecord{
		DedupKey:           fmt.Sprintf("%s:cost:%d", state.id, totalMicros),
		AgentSessionID:     state.id,
		ParentSessionID:    parentSessionID,
		SubagentRole:       subagentRole,
		AccountIdentityKey: accountIdentityKey,
		ModelID:            modelID,
		ServingModelID:     servingModelID,
		WorkingDir:         workingDir,
		OccurredAt:         a.clock.Now().UTC(),
		CostUSDMicros:      deltaMicros,
		CostSource:         leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE,
	})
}

// applySubagentCosts attributes server-estimated child cascade costs from
// costSummary.subagentCosts (or top-level subagentCosts) without double-counting
// costs already recorded by an open child cascade's own stream.
func (a *Agent) applySubagentCosts(state *cascadeState, summary *antigravityCostSummary, topLevel antigravitySubagentCosts) {
	merged := make(map[string]antigravitySubagentCost)
	if summary != nil {
		maps.Copy(merged, summary.SubagentCosts)
	}
	maps.Copy(merged, topLevel)
	if len(merged) == 0 {
		return
	}
	ids := make([]string, 0, len(merged))
	for id := range merged {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	type pendingChildCost struct {
		sink   agent.ProviderServices
		record agent.UsageRecord
	}
	var toEmit []pendingChildCost
	now := a.clock.Now().UTC()

	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed || a.IsDiscardingOutput() {
		a.Mu.Unlock()
		return
	}
	if state.lastSubagentCostMicros == nil {
		state.lastSubagentCostMicros = make(map[string]int64)
	}
	accountIdentityKey := a.accountIdentityKey
	workingDir := a.workingDir
	for _, childID := range ids {
		if childID == "" || childID == state.id {
			continue
		}
		entry := merged[childID]
		totalMicros := usdToMicros(entry.CostUSD)
		if totalMicros <= 0 {
			continue
		}
		prev := state.lastSubagentCostMicros[childID]
		childState := a.cascades[childID]
		if childState != nil && childState.lastCostUSDMicros > prev {
			prev = childState.lastCostUSDMicros
		}
		if totalMicros <= prev {
			continue
		}
		deltaMicros := totalMicros - prev
		state.lastSubagentCostMicros[childID] = totalMicros
		if childState != nil {
			childState.lastCostUSDMicros = totalMicros
		}
		role := entry.Role
		if role == "" {
			if key := state.childKeys[childID]; key != nil {
				role = key.role
			}
		}
		targetState := state
		targetSink := state.sink
		if childState != nil {
			targetState = childState
			targetSink = childState.sink
		}
		modelID, servingModelID := a.resolveUsageModelLocked(targetState, entry.Model)
		toEmit = append(toEmit, pendingChildCost{
			sink: targetSink,
			record: agent.UsageRecord{
				DedupKey:           fmt.Sprintf("%s:subagent-cost:%d", childID, totalMicros),
				AgentSessionID:     childID,
				ParentSessionID:    state.id,
				SubagentRole:       role,
				AccountIdentityKey: accountIdentityKey,
				ModelID:            modelID,
				ServingModelID:     servingModelID,
				WorkingDir:         workingDir,
				OccurredAt:         now,
				CostUSDMicros:      deltaMicros,
				CostSource:         leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE,
			},
		})
	}
	a.Mu.Unlock()

	for _, item := range toEmit {
		item.sink.RecordUsage(item.record)
	}
}

func buildAntigravityUsageRecord(
	cascadeID string,
	stepIndex int,
	parentSessionID string,
	subagentRole string,
	accountIdentityKey string,
	modelID string,
	servingModelID string,
	workingDir string,
	mu antigravityModelUsage,
	createdAtStr string,
	completedAtStr string,
	fallbackNow time.Time,
	costMicros int64,
	costSource leapmuxv1.UsageCostSource,
) agent.UsageRecord {
	dedupKey := strings.TrimSpace(mu.ResponseID)
	if dedupKey == "" {
		dedupKey = fmt.Sprintf("%s:%d", cascadeID, stepIndex)
	}
	inputRaw := max(int64(0), mu.Counts["inputTokens"])
	cacheRead := max(int64(0), mu.Counts["cacheReadTokens"])
	cacheWrite := max(int64(0), mu.Counts["cacheWriteTokens"])
	outputRaw := max(int64(0), mu.Counts["outputTokens"])

	uncachedInput := normalizeAntigravityInputTokens(servingModelID, mu.APIProvider, inputRaw, cacheRead, cacheWrite)
	nonReasoningOut, reasoningOut := normalizeAntigravityOutputTokens(outputRaw, mu)

	createdAt, hasCreated := parseAntigravityTimestamp(createdAtStr)
	completedAt, hasCompleted := parseAntigravityTimestamp(completedAtStr)
	occurredAt := fallbackNow.UTC()
	if hasCompleted {
		occurredAt = completedAt.UTC()
	} else if hasCreated {
		occurredAt = createdAt.UTC()
	}
	var latencyMS int64
	if hasCreated && hasCompleted && !completedAt.Before(createdAt) {
		latencyMS = completedAt.Sub(createdAt).Milliseconds()
	}
	if costSource == leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNSPECIFIED {
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	}

	return agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           cascadeID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountIdentityKey,
		ModelID:                  modelID,
		ServingModelID:           servingModelID,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoningOut,
		ReasoningTokens:          reasoningOut,
		CostUSDMicros:            max(int64(0), costMicros),
		CostSource:               costSource,
		LatencyMS:                max(int64(0), latencyMS),
	}
}

func normalizeAntigravityInputTokens(servingModel, apiProvider string, inputTokens, cacheRead, cacheWrite int64) int64 {
	if inputTokens <= 0 {
		return 0
	}
	if isAntigravityCacheInclusiveModel(servingModel, apiProvider) && inputTokens >= cacheRead+cacheWrite {
		return providerkit.NormalizeCacheInclusiveInput(inputTokens, cacheRead, cacheWrite)
	}
	return inputTokens
}

// isAntigravityCacheInclusiveModel reports whether a serving model reports
// cache-inclusive inputTokens. OpenAI/GPT models report cache-inclusive prompt
// tokens, while Anthropic Claude and Antigravity's normalized Google Gemini
// modelUsage report cache-exclusive inputTokens.
func isAntigravityCacheInclusiveModel(servingModel, apiProvider string) bool {
	providerLower := strings.ToLower(strings.TrimSpace(apiProvider))
	if strings.Contains(providerLower, "openai") {
		return true
	}
	if strings.Contains(providerLower, "anthropic") || strings.Contains(providerLower, "claude") ||
		strings.Contains(providerLower, "google") || strings.Contains(providerLower, "gemini") ||
		strings.Contains(providerLower, "vertex") {
		return false
	}
	modelLower := strings.ToLower(strings.TrimSpace(servingModel))
	if idx := strings.LastIndex(modelLower, "/"); idx >= 0 {
		modelLower = modelLower[idx+1:]
	}
	if strings.Contains(modelLower, "gpt") || strings.Contains(modelLower, "codex") ||
		strings.HasPrefix(modelLower, "o1") || strings.HasPrefix(modelLower, "o3") ||
		strings.HasPrefix(modelLower, "o4") {
		return true
	}
	return false
}

func normalizeAntigravityOutputTokens(outputTokens int64, mu antigravityModelUsage) (nonReasoning, reasoning int64) {
	thinking := mu.ThinkingOutputTokens
	hasThinking := mu.HasThinkingOutputTokens
	if !hasThinking {
		if v, ok := mu.Counts["reasoningTokens"]; ok {
			thinking = v
			hasThinking = true
		}
	}
	response := mu.ResponseOutputTokens
	hasResponse := mu.HasResponseOutputTokens

	if hasResponse {
		nonReasoning = max(int64(0), response)
		if hasThinking {
			reasoning = max(int64(0), thinking)
		} else if outputTokens > nonReasoning {
			reasoning = outputTokens - nonReasoning
		}
		return nonReasoning, reasoning
	}
	if hasThinking {
		reasoning = max(int64(0), thinking)
		nonReasoning = providerkit.NormalizeReasoningInclusiveOutput(outputTokens, reasoning)
		return nonReasoning, reasoning
	}
	return max(int64(0), outputTokens), 0
}

func parseAntigravityTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

func usdToMicros(usd float64) int64 {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return 0
	}
	return int64(math.Round(usd * 1_000_000))
}

// fetchAccountInfo queries GetUserStatus (falling back to GetAuthStatus) and
// converts the reply to canonical non-secret UsageAccountInfo.
func (a *Agent) fetchAccountInfo(ctx context.Context) (agent.UsageAccountInfo, bool, error) {
	payload, err := a.rpc.userStatus(ctx)
	if err == nil {
		if info, ok := payload.toUsageAccountInfo(); ok {
			return info, true, nil
		}
	}
	authPayload, authErr := a.rpc.authStatus(ctx)
	if authErr == nil {
		if info, ok := authPayload.toUsageAccountInfo(); ok {
			return info, true, nil
		}
	}
	if err != nil {
		return agent.UsageAccountInfo{}, false, err
	}
	return agent.UsageAccountInfo{}, false, authErr
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by querying
// RetrieveUserQuotaSummary (and lazily GetUserStatus with GetAuthStatus
// fallback when account metadata is not yet cached) over the live language
// server RPC connection.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	var result agent.UsageQuotaPollResult

	a.Mu.Lock()
	if a.usageAccount != nil {
		cp := *a.usageAccount
		result.Account = &cp
	}
	a.Mu.Unlock()

	if result.Account == nil {
		if info, ok, err := a.fetchAccountInfo(ctx); err == nil && ok {
			infoCopy := info
			result.Account = &infoCopy
			a.Mu.Lock()
			a.accountIdentityKey = info.IdentityKey
			a.usageAccount = &infoCopy
			discarding := a.IsDiscardingOutput()
			a.Mu.Unlock()
			if !discarding {
				a.sink.RecordUsageAccount(info)
			}
		}
	}

	summary, err := a.rpc.quotaSummary(ctx)
	if err != nil {
		if statusErr, ok := errors.AsType[*providerkit.HTTPStatusError](err); ok {
			if retryAt, ok := googleRPCRetryAfter(statusErr.Body, a.clock.Now().UTC()); ok {
				result.RetryAfter = retryAt
			}
		}
		return result, err
	}
	now := a.clock.Now().UTC()
	observations := summary.quotaObservations(now, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC)
	result.Snapshots = observations

	a.Mu.Lock()
	a.lastQuotaRefreshAt = now
	current := a.cascadeCurrentLocked(a.root) && !a.IsDiscardingOutput()
	a.Mu.Unlock()
	if current {
		providerkit.ReplaceRateLimits(a.sink, summary.rateLimitValues())
	}
	return result, nil
}

// PollUsageQuota queries Antigravity's CLI (`agy login --status` and
// `agy usage --json`) when no live session is active. Missing binaries or
// unauthenticated sessions are skipped cleanly without returning an error.
func (antigravityProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	locator := antigravityLocator
	if q.RuntimeLocator != nil {
		locator = *q.RuntimeLocator
	}
	runCLI := func(args ...string) ([]byte, error) {
		var envFn func([]string) []string
		if q.EnvEntries != nil || q.HomeDir != "" {
			envFn = func(base []string) []string {
				env := base
				if q.EnvEntries != nil {
					env = providerkit.FinalizeAgentEnv(slices.Clone(q.EnvEntries), agent.Options{})
				}
				if q.HomeDir != "" {
					env = append(env, "HOME="+q.HomeDir, "USERPROFILE="+q.HomeDir)
				}
				return env
			}
		}
		return providerkit.RunCLI(ctx, providerkit.CLIRun{
			Locator:    locator,
			Label:      "Antigravity",
			Shell:      q.Shell,
			LoginShell: q.LoginShell,
			Args:       args,
			WorkingDir: q.WorkingDir,
			Env:        envFn,
			Timeout:    antigravityCLITimeout,
			MaxOutput:  antigravityCLIMaxBytes,
		})
	}

	var result agent.UsageQuotaPollResult
	loginOut, loginErr := runCLI("login", "--status")
	if loginErr != nil {
		if isAntigravityCLIMissing(loginErr) || isAntigravityCLIUnauthenticated(loginErr) {
			return agent.UsageQuotaPollResult{}, nil
		}
		// `agy login --status` exits 1 when not signed in; treat any non-zero
		// exit error (when context is still active) as unauthenticated skip.
		if ctx.Err() == nil {
			if _, ok := errors.AsType[*exec.ExitError](loginErr); ok {
				return agent.UsageQuotaPollResult{}, nil
			}
		}
		return agent.UsageQuotaPollResult{}, loginErr
	}
	if acct, ok := parseAntigravityLoginStatus(loginOut); ok {
		result.Account = &acct
	}

	usageOut, usageErr := runCLI("usage", "--json")
	if usageErr != nil {
		if isAntigravityCLIMissing(usageErr) || isAntigravityCLIUnauthenticated(usageErr) {
			return agent.UsageQuotaPollResult{}, nil
		}
		return result, usageErr
	}
	summary, parseErr := parseAntigravityCLIUsageJSON(usageOut)
	if parseErr != nil {
		return result, parseErr
	}
	result.Snapshots = summary.quotaObservations(time.Now().UTC(), leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC)
	return result, nil
}

func isAntigravityCLIMissing(err error) bool {
	return errors.Is(err, launch.ErrProviderMissing) ||
		errors.Is(err, shellwrap.ErrNoCandidate) ||
		errors.Is(err, exec.ErrNotFound)
}

func isAntigravityCLIUnauthenticated(err error) bool {
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "not signed in") ||
		strings.Contains(lower, "not logged in") ||
		strings.Contains(lower, "unauthenticated") ||
		strings.Contains(lower, "sign in")
}

var antigravityEmailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

func parseAntigravityLoginStatus(out []byte) (agent.UsageAccountInfo, bool) {
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return agent.UsageAccountInfo{}, false
	}
	if trimmed[0] == '{' {
		var payload antigravityUserStatusPayload
		if err := json.Unmarshal(trimmed, &payload); err == nil {
			if info, ok := payload.toUsageAccountInfo(); ok {
				return info, true
			}
		}
	}
	text := string(trimmed)
	email := antigravityEmailPattern.FindString(text)
	if email == "" {
		return agent.UsageAccountInfo{}, false
	}
	authMode := "google_oauth"
	if start := strings.Index(text, "("); start >= 0 {
		if end := strings.Index(text[start+1:], ")"); end > 0 {
			candidate := strings.TrimSpace(text[start+1 : start+1+end])
			if candidate != "" {
				authMode = candidate
			}
		}
	}
	return antigravityUserStatusPayload{
		Email:    email,
		AuthMode: authMode,
	}.toUsageAccountInfo()
}

type antigravityCLIUsageBucket struct {
	ID                string                    `json:"id"`
	BucketID          string                    `json:"bucketId"`
	Name              string                    `json:"name"`
	DisplayName       string                    `json:"displayName"`
	Window            string                    `json:"window"`
	RemainingFraction *float64                  `json:"remaining_fraction"`
	RemainingFracCam  *float64                  `json:"remainingFraction"`
	RemainingAmount   *antigravityFlexibleFloat `json:"remaining_amount"`
	RemainingAmtCam   *antigravityFlexibleFloat `json:"remainingAmount"`
	TotalAmount       *antigravityFlexibleFloat `json:"total_amount"`
	TotalAmtCam       *antigravityFlexibleFloat `json:"totalAmount"`
	LimitAmount       *antigravityFlexibleFloat `json:"limit_amount"`
	LimitAmtCam       *antigravityFlexibleFloat `json:"limitAmount"`
	UsedAmount        *antigravityFlexibleFloat `json:"used_amount"`
	UsedAmtCam        *antigravityFlexibleFloat `json:"usedAmount"`
	Unit              string                    `json:"unit"`
	Currency          string                    `json:"currency"`
	BankedResets      antigravityFlexibleInt32  `json:"banked_resets"`
	BankedResetsCam   antigravityFlexibleInt32  `json:"bankedResets"`
	Disabled          bool                      `json:"disabled"`
	ResetTime         string                    `json:"reset_time"`
	ResetTimeCam      string                    `json:"resetTime"`
}

func (b antigravityCLIUsageBucket) toQuotaBucket() antigravityQuotaBucket {
	remFrac := b.RemainingFraction
	if remFrac == nil {
		remFrac = b.RemainingFracCam
	}
	remAmt := b.RemainingAmount
	if remAmt == nil {
		remAmt = b.RemainingAmtCam
	}
	totAmt := b.TotalAmount
	if totAmt == nil {
		totAmt = b.TotalAmtCam
	}
	limAmt := b.LimitAmount
	if limAmt == nil {
		limAmt = b.LimitAmtCam
	}
	usedAmt := b.UsedAmount
	if usedAmt == nil {
		usedAmt = b.UsedAmtCam
	}
	banked := b.BankedResets
	if banked == 0 {
		banked = b.BankedResetsCam
	}
	return antigravityQuotaBucket{
		ID:                providerkit.FirstNonEmpty(b.ID, b.BucketID),
		DisplayName:       providerkit.FirstNonEmpty(b.Name, b.DisplayName),
		Window:            b.Window,
		RemainingFraction: remFrac,
		RemainingAmount:   remAmt,
		TotalAmount:       totAmt,
		LimitAmount:       limAmt,
		UsedAmount:        usedAmt,
		Unit:              b.Unit,
		Currency:          b.Currency,
		BankedResets:      banked,
		Disabled:          b.Disabled,
		ResetTime:         providerkit.FirstNonEmpty(b.ResetTime, b.ResetTimeCam),
	}
}

type antigravityCLIUsageGroup struct {
	Name        string                      `json:"name"`
	DisplayName string                      `json:"displayName"`
	Buckets     []antigravityCLIUsageBucket `json:"buckets"`
}

type antigravityCLIUsageData struct {
	Groups  []antigravityCLIUsageGroup  `json:"groups"`
	Buckets []antigravityCLIUsageBucket `json:"buckets"`
}

func (d antigravityCLIUsageData) toQuotaSummary() antigravityQuotaSummary {
	summary := antigravityQuotaSummary{
		Groups:  make([]antigravityQuotaGroup, 0, len(d.Groups)),
		Buckets: make([]antigravityQuotaBucket, 0, len(d.Buckets)),
	}
	for _, g := range d.Groups {
		group := antigravityQuotaGroup{
			DisplayName: providerkit.FirstNonEmpty(g.Name, g.DisplayName),
			Buckets:     make([]antigravityQuotaBucket, 0, len(g.Buckets)),
		}
		for _, b := range g.Buckets {
			group.Buckets = append(group.Buckets, b.toQuotaBucket())
		}
		summary.Groups = append(summary.Groups, group)
	}
	for _, b := range d.Buckets {
		summary.Buckets = append(summary.Buckets, b.toQuotaBucket())
	}
	return summary
}

func parseAntigravityCLIUsageJSON(raw []byte) (antigravityQuotaSummary, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return antigravityQuotaSummary{}, errors.New("agy usage --json returned empty output")
	}
	var envelope struct {
		Command *struct {
			Data *antigravityCLIUsageData `json:"data"`
		} `json:"command"`
		Response *antigravityCLIUsageData `json:"response"`
		antigravityCLIUsageData
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return antigravityQuotaSummary{}, fmt.Errorf("decode agy usage --json: %w", err)
	}
	if envelope.Command != nil && envelope.Command.Data != nil {
		return envelope.Command.Data.toQuotaSummary(), nil
	}
	if envelope.Response != nil {
		return envelope.Response.toQuotaSummary(), nil
	}
	return envelope.toQuotaSummary(), nil
}

// ScanUsageHistory incrementally scans `~/.gemini/antigravity-cli/conversations/<id>.db`
// read-only via sqlitedb.OpenReadOnly, decoding protobuf step metadata and emitting
// deduplicated 5-bucket UsageRecord values keyed by modelUsage.responseId
// (fallback cascadeID + ":" + stepIndex).
func (antigravityProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	homeDir := strings.TrimSpace(q.HomeDir)
	if homeDir == "" {
		homeDir = providerkit.FirstNonEmpty(q.Getenv("HOME"), q.Getenv("USERPROFILE"))
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return agent.UsageScanResult{}, nil
	}
	baseDir := filepath.Join(homeDir, ".gemini", "antigravity-cli")
	convDir := filepath.Join(baseDir, "conversations")
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.UsageScanResult{}, nil
		}
		return agent.UsageScanResult{}, err
	}

	dbPaths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		dbPaths = append(dbPaths, filepath.Join(convDir, entry.Name()))
	}
	slices.Sort(dbPaths)

	var (
		summaries       map[string]antigravitySummaryMeta
		summariesLoaded bool
		result          agent.UsageScanResult
	)
	for _, dbPath := range dbPaths {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		mtimeNS, ok := conversationDBMtimeNS(dbPath)
		if !ok {
			continue
		}
		prev, hasCursor := q.Cursors[dbPath]
		if prev.GuardHash != usageModelGuard {
			prev = agent.UsageScanCursor{}
			hasCursor = false
		}
		if hasCursor && prev.FileMtimeNS == mtimeNS && prev.LastRowID > 0 {
			continue
		}
		if !summariesLoaded {
			summaries = loadAntigravitySummaryMeta(ctx, filepath.Join(baseDir, "conversation_summaries.db"))
			summariesLoaded = true
		}

		nextStartIdx, scanned, scanErr := scanAntigravityConversationDB(ctx, dbPath, prev.LastRowID, summaries, q.Now(), emit)
		if scanErr != nil {
			if ctx.Err() != nil {
				return result, scanErr
			}
			// Propagate emit failures immediately; skip unreadable/corrupt DB files cleanly.
			if emitErr, ok := errors.AsType[*scanEmitError](scanErr); ok {
				return result, emitErr.err
			}
			slog.Debug("antigravity skip unreadable conversation db", "path", dbPath, "error", scanErr)
			continue
		}
		if scanned && (!hasCursor || prev.LastRowID != nextStartIdx || prev.FileMtimeNS != mtimeNS) {
			result.UpdatedCursors = append(result.UpdatedCursors, agent.UsageScanCursor{
				SourcePath:  dbPath,
				GuardHash:   usageModelGuard,
				FileMtimeNS: mtimeNS,
				LastRowID:   nextStartIdx,
			})
		}
	}
	return result, nil
}

type scanEmitError struct {
	err error
}

func (e *scanEmitError) Error() string { return e.err.Error() }
func (e *scanEmitError) Unwrap() error { return e.err }

type antigravitySummaryMeta struct {
	parentConversationID string
	workingDir           string
	agentName            string
}

func loadAntigravitySummaryMeta(ctx context.Context, summariesPath string) map[string]antigravitySummaryMeta {
	if _, err := os.Stat(summariesPath); err != nil {
		return nil
	}
	db, err := sqlitedb.OpenReadOnly(ctx, summariesPath)
	if err != nil {
		return nil
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(ctx, `SELECT conversation_id, parent_conversation_id, workspace_uris, agent_name FROM conversation_summaries`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]antigravitySummaryMeta)
	for rows.Next() {
		var id, parentID, workspaceURIs, agentName string
		if rows.Scan(&id, &parentID, &workspaceURIs, &agentName) != nil {
			continue
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		out[id] = antigravitySummaryMeta{
			parentConversationID: strings.TrimSpace(parentID),
			workingDir:           firstWorkspacePathFromURIs(workspaceURIs),
			agentName:            strings.TrimSpace(agentName),
		}
	}
	if err := rows.Err(); err != nil {
		slog.Debug("Antigravity could not read all conversation summaries", "error", err)
	}
	return out
}

func firstWorkspacePathFromURIs(raw string) string {
	var uris []string
	if err := json.Unmarshal([]byte(raw), &uris); err != nil || len(uris) == 0 {
		return ""
	}
	return fileURIToPath(uris[0])
}

func fileURIToPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if u.Host != "" {
		return "//" + u.Host + p
	}
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		return p[1:]
	}
	return p
}

func conversationDBMtimeNS(dbPath string) (int64, bool) {
	info, err := os.Stat(dbPath)
	if err != nil {
		return 0, false
	}
	mtime := info.ModTime().UnixNano()
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil {
		if walMtime := walInfo.ModTime().UnixNano(); walMtime > mtime {
			mtime = walMtime
		}
	}
	return mtime, true
}

func scanAntigravityConversationDB(
	ctx context.Context,
	dbPath string,
	startIdx int64,
	summaries map[string]antigravitySummaryMeta,
	fallbackNow time.Time,
	emit func(agent.UsageRecord) error,
) (int64, bool, error) {
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return startIdx, false, err
	}
	defer func() { _ = db.Close() }()

	cascadeID := strings.TrimSuffix(filepath.Base(dbPath), ".db")
	var metaCascadeID string
	if err := db.QueryRowContext(ctx, `SELECT cascade_id FROM trajectory_meta WHERE cascade_id <> '' LIMIT 1`).Scan(&metaCascadeID); err == nil && strings.TrimSpace(metaCascadeID) != "" {
		cascadeID = strings.TrimSpace(metaCascadeID)
	}

	models, err := conversationModels(ctx, db)
	if err != nil {
		return startIdx, false, err
	}
	meta := summaries[cascadeID]
	rows, err := db.QueryContext(ctx, `SELECT idx, step_type, status, metadata FROM steps WHERE idx >= ? ORDER BY idx ASC`, startIdx)
	if err != nil {
		return startIdx, false, err
	}
	defer func() { _ = rows.Close() }()

	nextStartIdx := startIdx
	sawOpenStep := false
	for rows.Next() {
		var (
			idx      int64
			stepType int64
			status   int64
			rawMeta  []byte
		)
		if err := rows.Scan(&idx, &stepType, &status, &rawMeta); err != nil {
			return nextStartIdx, false, err
		}
		isCompleteStatus := status == antigravityProtoStepStatusDone ||
			status == antigravityProtoStepStatusError ||
			status == antigravityProtoStepStatusCanceled
		if !isCompleteStatus {
			sawOpenStep = true
			continue
		}
		if stepType == antigravityProtoStepTypePlannerResponse && len(rawMeta) > 0 {
			decoded, ok := decodeAntigravityStepMetadataBlob(rawMeta)
			if ok && decoded.modelUsage.hasTokens() {
				stepCascadeID := cascadeID
				if decoded.cascadeID != "" {
					stepCascadeID = decoded.cascadeID
				}
				servingModel := providerkit.FirstNonEmpty(decoded.modelUsage.Model, decoded.generatorModel)
				rec := buildAntigravityUsageRecord(
					stepCascadeID,
					int(idx),
					meta.parentConversationID,
					meta.agentName,
					"",
					models.resolve(servingModel),
					servingModel,
					meta.workingDir,
					decoded.modelUsage,
					decoded.createdAt,
					decoded.completedAt,
					fallbackNow,
					0,
					leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
				)
				rec.ResolveServingToken = servingModel != "" && rec.ModelID != servingModel
				if err := emit(rec); err != nil {
					return nextStartIdx, false, &scanEmitError{err: err}
				}
			}
		}
		if !sawOpenStep && idx+1 > nextStartIdx {
			nextStartIdx = idx + 1
		}
	}
	if err := rows.Err(); err != nil {
		return nextStartIdx, false, err
	}
	return nextStartIdx, true, nil
}

// The executor configuration pairs the model enum with the exact variant
// requested in this conversation. A current catalog may offer different variants.
type conversationModelIDs map[string]string

func (ids conversationModelIDs) resolve(token string) string {
	if id, found := ids[token]; found {
		return id
	}
	if strings.HasPrefix(token, "MODEL_") {
		return ""
	}
	return token
}

func conversationModels(ctx context.Context, db *sql.DB) (conversationModelIDs, error) {
	rows, err := db.QueryContext(ctx, `SELECT data FROM executor_metadata`)
	if err != nil {
		// Some conversation databases contain steps without executor metadata.
		var present bool
		if checkErr := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'executor_metadata')`).Scan(&present); checkErr == nil && !present {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := make(conversationModelIDs)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		// Executor field 10 holds the planner config. Its first field
		// pairs model (1) and modelId (28) in a single message.
		variant := protoBytesField(protoBytesField(raw, 10), 1)
		enum, n := protowire.ConsumeVarint(protoFieldValue(variant, 1, protowire.VarintType))
		id := strings.TrimSpace(string(protoBytesField(variant, 28)))
		if n < 0 || enum == 0 || id == "" || !utf8.ValidString(id) {
			continue
		}
		token := formatAntigravityProtoModelEnum(enum)
		if previous, found := ids[token]; found && previous != id {
			// The step alone cannot distinguish two variants with the same token.
			id = ""
		}
		ids[token] = id
	}
	return ids, rows.Err()
}

func protoBytesField(raw []byte, field protowire.Number) []byte {
	value, _ := protowire.ConsumeBytes(protoFieldValue(raw, field, protowire.BytesType))
	return value
}

func protoFieldValue(raw []byte, field protowire.Number, kind protowire.Type) []byte {
	for len(raw) > 0 {
		num, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return nil
		}
		raw = raw[n:]
		if num == field && typ == kind {
			return raw
		}
		n = protowire.ConsumeFieldValue(num, typ, raw)
		if n < 0 {
			return nil
		}
		raw = raw[n:]
	}
	return nil
}

type decodedStepMetadata struct {
	modelUsage     antigravityModelUsage
	generatorModel string
	createdAt      string
	completedAt    string
	cascadeID      string
}

func decodeAntigravityStepMetadataBlob(raw []byte) (decodedStepMetadata, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return decodedStepMetadata{}, false
	}
	if trimmed[0] == '{' {
		var stepMeta struct {
			ModelUsage               antigravityModelUsage `json:"modelUsage"`
			GeneratorModel           string                `json:"generatorModel"`
			CreatedAt                string                `json:"createdAt"`
			CompletedAt              string                `json:"completedAt"`
			SourceTrajectoryStepInfo struct {
				CascadeID string `json:"cascadeId"`
			} `json:"sourceTrajectoryStepInfo"`
		}
		if err := json.Unmarshal(trimmed, &stepMeta); err != nil {
			return decodedStepMetadata{}, false
		}
		return decodedStepMetadata{
			modelUsage:     stepMeta.ModelUsage,
			generatorModel: stepMeta.GeneratorModel,
			createdAt:      stepMeta.CreatedAt,
			completedAt:    stepMeta.CompletedAt,
			cascadeID:      stepMeta.SourceTrajectoryStepInfo.CascadeID,
		}, true
	}
	return decodeAntigravityStepMetadataProto(raw)
}

// decodeAntigravityStepMetadataProto decodes the protobuf CortexStepMetadata
// blob stored in conversations/<id>.db steps.metadata:
//   - field 1:  createdAt (google.protobuf.Timestamp)
//   - field 8:  completedAt (google.protobuf.Timestamp)
//   - field 9:  modelUsage (ModelUsageInfo)
//   - field 11: generatorModel (enum varint or string)
//   - field 20: sourceTrajectoryStepInfo (field 4 = cascadeId)
func decodeAntigravityStepMetadataProto(b []byte) (decodedStepMetadata, bool) {
	var out decodedStepMetadata
	foundAny := false
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return decodedStepMetadata{}, false
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			val, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
			if ts, ok := decodeProtoTimestampRFC3339(val); ok {
				out.createdAt = ts
				foundAny = true
			}
		case num == 8 && typ == protowire.BytesType:
			val, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
			if ts, ok := decodeProtoTimestampRFC3339(val); ok {
				out.completedAt = ts
				foundAny = true
			}
		case num == 9 && typ == protowire.BytesType:
			val, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
			if mu, ok := decodeAntigravityModelUsageProto(val); ok {
				out.modelUsage = mu
				foundAny = true
			}
		case num == 11 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
			out.generatorModel = formatAntigravityProtoModelEnum(val)
			foundAny = true
		case num == 11 && typ == protowire.BytesType:
			val, m := protowire.ConsumeString(b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
			out.generatorModel = strings.TrimSpace(val)
			foundAny = true
		case num == 20 && typ == protowire.BytesType:
			val, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
			if cid := decodeSourceTrajectoryCascadeID(val); cid != "" {
				out.cascadeID = cid
				foundAny = true
			}
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return decodedStepMetadata{}, false
			}
			b = b[m:]
		}
	}
	return out, foundAny
}

// decodeAntigravityModelUsageProto decodes ModelUsageInfo protobuf fields:
//   - field 1:  model (enum varint or string)
//   - field 2:  inputTokens (varint)
//   - field 3:  outputTokens (varint)
//   - field 4:  cacheWriteTokens (varint)
//   - field 5:  cacheReadTokens (varint)
//   - field 6:  apiProvider (enum varint or string)
//   - field 7:  responseId (string)
//   - field 9:  thinkingOutputTokens (varint)
//   - field 10: responseOutputTokens (varint)
func decodeAntigravityModelUsageProto(b []byte) (antigravityModelUsage, bool) {
	var out antigravityModelUsage
	counts := make(map[string]int64)
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return antigravityModelUsage{}, false
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			out.Model = formatAntigravityProtoModelEnum(val)
		case num == 1 && typ == protowire.BytesType:
			val, m := protowire.ConsumeString(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			out.Model = strings.TrimSpace(val)
		case num == 2 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			counts["inputTokens"] = clampUint64ToInt64(val)
		case num == 3 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			counts["outputTokens"] = clampUint64ToInt64(val)
		case num == 4 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			counts["cacheWriteTokens"] = clampUint64ToInt64(val)
		case num == 5 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			counts["cacheReadTokens"] = clampUint64ToInt64(val)
		case num == 6 && typ == protowire.BytesType:
			val, m := protowire.ConsumeString(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			out.APIProvider = strings.TrimSpace(val)
		case num == 7 && typ == protowire.BytesType:
			val, m := protowire.ConsumeString(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			out.ResponseID = strings.TrimSpace(val)
		case num == 9 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			v := clampUint64ToInt64(val)
			counts["thinkingOutputTokens"] = v
			out.ThinkingOutputTokens = v
			out.HasThinkingOutputTokens = true
		case num == 10 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
			v := clampUint64ToInt64(val)
			counts["responseOutputTokens"] = v
			out.ResponseOutputTokens = v
			out.HasResponseOutputTokens = true
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return antigravityModelUsage{}, false
			}
			b = b[m:]
		}
	}
	if len(counts) > 0 {
		out.Counts = counts
	}
	return out, len(counts) > 0 || out.ResponseID != "" || out.Model != ""
}

func decodeProtoTimestampRFC3339(b []byte) (string, bool) {
	var secs int64
	var nanos int64
	hasSecs := false
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", false
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return "", false
			}
			b = b[m:]
			secs = int64(val)
			hasSecs = true
		case num == 2 && typ == protowire.VarintType:
			val, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return "", false
			}
			b = b[m:]
			nanos = int64(val)
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return "", false
			}
			b = b[m:]
		}
	}
	if !hasSecs || secs <= 0 {
		return "", false
	}
	return time.Unix(secs, nanos).UTC().Format(time.RFC3339Nano), true
}

func decodeSourceTrajectoryCascadeID(b []byte) string {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return ""
		}
		b = b[n:]
		if num == 4 && typ == protowire.BytesType {
			val, m := protowire.ConsumeString(b)
			if m < 0 {
				return ""
			}
			return strings.TrimSpace(val)
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return ""
		}
		b = b[m:]
	}
	return ""
}

func formatAntigravityProtoModelEnum(val uint64) string {
	if val == 0 {
		return ""
	}
	if val >= 1000 && val < 2000 {
		return fmt.Sprintf("MODEL_PLACEHOLDER_M%d", val-1000)
	}
	return "MODEL_" + strconv.FormatUint(val, 10)
}

func clampUint64ToInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}
