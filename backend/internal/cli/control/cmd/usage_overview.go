package cmd

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

type usageProviderSummaryRow struct {
	Provider      string `json:"provider" table:"PROVIDER"`
	TotalTokens   int64  `json:"total_tokens" table:"TOKENS"`
	OverageTokens int64  `json:"overage_tokens,omitempty"`
	InputTokens   int64  `json:"uncached_input_tokens"`
	CacheRead     int64  `json:"cache_read_tokens"`
	CacheWrite    int64  `json:"cache_write_tokens"`
	OutputTokens  int64  `json:"output_tokens"`
	Reasoning     int64  `json:"reasoning_tokens"`
	CacheHit      string `json:"cache_hit" table:"CACHE HIT"`
	Turns         int64  `json:"turns" table:"TURNS"`
	Cost          string `json:"cost" table:"EST. COST"`
	CostUSDMicros int64  `json:"cost_usd_micros"`
	Credits       string `json:"credits,omitempty" table:"CREDITS"`
}

type usageModelSummaryRow struct {
	Provider      string `json:"provider" table:"PROVIDER"`
	Model         string `json:"model" table:"MODEL"`
	TotalTokens   int64  `json:"total_tokens" table:"TOKENS"`
	OverageTokens int64  `json:"overage_tokens,omitempty"`
	Turns         int64  `json:"turns" table:"TURNS"`
	Cost          string `json:"cost" table:"EST. COST"`
	CostUSDMicros int64  `json:"cost_usd_micros"`
	CostSource    string `json:"cost_source" table:"SOURCE,dim"`
}

type usageOverviewResult struct {
	Range                  string                    `json:"range"`
	StartRFC3339           string                    `json:"start_rfc3339"`
	EndRFC3339             string                    `json:"end_rfc3339"`
	Scope                  string                    `json:"scope"`
	WorkersQueried         int                       `json:"workers_queried"`
	TotalTokens            int64                     `json:"total_tokens"`
	OverageTokens          int64                     `json:"overage_tokens,omitempty"`
	UncachedInputTokens    int64                     `json:"uncached_input_tokens"`
	CacheReadTokens        int64                     `json:"cache_read_tokens"`
	CacheWriteTokens       int64                     `json:"cache_write_tokens"`
	OutputTokens           int64                     `json:"output_tokens"`
	ReasoningTokens        int64                     `json:"reasoning_tokens"`
	CacheHitPercent        float64                   `json:"cache_hit_percent"`
	EstimatedCostUSD       float64                   `json:"estimated_cost_usd"`
	EstimatedCostUSDMicros int64                     `json:"estimated_cost_usd_micros"`
	PricedPercent          float64                   `json:"priced_percent"`
	CacheSavingsUSDMicros  int64                     `json:"cache_savings_usd_micros,omitempty"`
	PriorPeriodTokens      int64                     `json:"prior_period_tokens,omitempty"`
	PriorPeriodCostMicros  int64                     `json:"prior_period_cost_usd_micros,omitempty"`
	Sessions               int64                     `json:"sessions"`
	Turns                  int64                     `json:"turns"`
	SubagentRuns           int64                     `json:"subagent_runs,omitempty"`
	Providers              []usageProviderSummaryRow `json:"providers"`
	Models                 []usageModelSummaryRow    `json:"models,omitempty"`
	WorkerWarnings         []usageWorkerWarning      `json:"worker_warnings,omitempty"`
}

func (r usageOverviewResult) QuietLines() []string {
	lines := make([]string, 0, len(r.Providers))
	for _, p := range r.Providers {
		lines = append(lines, p.Provider)
	}
	return lines
}

type usageWorkerOverview struct {
	workerID string
	resp     *leapmuxv1.QueryUsageOverviewResponse
}

func runUsageOverview(inv *cli.Invocation) (any, error) {
	filter, rng, scopeLabel, err := buildUsageFilter(inv)
	if err != nil {
		return nil, err
	}
	s, err := openUsageSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	plan, err := resolveUsageWorkers(s)
	if err != nil {
		return nil, err
	}

	req := &leapmuxv1.QueryUsageOverviewRequest{
		Filter:             filter,
		IncludePriorPeriod: true,
	}
	rawResults := fanOutUsageWorkers(s.ctx, s.c, plan.workerIDs, func(callCtx context.Context, workerID string, w workerCall) (usageWorkerOverview, error) {
		var resp leapmuxv1.QueryUsageOverviewResponse
		if callErr := w.Call(callCtx, leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, req, &resp); callErr != nil {
			return usageWorkerOverview{}, callErr
		}
		return usageWorkerOverview{workerID: workerID, resp: &resp}, nil
	})

	responses, warnings, err := collectUsageWorkerResults(plan, rawResults)
	if err != nil {
		return nil, err
	}

	// Detect shared-filesystem overlap across online Workers and fetch only
	// event-level dedup digests for overlapping Workers.
	overlapping := detectOverlappingWorkers(responses)
	if len(overlapping) > 0 && filter.GetScope() != leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY {
		dedupReq := &leapmuxv1.QueryUsageOverviewRequest{
			Filter:              filter,
			IncludePriorPeriod:  true,
			IncludeDedupDigests: true,
			DigestsOnly:         true,
		}
		dedupResults := fanOutUsageWorkers(s.ctx, s.c, overlapping, func(callCtx context.Context, _ string, w workerCall) (*leapmuxv1.QueryUsageOverviewResponse, error) {
			var resp leapmuxv1.QueryUsageOverviewResponse
			if callErr := w.Call(callCtx, leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, dedupReq, &resp); callErr != nil {
				return nil, callErr
			}
			return &resp, nil
		})
		byID := make(map[string]*leapmuxv1.QueryUsageOverviewResponse, len(dedupResults))
		for _, res := range dedupResults {
			if res.err == nil && res.value != nil {
				byID[res.workerID] = res.value
			}
		}
		for i := range responses {
			if updated, ok := byID[responses[i].workerID]; ok {
				if responses[i].resp == nil {
					responses[i].resp = updated
				} else {
					responses[i].resp.DedupDigests = updated.GetDedupDigests()
					responses[i].resp.PriorPeriodDedupDigests = updated.GetPriorPeriodDedupDigests()
				}
			}
		}
	}

	out := aggregateUsageOverview(rng, scopeLabel, responses, warnings)
	emitUsageWarnings(inv, warnings, len(responses))
	return out, nil
}

func detectOverlappingWorkers(responses []usageWorkerOverview) []string {
	if len(responses) < 2 {
		return nil
	}
	sessionWorkers := map[string][]string{}
	for _, r := range responses {
		for _, key := range r.resp.GetSessionKeys() {
			if key == "" {
				continue
			}
			sessionWorkers[key] = append(sessionWorkers[key], r.workerID)
		}
	}
	overlapSet := map[string]bool{}
	for _, workers := range sessionWorkers {
		if len(workers) > 1 {
			for _, wid := range workers {
				overlapSet[wid] = true
			}
		}
	}
	if len(overlapSet) == 0 {
		return nil
	}
	out := make([]string, 0, len(overlapSet))
	for wid := range overlapSet {
		out = append(out, wid)
	}
	slices.Sort(out)
	return out
}

type usageCostAgg struct {
	costMicros   int64
	pricedTokens int64
	totalTokens  int64
	hasEstimate  bool
	hasCredits   bool
	hasUnpriced  bool
}

func (a *usageCostAgg) add(costMicros int64, source leapmuxv1.UsageCostSource, bucketPricedTokens, totalTokens, creditsMicros int64) {
	a.costMicros += costMicros
	a.pricedTokens += bucketPricedTokens
	a.totalTokens += totalTokens
	switch {
	case isEstimatedUsageCostSource(source):
		a.hasEstimate = true
	case source == leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY:
		a.hasCredits = true
	case source == leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED:
		a.hasUnpriced = true
	}
	if creditsMicros > 0 {
		a.hasCredits = true
	}
	if totalTokens > 0 && bucketPricedTokens < totalTokens && source != leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY {
		a.hasUnpriced = true
	}
}

type providerAgg struct {
	provider      leapmuxv1.AgentProvider
	uncachedInput int64
	cacheRead     int64
	cacheWrite    int64
	output        int64
	reasoning     int64
	totalTokens   int64
	overageTokens int64
	turns         int64
	cost          usageCostAgg
	creditsMicros int64
	creditsUnit   string
}

type modelAgg struct {
	provider      leapmuxv1.AgentProvider
	model         string
	totalTokens   int64
	overageTokens int64
	turns         int64
	cost          usageCostAgg
	costSource    leapmuxv1.UsageCostSource
}

type eventDedupKey struct {
	provider leapmuxv1.AgentProvider
	dedupKey string
}

func aggregateUsageOverview(
	rng usageRange,
	scopeLabel string,
	responses []usageWorkerOverview,
	warnings []usageWorkerWarning,
) usageOverviewResult {
	out := usageOverviewResult{
		Range:          rng.Label,
		StartRFC3339:   rng.StartRFC3339,
		EndRFC3339:     rng.EndRFC3339,
		Scope:          scopeLabel,
		WorkersQueried: len(responses),
		Providers:      []usageProviderSummaryRow{},
		WorkerWarnings: warnings,
	}
	if len(responses) == 0 {
		return out
	}

	providers := map[leapmuxv1.AgentProvider]*providerAgg{}
	models := map[string]*modelAgg{}
	var pricedTokens int64

	addTokens := func(
		provider leapmuxv1.AgentProvider,
		model string,
		tokens *leapmuxv1.UsageTokenBuckets,
		totalTokens int64,
		overageTokens int64,
		turns int64,
		costMicros int64,
		costSource leapmuxv1.UsageCostSource,
		bucketPricedTokens int64,
		cacheSavingsMicros int64,
		creditsMicros int64,
		creditsUnit string,
	) {
		uncached := tokens.GetUncachedInputTokens()
		cacheRead := tokens.GetCacheReadTokens()
		cacheWrite := tokens.GetCacheWriteTokens()
		output := tokens.GetNonReasoningOutputTokens()
		reasoning := tokens.GetReasoningTokens()
		if totalTokens == 0 {
			totalTokens = uncached + cacheRead + cacheWrite + output + reasoning
		}

		out.UncachedInputTokens += uncached
		out.CacheReadTokens += cacheRead
		out.CacheWriteTokens += cacheWrite
		out.OutputTokens += output
		out.ReasoningTokens += reasoning
		out.TotalTokens += totalTokens
		out.OverageTokens += overageTokens
		out.Turns += turns
		out.EstimatedCostUSDMicros += costMicros
		out.CacheSavingsUSDMicros += cacheSavingsMicros
		pricedTokens += bucketPricedTokens

		pa := providers[provider]
		if pa == nil {
			pa = &providerAgg{provider: provider}
			providers[provider] = pa
		}
		pa.uncachedInput += uncached
		pa.cacheRead += cacheRead
		pa.cacheWrite += cacheWrite
		pa.output += output
		pa.reasoning += reasoning
		pa.totalTokens += totalTokens
		pa.overageTokens += overageTokens
		pa.turns += turns
		pa.cost.add(costMicros, costSource, bucketPricedTokens, totalTokens, creditsMicros)
		if creditsMicros > 0 {
			if pa.creditsUnit == "" || pa.creditsUnit == creditsUnit {
				pa.creditsMicros += creditsMicros
				pa.creditsUnit = creditsUnit
			}
		}

		modelName := strings.TrimSpace(model)
		if modelName == "" {
			modelName = "(unknown)"
		}
		mk := strconv.Itoa(int(provider)) + ":" + modelName
		ma := models[mk]
		if ma == nil {
			ma = &modelAgg{
				provider:   provider,
				model:      modelName,
				costSource: costSource,
			}
			models[mk] = ma
		}
		ma.totalTokens += totalTokens
		ma.overageTokens += overageTokens
		ma.turns += turns
		ma.cost.add(costMicros, costSource, bucketPricedTokens, totalTokens, creditsMicros)
		if ma.costSource == leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNSPECIFIED ||
			ma.costSource == leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED {
			ma.costSource = costSource
		}
	}

	// Separate current-period and prior-period dedup digest ingestion
	// independently so Workers with prior-period-only overlap still deduplicate
	// prior-period totals.
	seenEvents := map[eventDedupKey]*leapmuxv1.UsageEventDedupDigest{}
	seenPrior := map[eventDedupKey]*leapmuxv1.UsagePriorDedupDigest{}
	hasCurrentDedup := false
	hasPriorDedup := false

	for _, r := range responses {
		resp := r.resp
		if len(resp.GetDedupDigests()) > 0 {
			hasCurrentDedup = true
			for _, ev := range resp.GetDedupDigests() {
				k := eventDedupKey{provider: ev.GetAgentProvider(), dedupKey: ev.GetDedupKey()}
				existing, ok := seenEvents[k]
				if !ok || (existing.GetSourceOrigin() != leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE &&
					ev.GetSourceOrigin() == leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE) {
					seenEvents[k] = ev
				}
			}
		} else {
			out.Sessions += resp.GetDistinctSessions()
			out.SubagentRuns += resp.GetDistinctSubagentRuns()
			for _, b := range resp.GetBuckets() {
				addTokens(
					b.GetAgentProvider(),
					b.GetModelId(),
					b.GetTokens(),
					b.GetTotalTokens(),
					b.GetOverageTokens(),
					b.GetTurnCount(),
					b.GetCostUsdMicros(),
					b.GetCostSource(),
					b.GetPricedTokens(),
					b.GetCacheSavingsUsdMicros(),
					b.GetCreditsAmountMicros(),
					b.GetCreditsUnit(),
				)
			}
		}

		if len(resp.GetPriorPeriodDedupDigests()) > 0 {
			hasPriorDedup = true
			for _, pev := range resp.GetPriorPeriodDedupDigests() {
				k := eventDedupKey{provider: pev.GetAgentProvider(), dedupKey: pev.GetDedupKey()}
				existing, ok := seenPrior[k]
				if !ok || (existing.GetSourceOrigin() != leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE &&
					pev.GetSourceOrigin() == leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE) {
					seenPrior[k] = pev
				}
			}
		} else {
			out.PriorPeriodTokens += resp.GetPriorPeriodTotalTokens()
			out.PriorPeriodCostMicros += resp.GetPriorPeriodCostUsdMicros()
		}
	}

	if hasCurrentDedup {
		dedupSessions := map[string]bool{}
		dedupSubagents := map[string]bool{}
		for _, ev := range seenEvents {
			tok := ev.GetTokens()
			total := tok.GetUncachedInputTokens() + tok.GetCacheReadTokens() + tok.GetCacheWriteTokens() +
				tok.GetNonReasoningOutputTokens() + tok.GetReasoningTokens()
			var overage int64
			if ev.GetIsOverage() {
				overage = total
			}
			addTokens(
				ev.GetAgentProvider(),
				ev.GetModelId(),
				tok,
				total,
				overage,
				1,
				ev.GetCostUsdMicros(),
				ev.GetCostSource(),
				ev.GetPricedTokens(),
				ev.GetCacheSavingsUsdMicros(),
				ev.GetCreditsAmountMicros(),
				ev.GetCreditsUnit(),
			)
			provPrefix := strconv.Itoa(int(ev.GetAgentProvider())) + ":"
			sid := strings.TrimSpace(ev.GetAgentSessionId())
			parentSID := strings.TrimSpace(ev.GetParentSessionId())
			switch {
			case parentSID != "":
				dedupSessions[provPrefix+parentSID] = true
			case sid != "":
				dedupSessions[provPrefix+sid] = true
			default:
				dedupSessions["evt:"+ev.GetDedupKey()] = true
			}
			if parentSID != "" || ev.GetIsSubagent() {
				if sid != "" {
					dedupSubagents[provPrefix+sid] = true
				} else {
					dedupSubagents["sub:"+ev.GetDedupKey()] = true
				}
			}
		}
		out.Sessions += int64(len(dedupSessions))
		out.SubagentRuns += int64(len(dedupSubagents))
	}
	if hasPriorDedup {
		for _, pev := range seenPrior {
			out.PriorPeriodTokens += pev.GetTotalTokens()
			out.PriorPeriodCostMicros += pev.GetCostUsdMicros()
		}
	}

	out.EstimatedCostUSD = roundTo4(float64(out.EstimatedCostUSDMicros) / 1e6)
	totalInput := out.UncachedInputTokens + out.CacheReadTokens + out.CacheWriteTokens
	if totalInput > 0 {
		out.CacheHitPercent = roundTo1(float64(out.CacheReadTokens) * 100 / float64(totalInput))
	}
	if out.TotalTokens > 0 {
		out.PricedPercent = roundTo1(float64(pricedTokens) * 100 / float64(out.TotalTokens))
	}

	providerRows := make([]usageProviderSummaryRow, 0, len(providers))
	for _, pa := range providers {
		pInput := pa.uncachedInput + pa.cacheRead + pa.cacheWrite
		cacheHit := "-"
		if pInput > 0 {
			cacheHit = fmt.Sprintf("%.1f%%", float64(pa.cacheRead)*100/float64(pInput))
		}
		providerRows = append(providerRows, usageProviderSummaryRow{
			Provider:      usageProviderLabel(pa.provider),
			TotalTokens:   pa.totalTokens,
			OverageTokens: pa.overageTokens,
			InputTokens:   pa.uncachedInput,
			CacheRead:     pa.cacheRead,
			CacheWrite:    pa.cacheWrite,
			OutputTokens:  pa.output,
			Reasoning:     pa.reasoning,
			CacheHit:      cacheHit,
			Turns:         pa.turns,
			Cost:          formatAggregateCost(pa.cost),
			CostUSDMicros: pa.cost.costMicros,
			Credits:       formatCreditsMicros(pa.creditsMicros, pa.creditsUnit),
		})
	}
	slices.SortFunc(providerRows, func(a, b usageProviderSummaryRow) int {
		if c := cmp.Compare(b.TotalTokens, a.TotalTokens); c != 0 {
			return c
		}
		return cmp.Compare(a.Provider, b.Provider)
	})
	out.Providers = providerRows

	modelRows := make([]usageModelSummaryRow, 0, len(models))
	for _, ma := range models {
		modelRows = append(modelRows, usageModelSummaryRow{
			Provider:      usageProviderLabel(ma.provider),
			Model:         ma.model,
			TotalTokens:   ma.totalTokens,
			OverageTokens: ma.overageTokens,
			Turns:         ma.turns,
			Cost:          formatAggregateCost(ma.cost),
			CostUSDMicros: ma.cost.costMicros,
			CostSource:    usageCostSourceLabel(ma.costSource),
		})
	}
	slices.SortFunc(modelRows, func(a, b usageModelSummaryRow) int {
		if c := cmp.Compare(b.TotalTokens, a.TotalTokens); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		return cmp.Compare(a.Model, b.Model)
	})
	out.Models = modelRows
	return out
}
