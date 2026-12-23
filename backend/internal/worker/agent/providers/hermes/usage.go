package hermes

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	usageReadWork           = "usage"
	usageReseedWork         = "usage-reseed"
	operationReset          = "reset"
	operationClear          = "clear"
	methodBillingState      = "billing.state"
	methodSubscriptionState = "subscription.state"
	methodUsageBars         = "usage.bars"

	// usageSettleDelay is the time after a turn at which the agent reads state.db
	// again. Hermes writes the usage on another thread, and it waits up to 5 seconds
	// for the lock of the database. It also bills the title of a new session after
	// the turn.
	usageSettleDelay = 6 * time.Second
)

// contextReading is the last published context use. Agent.mu guards it.
type contextReading struct {
	used int64
	max  int64
}

// hermesCumulativeCounters tracks the last seeded or emitted cumulative totals
// for fallback delta calculation when state.db is absent. Agent.mu guards it.
type hermesCumulativeCounters struct {
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
	reasoning  int64
	costUSD    float64
	hasCost    bool
	seeded     bool
}

// hermesCompletedTurn captures the metadata of one finished turn for the
// coalesced asynchronous usage reader.
type hermesCompletedTurn struct {
	sessionID   string
	admissionID string
	modelID     string
	occurredAt  time.Time
	durationMS  int64
	usage       *usageCounts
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
var quotaWindows = []struct {
	key        string
	label      string
	windowSecs int64
}{
	{"requests_min", "Requests per minute", 60},
	{"requests_hour", "Requests per hour", 3600},
	{"tokens_min", "Tokens per minute", 60},
	{"tokens_hour", "Tokens per hour", 3600},
}

func validNonNegativeCost(cost *float64) bool {
	return cost != nil && !math.IsNaN(*cost) && !math.IsInf(*cost, 0) && *cost >= 0
}

func (a *Agent) profileDir() string {
	a.mu.Lock()
	override := a.usageProfileOverride
	a.mu.Unlock()
	if override != "" {
		return override
	}
	if a.gateway != nil {
		return a.gateway.profile()
	}
	return ""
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
		providerkit.ReplaceRateLimits(a.sink, windows)
	}
	if !a.discard.Load() {
		now := a.clock.Now().UTC()
		if obs := quotaObservationsFromRateLimits("", report.RateLimit, report.PlanGauge, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, now); len(obs) > 0 {
			a.sink.RecordUsageQuota("", obs)
		}
	}
}

// publishContext publishes the size of the context and total_cost_usd. Hermes
// states no token kinds for the current context: its other counters are totals
// of the session, so ContextUsage stays limited to ContextUsed/ContextMax while
// total_cost_usd broadcasts whenever cost_usd changes.
func (a *Agent) publishContext(usage usageCounts) {
	hasContext := usage.ContextUsed != nil && *usage.ContextUsed >= 0
	hasCost := validNonNegativeCost(usage.CostUSD)

	var (
		next           contextReading
		contextChanged bool
		shrank         bool
		costChanged    bool
		costUSD        float64
	)

	a.mu.Lock()
	if hasContext {
		next = contextReading{used: *usage.ContextUsed, max: a.usage.max}
		if usage.ContextMax != nil && *usage.ContextMax > 0 {
			next.max = *usage.ContextMax
		}
		contextChanged = next != a.usage
		shrank = next.used < a.usage.used
		a.usage = next
	}
	if hasCost {
		costUSD = *usage.CostUSD
		a.gatewayStatesCost = true
		costChanged = a.takeCostLocked(costUSD)
	}
	if usage.hasCumulativeMetrics() {
		copyUsage := usage
		a.latestUsage = &copyUsage
	}
	a.mu.Unlock()

	if shrank {
		a.work.Run(compactionReadWork, a.findCompaction)
	}
	if !contextChanged && !costChanged {
		return
	}
	info := map[string]any{}
	if contextChanged {
		values := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{})
		values[contracts.ContextUsageFieldContextTokens] = next.used
		if next.max > 0 {
			values[contracts.ContextUsageFieldContextWindow] = next.max
		}
		info[contracts.SessionInfoKeyContextUsage] = values
	}
	if costChanged {
		info[contracts.SessionInfoKeyTotalCostUsd] = costUSD
	}
	a.sink.BroadcastSessionInfo(info)
}

// takeCostLocked stores the cost of the session, and reports whether it is new.
// The caller holds mu.
func (a *Agent) takeCostLocked(costUSD float64) bool {
	if a.hasCostUSD && costUSD == a.lastCostUSD {
		return false
	}
	a.hasCostUSD, a.lastCostUSD = true, costUSD
	return true
}

// seedFallbackUsage seeds the fallback cumulative counters from session.resume's
// initial Info.Usage without emitting RecordUsage.
func (a *Agent) seedFallbackUsage(usage usageCounts) {
	if !usage.hasCumulativeMetrics() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if v, ok := usage.inputTokens(); ok {
		a.usageCumulative.input = v
	}
	if v, ok := usage.outputTokens(); ok {
		a.usageCumulative.output = v
	}
	if v, ok := usage.cacheReadTokens(); ok {
		a.usageCumulative.cacheRead = v
	}
	if v, ok := usage.cacheWriteTokens(); ok {
		a.usageCumulative.cacheWrite = v
	}
	if v, ok := usage.reasoningTokens(); ok {
		a.usageCumulative.reasoning = v
	}
	if validNonNegativeCost(usage.CostUSD) {
		a.usageCumulative.costUSD = *usage.CostUSD
		a.usageCumulative.hasCost = true
	}
	a.usageCumulative.seeded = true
	copyUsage := usage
	a.latestUsage = &copyUsage
}

// stateDBPath returns the database of the profile, or "" when no profile is known.
func (a *Agent) stateDBPath() string {
	profile := a.profileDir()
	if profile == "" {
		return ""
	}
	return filepath.Join(profile, "state.db")
}

// seedCommittedUsage stores the usage rows of a session that LeapMux resumes,
// so that its history is never recorded as LEAPMUX_LIVE, and publishes its cost.
func (a *Agent) seedCommittedUsage(ctx context.Context, sessionID string) {
	dbPath := a.stateDBPath()
	if sessionID == "" || dbPath == "" {
		return
	}
	records, _, err := readSessionModelUsage(ctx, dbPath, sessionID)
	if err != nil {
		slog.Debug("hermes could not read the usage of the resumed session from state.db", "agent_id", a.agentID, "error", err)
		return
	}
	a.takeCommittedUsage(sessionID, records)
}

// takeCommittedUsage stores the records of the session, publishes its cost, and
// returns each record that differs from the stored one. A session that the agent
// left has no stored records, so all its records come back. The ledger ignores a
// record that it already has.
//
// The cost is the sum of the rows. That includes the requests of helper tasks,
// such as the title of the session, which the total in the sessions table omits.
// It excludes the subagents, which have sessions of their own. Hermes stores
// zero for a price that it does not know, so a sum of zero gives no cost.
func (a *Agent) takeCommittedUsage(sessionID string, records []agent.UsageRecord) []agent.UsageRecord {
	var costMicros int64
	for _, record := range records {
		costMicros += record.CostUSDMicros
	}
	costUSD := float64(costMicros) / 1e6

	a.mu.Lock()
	if a.sessionID != "" && a.sessionID != sessionID {
		a.mu.Unlock()
		return records
	}
	if a.usageRows == nil {
		a.usageRows = make(map[string]agent.UsageRecord, len(records))
	}
	var changed []agent.UsageRecord
	for _, record := range records {
		if a.usageRows[record.DedupKey] != record {
			a.usageRows[record.DedupKey] = record
			changed = append(changed, record)
		}
	}
	costChanged := costMicros > 0 && !a.gatewayStatesCost && a.takeCostLocked(costUSD)
	a.mu.Unlock()
	if costChanged {
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyTotalCostUsd: costUSD})
	}
	return changed
}

// recordCommittedUsage records what the turns of a session added to state.db. It
// returns false when state.db or its usage table is absent.
func (a *Agent) recordCommittedUsage(sessionID string) bool {
	dbPath := a.stateDBPath()
	if dbPath == "" || sessionID == "" {
		return false
	}
	records, available, err := readSessionModelUsage(a.ctx, dbPath, sessionID)
	if err != nil {
		slog.Debug("hermes could not read session_model_usage from state.db", "agent_id", a.agentID, "error", err)
		return available
	}
	if !available {
		return false
	}
	for _, record := range a.takeCommittedUsage(sessionID, records) {
		if a.discard.Load() {
			break
		}
		if record.WorkingDir == "" {
			record.WorkingDir = a.workingDir
		}
		a.sink.RecordUsage(record)
	}
	return true
}

// rereadUsageLater reads the usage of the session once more after
// usageSettleDelay. A later turn moves that read back. The read runs under the
// key of the first read, so an older reading never replaces a newer one.
func (a *Agent) rereadUsageLater() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped {
		return
	}
	if a.usageReread != nil {
		a.usageReread.Stop()
	}
	a.usageReread = a.clock.AfterFunc(usageSettleDelay, func() {
		a.mu.Lock()
		a.usageRereadDue = true
		a.mu.Unlock()
		a.work.Run(usageReadWork, a.syncCommittedUsage)
	}, "hermes", "usage-reread")
}

// enqueueCompletedTurnUsage records turn metadata and schedules the async
// read-only state.db sync strictly off dispatchMu and mu.
func (a *Agent) enqueueCompletedTurnUsage(admissionID string, durationMS int64, endUsage *usageCounts) {
	if a.discard.Load() {
		return
	}
	var usageCopy *usageCounts
	if endUsage != nil {
		cp := *endUsage
		usageCopy = &cp
	}
	now := a.clock.Now().UTC()
	a.mu.Lock()
	sessionID := a.sessionID
	modelID := a.settings.model.id()
	if usageCopy == nil && a.latestUsage != nil {
		cp := *a.latestUsage
		usageCopy = &cp
	}
	if sessionID != "" {
		a.completedUsageTurns = append(a.completedUsageTurns, hermesCompletedTurn{
			sessionID:   sessionID,
			admissionID: admissionID,
			modelID:     modelID,
			occurredAt:  now,
			durationMS:  durationMS,
			usage:       usageCopy,
		})
	}
	a.mu.Unlock()
	if sessionID != "" {
		a.work.Run(usageReadWork, a.syncCommittedUsage)
	}
}

// syncCommittedUsage reads newly committed session_model_usage rows from
// <profile>/state.db via sqlitedb.OpenReadOnly (off dispatchMu and mu), falling
// back to the seeded monotonic delta tracker only when state.db is absent.
func (a *Agent) syncCommittedUsage() {
	if a.discard.Load() {
		return
	}
	a.mu.Lock()
	turns := a.completedUsageTurns
	a.completedUsageTurns = nil
	currentSession := a.sessionID
	rereadDue := a.usageRereadDue
	a.usageRereadDue = false
	a.mu.Unlock()
	if len(turns) == 0 {
		if rereadDue {
			a.recordCommittedUsage(currentSession)
		}
		return
	}

	// Group turns by sessionID while preserving order so switching or resetting
	// sessions never drops committed turns from an earlier session.
	var sessionOrder []string
	turnsBySession := make(map[string][]hermesCompletedTurn)
	for _, turn := range turns {
		sid := strings.TrimSpace(turn.sessionID)
		if sid == "" {
			sid = currentSession
		}
		if _, exists := turnsBySession[sid]; !exists {
			sessionOrder = append(sessionOrder, sid)
		}
		turnsBySession[sid] = append(turnsBySession[sid], turn)
	}

	for _, sessionID := range sessionOrder {
		sessionTurns := turnsBySession[sessionID]
		if a.recordCommittedUsage(sessionID) {
			if sessionID == currentSession {
				if last := sessionTurns[len(sessionTurns)-1]; last.usage != nil {
					a.seedFallbackUsage(*last.usage)
				}
				a.rereadUsageLater()
			}
			continue
		}

		// Fallback when state.db or session_model_usage is absent: compute monotonic
		// deltas from cumulative usageCounts so append-only events never suffer O(N^2) inflation.
		for _, turn := range sessionTurns {
			if a.discard.Load() {
				return
			}
			a.emitFallbackTurnUsage(turn)
		}
	}
}

func (a *Agent) emitFallbackTurnUsage(turn hermesCompletedTurn) {
	if turn.usage == nil || !turn.usage.hasCumulativeMetrics() {
		return
	}
	u := *turn.usage
	a.mu.Lock()
	prev := a.usageCumulative
	var deltaInput, deltaOutput, deltaCacheRead, deltaCacheWrite, deltaReasoning int64
	if v, ok := u.inputTokens(); ok {
		deltaInput = monotonicDeltaInt64(prev.input, v)
		a.usageCumulative.input = v
	}
	if v, ok := u.outputTokens(); ok {
		deltaOutput = monotonicDeltaInt64(prev.output, v)
		a.usageCumulative.output = v
	}
	if v, ok := u.cacheReadTokens(); ok {
		deltaCacheRead = monotonicDeltaInt64(prev.cacheRead, v)
		a.usageCumulative.cacheRead = v
	}
	if v, ok := u.cacheWriteTokens(); ok {
		deltaCacheWrite = monotonicDeltaInt64(prev.cacheWrite, v)
		a.usageCumulative.cacheWrite = v
	}
	if v, ok := u.reasoningTokens(); ok {
		deltaReasoning = monotonicDeltaInt64(prev.reasoning, v)
		a.usageCumulative.reasoning = v
	}
	var deltaCostUSD float64
	if validNonNegativeCost(u.CostUSD) {
		if prev.hasCost && *u.CostUSD >= prev.costUSD {
			deltaCostUSD = *u.CostUSD - prev.costUSD
		} else {
			deltaCostUSD = *u.CostUSD
		}
		a.usageCumulative.costUSD = *u.CostUSD
		a.usageCumulative.hasCost = true
	}
	a.usageCumulative.seeded = true
	a.mu.Unlock()

	totalTokens := deltaInput + deltaOutput + deltaCacheRead + deltaCacheWrite + deltaReasoning
	costMicros := int64(math.Round(deltaCostUSD * 1e6))
	if totalTokens == 0 && costMicros == 0 {
		return
	}
	dedupKey := turn.sessionID + ":turn:" + turn.admissionID
	if turn.admissionID == "" {
		dedupKey = fmt.Sprintf("%s:turn:%d", turn.sessionID, turn.occurredAt.UnixNano())
	}
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if costMicros > 0 {
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}
	a.sink.RecordUsage(agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           turn.sessionID,
		ModelID:                  turn.modelID,
		WorkingDir:               a.workingDir,
		OccurredAt:               turn.occurredAt,
		UncachedInputTokens:      deltaInput,
		CacheReadTokens:          deltaCacheRead,
		CacheWriteTokens:         deltaCacheWrite,
		NonReasoningOutputTokens: deltaOutput,
		ReasoningTokens:          deltaReasoning,
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
		LatencyMS:                turn.durationMS,
	})
}

func monotonicDeltaInt64(prev, curr int64) int64 {
	if curr < 0 {
		return 0
	}
	if curr >= prev {
		return curr - prev
	}
	// Counter reset on the provider side.
	return curr
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by querying Hermes
// billing.state, subscription.state, usage.bars, and model.options providers[].usage.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	if a.gateway == nil || a.IsStopped() {
		return agent.UsageQuotaPollResult{}, errAgentStopped
	}
	sessionID := a.session()
	now := a.clock.Now().UTC()
	params := map[string]any{}
	if sessionID != "" {
		params["session_id"] = sessionID
	}

	var (
		res       agent.UsageQuotaPollResult
		primary   *agent.UsageAccountInfo
		anyOK     bool
		lastError error
	)

	recordErr := func(err error) {
		if err == nil {
			anyOK = true
			return
		}
		if _, refused := refusalReason(err); !refused {
			lastError = err
		}
	}

	var (
		billingRaw json.RawMessage
		billingErr error
		subRaw     json.RawMessage
		subErr     error
		barsRaw    json.RawMessage
		barsErr    error
		options    modelOptions
		optionsErr error
		wg         sync.WaitGroup
	)
	wg.Add(4)
	go func() {
		defer wg.Done()
		billingErr = a.gateway.call(ctx, methodBillingState, params, &billingRaw)
	}()
	go func() {
		defer wg.Done()
		subErr = a.gateway.call(ctx, methodSubscriptionState, params, &subRaw)
	}()
	go func() {
		defer wg.Done()
		barsErr = a.gateway.call(ctx, methodUsageBars, params, &barsRaw)
	}()
	go func() {
		defer wg.Done()
		optionsErr = a.gateway.call(ctx, methodModelOptions, params, &options)
	}()
	wg.Wait()

	// 1. billing.state
	if billingErr != nil {
		recordErr(billingErr)
	} else {
		anyOK = true
		acct, obs := parseBillingState(billingRaw, now)
		primary = mergeUsageAccount(primary, acct)
		res.Snapshots = append(res.Snapshots, obs...)
	}

	// 2. subscription.state
	if subErr != nil {
		recordErr(subErr)
	} else {
		anyOK = true
		acct, obs := parseSubscriptionState(subRaw, now)
		primary = mergeUsageAccount(primary, acct)
		res.Snapshots = append(res.Snapshots, obs...)
	}

	// 3. usage.bars
	if barsErr != nil {
		recordErr(barsErr)
	} else {
		anyOK = true
		obs := parseUsageBars(barsRaw, "", now)
		res.Snapshots = append(res.Snapshots, obs...)
	}

	// 4. model.options providers[].usage (including multi-account ProviderUsageAccount.{id,label})
	if optionsErr != nil {
		recordErr(optionsErr)
	} else {
		anyOK = true
		primaryFromOpts, providerObs, extraAccounts := extractModelOptionsUsage(options, now)
		primary = mergeUsageAccount(primary, primaryFromOpts)
		res.Snapshots = append(res.Snapshots, providerObs...)
		for _, extra := range extraAccounts {
			if extra.account.IdentityKey != "" {
				a.sink.RecordUsageAccount(extra.account)
				if len(extra.snapshots) > 0 {
					a.sink.RecordUsageQuota(extra.account.IdentityKey, extra.snapshots)
				}
			}
		}
	}

	res.Account = primary
	if !anyOK && lastError != nil {
		return agent.UsageQuotaPollResult{}, lastError
	}
	return res, nil
}

type extraAccountQuota struct {
	account   agent.UsageAccountInfo
	snapshots []agent.UsageQuotaObservation
}

func parseBillingState(raw json.RawMessage, now time.Time) (*agent.UsageAccountInfo, []agent.UsageQuotaObservation) {
	var state struct {
		AccountID       string     `json:"account_id"`
		ID              string     `json:"id"`
		Label           string     `json:"label"`
		Email           string     `json:"email"`
		PlanTier        string     `json:"plan_tier"`
		Plan            string     `json:"plan"`
		AuthMode        string     `json:"auth_mode"`
		OrgName         string     `json:"org_name"`
		Currency        string     `json:"currency"`
		BalanceUSD      *float64   `json:"balance_usd"`
		CreditBalance   *float64   `json:"credit_balance"`
		CreditLimit     *float64   `json:"credit_limit"`
		SpentUSD        *float64   `json:"spent_usd"`
		LimitUSD        *float64   `json:"limit_usd"`
		Status          string     `json:"status"`
		ResetsOn        string     `json:"resets_on"`
		ResetsAtMillis  *float64   `json:"resets_at_ms"`
		ResetsAtSeconds *float64   `json:"resets_at"`
		PlanGauge       *planGauge `json:"plan_gauge"`
		Bars            []usageBar `json:"bars"`
		Windows         []usageBar `json:"windows"`
	}
	if json.Unmarshal(raw, &state) != nil {
		return nil, nil
	}
	acct := buildHermesAccount(providerkit.FirstNonEmpty(state.AccountID, state.ID), state.Label, state.Email, providerkit.FirstNonEmpty(state.PlanTier, state.Plan), state.AuthMode, state.OrgName)
	var obs []agent.UsageQuotaObservation
	currency := providerkit.FirstNonEmpty(state.Currency, "USD")

	if validNonNegativeCost(state.SpentUSD) || validNonNegativeCost(state.LimitUSD) {
		var usedMicros, limitMicros int64
		if validNonNegativeCost(state.SpentUSD) {
			usedMicros = providerkit.FloatToMicros(*state.SpentUSD)
		}
		if validNonNegativeCost(state.LimitUSD) {
			limitMicros = providerkit.FloatToMicros(*state.LimitUSD)
		}
		primitive := leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND
		if limitMicros > 0 {
			primitive = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
		}
		var util *float64
		status := parseQuotaStatusString(state.Status)
		if limitMicros > 0 {
			u := float64(usedMicros) / float64(limitMicros)
			util = &u
			if status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNSPECIFIED {
				status = providerkit.UsageQuotaStatusForUtilization(u)
			}
		} else if status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNSPECIFIED {
			status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:         "billing:spend",
			PrimitiveKind:     primitive,
			Label:             "Billing spend",
			RateLimitType:     "billing_spend",
			Utilization:       util,
			AmountUsedMicros:  usedMicros,
			AmountLimitMicros: limitMicros,
			AmountCurrency:    currency,
			Status:            status,
			ResetsAt:          parseOptionalResetTime(state.ResetsAtMillis, state.ResetsAtSeconds),
			ResetsOn:          state.ResetsOn,
			SourceProvenance:  leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
			ObservedAt:        now,
		})
	}
	if validNonNegativeCost(state.BalanceUSD) || validNonNegativeCost(state.CreditBalance) {
		bal := state.BalanceUSD
		if bal == nil {
			bal = state.CreditBalance
		}
		balMicros := providerkit.FloatToMicros(*bal)
		var limitMicros int64
		if validNonNegativeCost(state.CreditLimit) {
			limitMicros = providerkit.FloatToMicros(*state.CreditLimit)
		}
		var usedMicros int64
		var util *float64
		remMicros := balMicros
		if limitMicros > 0 {
			usedMicros = max(0, limitMicros-balMicros)
			u := float64(usedMicros) / float64(limitMicros)
			util = &u
		}
		status := parseQuotaStatusString(state.Status)
		if status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNSPECIFIED {
			switch {
			case util != nil:
				status = providerkit.UsageQuotaStatusForUtilization(*util)
			case balMicros == 0:
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
			default:
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
			}
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:             "billing:credits",
			PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:                 "Credit balance",
			RateLimitType:         "credit_balance",
			Utilization:           util,
			AmountUsedMicros:      usedMicros,
			AmountLimitMicros:     limitMicros,
			AmountRemainingMicros: &remMicros,
			AmountCurrency:        currency,
			Status:                status,
			ResetsAt:              parseOptionalResetTime(state.ResetsAtMillis, state.ResetsAtSeconds),
			ResetsOn:              state.ResetsOn,
			SourceProvenance:      leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
			ObservedAt:            now,
		})
	}
	if state.PlanGauge != nil {
		obs = append(obs, quotaObservationsFromRateLimits("", nil, state.PlanGauge, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
	}
	obs = append(obs, observationsFromUsageBars("", state.Bars, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
	obs = append(obs, observationsFromUsageBars("", state.Windows, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
	return acct, obs
}

func parseSubscriptionState(raw json.RawMessage, now time.Time) (*agent.UsageAccountInfo, []agent.UsageQuotaObservation) {
	var state struct {
		AccountID string                     `json:"account_id"`
		ID        string                     `json:"id"`
		Label     string                     `json:"label"`
		Email     string                     `json:"email"`
		PlanTier  string                     `json:"plan_tier"`
		Plan      string                     `json:"plan"`
		Tier      string                     `json:"tier"`
		AuthMode  string                     `json:"auth_mode"`
		OrgName   string                     `json:"org_name"`
		PlanGauge *planGauge                 `json:"plan_gauge"`
		RateLimit map[string]json.RawMessage `json:"rate_limit"`
		Bars      []usageBar                 `json:"bars"`
		Windows   []usageBar                 `json:"windows"`
	}
	if json.Unmarshal(raw, &state) != nil {
		return nil, nil
	}
	acct := buildHermesAccount(providerkit.FirstNonEmpty(state.AccountID, state.ID), state.Label, state.Email, providerkit.FirstNonEmpty(state.PlanTier, state.Plan, state.Tier), state.AuthMode, state.OrgName)
	obs := quotaObservationsFromRateLimits("", state.RateLimit, state.PlanGauge, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)
	obs = append(obs, observationsFromUsageBars("", state.Bars, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
	obs = append(obs, observationsFromUsageBars("", state.Windows, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
	return acct, obs
}

func parseUsageBars(raw json.RawMessage, prefix string, now time.Time) []agent.UsageQuotaObservation {
	var envelope struct {
		Bars      []usageBar `json:"bars"`
		Windows   []usageBar `json:"windows"`
		Gauges    []usageBar `json:"gauges"`
		PlanGauge *planGauge `json:"plan_gauge"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		var obs []agent.UsageQuotaObservation
		obs = append(obs, observationsFromUsageBars(prefix, envelope.Bars, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
		obs = append(obs, observationsFromUsageBars(prefix, envelope.Windows, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
		obs = append(obs, observationsFromUsageBars(prefix, envelope.Gauges, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
		if envelope.PlanGauge != nil {
			obs = append(obs, quotaObservationsFromRateLimits(prefix, nil, envelope.PlanGauge, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
		}
		if len(obs) > 0 {
			return obs
		}
	}
	var list []usageBar
	if json.Unmarshal(raw, &list) == nil {
		return observationsFromUsageBars(prefix, list, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)
	}
	return nil
}

func extractModelOptionsUsage(options modelOptions, now time.Time) (*agent.UsageAccountInfo, []agent.UsageQuotaObservation, []extraAccountQuota) {
	var (
		primary    *agent.UsageAccountInfo
		primaryObs []agent.UsageQuotaObservation
		extras     []extraAccountQuota
	)
	for _, provider := range options.Providers {
		if provider.Usage == nil {
			continue
		}
		u := provider.Usage
		accounts := make([]providerUsageAccount, 0, len(u.Accounts)+1)
		if len(u.Accounts) > 0 {
			accounts = append(accounts, u.Accounts...)
		} else if u.Account != nil {
			accounts = append(accounts, *u.Account)
		} else if u.ID != "" || u.Label != "" || u.Email != "" || u.PlanGauge != nil || len(u.RateLimit) > 0 || len(u.Bars) > 0 || len(u.Windows) > 0 {
			accounts = append(accounts, providerUsageAccount{
				ID:        u.ID,
				Label:     u.Label,
				Email:     u.Email,
				PlanTier:  u.PlanTier,
				AuthMode:  u.AuthMode,
				Active:    provider.Slug == options.Provider,
				PlanGauge: u.PlanGauge,
				RateLimit: u.RateLimit,
				Bars:      u.Bars,
				Windows:   u.Windows,
			})
		}

		// Provider-level bars/gauges not tied to a nested account.
		if len(u.Accounts) > 0 || u.Account != nil {
			prefix := provider.Slug
			primaryObs = append(primaryObs, quotaObservationsFromRateLimits(prefix, u.RateLimit, u.PlanGauge, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
			primaryObs = append(primaryObs, observationsFromUsageBars(prefix, u.Bars, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
			primaryObs = append(primaryObs, observationsFromUsageBars(prefix, u.Windows, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
		}

		for _, entry := range accounts {
			accountID := entry.ID
			if accountID != "" && provider.Slug != "" {
				accountID = provider.Slug + ":" + accountID
			} else if accountID == "" && provider.Slug != "" && entry.Label != "" {
				accountID = provider.Slug + ":" + strings.ToLower(strings.TrimSpace(entry.Label))
			}
			acct := buildHermesAccount(accountID, entry.Label, entry.Email, entry.PlanTier, entry.AuthMode, provider.Name)
			prefix := provider.Slug
			if entry.ID != "" {
				if prefix != "" {
					prefix += ":" + entry.ID
				} else {
					prefix = entry.ID
				}
			}
			obs := quotaObservationsFromRateLimits(prefix, entry.RateLimit, entry.PlanGauge, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)
			obs = append(obs, observationsFromUsageBars(prefix, entry.Bars, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
			obs = append(obs, observationsFromUsageBars(prefix, entry.Windows, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)...)
			if primary == nil && acct != nil && (entry.Active || len(accounts) == 1) {
				primary = acct
				primaryObs = append(primaryObs, obs...)
			} else if acct != nil {
				extras = append(extras, extraAccountQuota{account: *acct, snapshots: obs})
			} else {
				primaryObs = append(primaryObs, obs...)
			}
		}
	}
	return primary, primaryObs, extras
}

func buildHermesAccount(id, label, email, planTier, authMode, orgName string) *agent.UsageAccountInfo {
	id = strings.TrimSpace(id)
	label = strings.TrimSpace(label)
	email = strings.TrimSpace(email)
	planTier = strings.TrimSpace(planTier)
	authMode = strings.TrimSpace(authMode)
	orgName = strings.TrimSpace(orgName)

	redacted := providerkit.RedactEmail(email)
	identityKey := ""
	switch {
	case id != "":
		identityKey = "hermes:" + id
	case email != "":
		identityKey = "hermes:" + providerkit.HashEmailForIdentity(email)
	case planTier != "":
		identityKey = "hermes:plan:" + strings.ToLower(planTier)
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

func mergeUsageAccount(dst, src *agent.UsageAccountInfo) *agent.UsageAccountInfo {
	if src == nil {
		return dst
	}
	if dst == nil {
		cp := *src
		return &cp
	}
	if dst.IdentityKey == "" {
		dst.IdentityKey = src.IdentityKey
	}
	if dst.DisplayLabel == "" {
		dst.DisplayLabel = src.DisplayLabel
	}
	if dst.EmailRedacted == "" {
		dst.EmailRedacted = src.EmailRedacted
	}
	if dst.PlanTier == "" {
		dst.PlanTier = src.PlanTier
	}
	if dst.AuthMode == "" {
		dst.AuthMode = src.AuthMode
	}
	if dst.OrgName == "" {
		dst.OrgName = src.OrgName
	}
	return dst
}

func observationsFromUsageBars(prefix string, bars []usageBar, provenance leapmuxv1.UsageQuotaProvenance, now time.Time) []agent.UsageQuotaObservation {
	var obs []agent.UsageQuotaObservation
	for _, bar := range bars {
		key := providerkit.FirstNonEmpty(bar.Key, bar.ID, bar.RateLimitType)
		if key == "" {
			continue
		}
		bucketKey := key
		if prefix != "" {
			bucketKey = prefix + ":" + key
		}
		var (
			util        *float64
			usedMicros  int64
			limitMicros int64
			primitive   = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW
		)
		switch {
		case validNonNegativeCost(bar.UsedBasisPoints):
			u := *bar.UsedBasisPoints / 10000
			util = &u
		case validNonNegativeCost(bar.UsedPercent):
			u := *bar.UsedPercent / 100
			util = &u
		case validNonNegativeCost(bar.Utilization):
			u := *bar.Utilization
			util = &u
		case validNonNegativeCost(bar.Used) && validNonNegativeCost(bar.Limit) && *bar.Limit > 0:
			u, ok := providerkit.SafeUtilization(*bar.Used, *bar.Limit)
			if !ok {
				continue
			}
			util = &u
			if bar.Currency != "" {
				primitive = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
				usedMicros = providerkit.FloatToMicros(*bar.Used)
				limitMicros = providerkit.FloatToMicros(*bar.Limit)
			}
		default:
			continue
		}
		status := parseQuotaStatusString(bar.Status)
		if status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNSPECIFIED {
			status = providerkit.UsageQuotaStatusForUtilization(*util)
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:          bucketKey,
			PrimitiveKind:      primitive,
			Label:              providerkit.FirstNonEmpty(bar.Label, key),
			RateLimitType:      providerkit.FirstNonEmpty(bar.RateLimitType, key),
			Utilization:        util,
			AmountUsedMicros:   usedMicros,
			AmountLimitMicros:  limitMicros,
			AmountCurrency:     bar.Currency,
			Status:             status,
			ResetsAt:           parseOptionalResetTime(bar.ResetsAtMillis, bar.ResetsAtSeconds),
			ResetsOn:           bar.ResetsOn,
			IsUsingOverage:     bar.IsUsingOverage,
			SourceProvenance:   provenance,
			WindowDurationSecs: bar.WindowDurationSecs,
			ObservedAt:         now,
		})
	}
	return obs
}

func quotaObservationsFromRateLimits(prefix string, windows map[string]json.RawMessage, plan *planGauge, provenance leapmuxv1.UsageQuotaProvenance, now time.Time) []agent.UsageQuotaObservation {
	var obs []agent.UsageQuotaObservation
	for _, known := range quotaWindows {
		raw, reported := windows[known.key]
		if !reported {
			continue
		}
		var window quotaWindow
		if json.Unmarshal(raw, &window) != nil || math.IsNaN(window.Limit) || math.IsInf(window.Limit, 0) || window.Limit <= 0 || !validNonNegativeCost(window.Remaining) {
			continue
		}
		used, ok := providerkit.SafeUtilization(max(0, window.Limit-*window.Remaining), window.Limit)
		if !ok {
			continue
		}
		bucketKey := known.key
		if prefix != "" {
			bucketKey = prefix + ":" + known.key
		}
		var resetsAt *time.Time
		if window.ResetSeconds > 0 && window.CapturedAt > 0 {
			if t, ok := providerkit.UnixFloatToTime(window.CapturedAt + window.ResetSeconds); ok {
				resetsAt = &t
			}
		}
		observedAt := now
		if window.CapturedAt > 0 {
			if t, ok := providerkit.UnixFloatToTime(window.CapturedAt); ok {
				observedAt = t
			}
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:          bucketKey,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              known.label,
			RateLimitType:      known.key,
			Utilization:        &used,
			Status:             providerkit.UsageQuotaStatusForUtilization(used),
			ResetsAt:           resetsAt,
			SourceProvenance:   provenance,
			WindowDurationSecs: known.windowSecs,
			ObservedAt:         observedAt,
		})
	}
	if plan != nil && plan.ID != "" && validNonNegativeCost(plan.UsedBasisPoints) {
		used := *plan.UsedBasisPoints / 10000
		bucketKey := "plan:" + plan.ID
		if prefix != "" {
			bucketKey = prefix + ":" + bucketKey
		}
		var resetsAt *time.Time
		if validNonNegativeCost(plan.ResetsAtMillis) && *plan.ResetsAtMillis > 0 && *plan.ResetsAtMillis < float64(math.MaxInt64) {
			t := time.UnixMilli(int64(*plan.ResetsAtMillis)).UTC()
			resetsAt = &t
		}
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:        bucketKey,
			PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:            providerkit.FirstNonEmpty(plan.Label, plan.ID),
			RateLimitType:    "plan:" + plan.ID,
			Utilization:      &used,
			Status:           providerkit.UsageQuotaStatusForUtilization(used),
			ResetsAt:         resetsAt,
			SourceProvenance: provenance,
			ObservedAt:       now,
		})
	}
	return obs
}

func parseQuotaStatusString(raw string) leapmuxv1.UsageQuotaStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allowed", "ok", "active":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	case "allowed_warning", "warning":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	case "exceeded", "exhausted", "blocked", "rate_limited":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	case "unknown":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
	default:
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNSPECIFIED
	}
}

func parseOptionalResetTime(millis, seconds *float64) *time.Time {
	if validNonNegativeCost(millis) && *millis > 0 && *millis < float64(math.MaxInt64) {
		t := time.UnixMilli(int64(*millis)).UTC()
		return &t
	}
	if validNonNegativeCost(seconds) && *seconds > 0 && *seconds < float64(math.MaxInt64) {
		t := time.Unix(int64(*seconds), 0).UTC()
		return &t
	}
	return nil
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
		if json.Unmarshal(raw, &window) != nil || math.IsNaN(window.Limit) || math.IsInf(window.Limit, 0) || window.Limit <= 0 || !validNonNegativeCost(window.Remaining) {
			recovered = false
			continue
		}
		recovered = recovered && *window.Remaining > 0
		used, ok := providerkit.SafeUtilization(max(0, window.Limit-*window.Remaining), window.Limit)
		if !ok {
			recovered = false
			continue
		}
		info := rateLimit(known.key, known.label, used)
		// Hermes reads a plain number of seconds, so a reset such as `20s` arrives as
		// 0. That is no reset time.
		if window.ResetSeconds > 0 && window.CapturedAt > 0 {
			if t, ok := providerkit.UnixFloatToTime(window.CapturedAt + window.ResetSeconds); ok {
				info[contracts.RateLimitFieldResetsAt] = t.Unix()
			}
		}
		values[known.key] = info
	}
	if plan != nil {
		if plan.ID == "" || !validNonNegativeCost(plan.UsedBasisPoints) {
			return values, false
		}
		recovered = recovered && *plan.UsedBasisPoints < 10000
		key := "plan:" + plan.ID
		info := rateLimit(key, plan.Label, *plan.UsedBasisPoints/10000)
		if validNonNegativeCost(plan.ResetsAtMillis) && *plan.ResetsAtMillis > 0 && *plan.ResetsAtMillis < float64(math.MaxInt64) {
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

func formatSessionRowDedupKey(sessionID string, rowID int64) string {
	return sessionID + ":" + strconv.FormatInt(rowID, 10)
}
