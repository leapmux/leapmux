package cmd

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

type usageQuotaRow struct {
	ID                    string   `json:"id"`
	Provider              string   `json:"provider" table:"PROVIDER"`
	Account               string   `json:"account,omitempty" table:"ACCOUNT"`
	AccountIdentity       string   `json:"account_identity_key,omitempty"`
	PlanTier              string   `json:"plan_tier,omitempty"`
	Bucket                string   `json:"bucket" table:"BUCKET"`
	BucketKey             string   `json:"bucket_key"`
	Primitive             string   `json:"primitive"`
	Usage                 string   `json:"usage" table:"USAGE"`
	Utilization           *float64 `json:"utilization,omitempty"`
	AmountUsedMicros      int64    `json:"amount_used_micros,omitempty"`
	AmountLimitMicros     int64    `json:"amount_limit_micros,omitempty"`
	AmountRemainingMicros *int64   `json:"amount_remaining_micros,omitempty"`
	AmountCurrency        string   `json:"amount_currency,omitempty"`
	Status                string   `json:"status" table:"STATUS,state"`
	Resets                string   `json:"resets,omitempty" table:"RESETS,dim"`
	IsUsingOverage        bool     `json:"is_using_overage,omitempty"`
	IsUnlimited           bool     `json:"is_unlimited,omitempty"`
	BankedResets          int32    `json:"banked_resets,omitempty"`
	Provenance            string   `json:"provenance,omitempty"`
	ObservedAt            string   `json:"observed_at,omitempty" table:"OBSERVED,dim"`
	WorkersDisplay        string   `json:"-" table:"WORKERS,dim"`
	Workers               []string `json:"workers"`
}

type usageBurningTabRow struct {
	AgentID        string   `json:"agent_id" table:"AGENT,short"`
	WorkerID       string   `json:"worker_id" table:"WORKER,short"`
	Provider       string   `json:"provider" table:"PROVIDER"`
	Title          string   `json:"title,omitempty" table:"TITLE"`
	Model          string   `json:"model,omitempty" table:"MODEL"`
	TokensPerMin   int64    `json:"tokens_per_min" table:"TOK/MIN"`
	ContextDisplay string   `json:"-" table:"CTX%"`
	ContextPct     *float64 `json:"context_percent,omitempty"`
	ContextTokens  int64    `json:"context_tokens,omitempty"`
	ContextWindow  int64    `json:"context_window,omitempty"`
	CacheHitPct    float64  `json:"cache_hit_percent"`
	ActiveTurn     bool     `json:"active_turn"`
	WorkspaceHint  string   `json:"workspace_hint,omitempty"`
}

type usageScheduledRetryRow struct {
	AgentID     string `json:"agent_id" table:"AGENT,short"`
	WorkerID    string `json:"worker_id" table:"WORKER,short"`
	InputID     string `json:"input_id"`
	Provider    string `json:"provider" table:"PROVIDER"`
	Title       string `json:"title,omitempty" table:"TITLE"`
	ScheduledAt string `json:"scheduled_at" table:"SCHEDULED,dim"`
	Reason      string `json:"reason,omitempty" table:"REASON"`
}

type usageRefreshStatusRow struct {
	WorkerID        string `json:"worker_id" table:"WORKER,short"`
	Provider        string `json:"provider" table:"PROVIDER"`
	ServedFromCache bool   `json:"served_from_cache" table:"CACHED"`
	RetryAfter      string `json:"retry_after,omitempty" table:"RETRY AFTER,dim"`
	Error           string `json:"error,omitempty" table:"ERROR"`
}

type usageLimitsResult struct {
	Quotas           []usageQuotaRow          `json:"quotas"`
	BurningTabs      []usageBurningTabRow     `json:"burning_tabs,omitempty"`
	ScheduledRetries []usageScheduledRetryRow `json:"scheduled_retries,omitempty"`
	RefreshStatuses  []usageRefreshStatusRow  `json:"refresh_statuses,omitempty"`
	WorkerWarnings   []usageWorkerWarning     `json:"worker_warnings,omitempty"`
}

func (r usageLimitsResult) QuietLines() []string {
	lines := make([]string, 0, len(r.Quotas))
	for _, q := range r.Quotas {
		lines = append(lines, q.ID)
	}
	return lines
}

type workerLimitsPayload struct {
	workerID         string
	snapshots        []*leapmuxv1.UsageQuotaSnapshot
	accounts         []*leapmuxv1.UsageAccount
	burningTabs      []*leapmuxv1.UsageBurningTab
	scheduledRetries []*leapmuxv1.UsageScheduledRetry
	refreshStatuses  []*leapmuxv1.UsageQuotaRefreshStatus
}

func runUsageLimits(inv *cli.Invocation) (any, error) {
	providers, err := parseUsageProviders(stringFlag(inv, "provider"))
	if err != nil {
		return nil, err
	}
	refresh := boolFlag(inv, "refresh")

	s, err := openUsageSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	plan, err := resolveUsageWorkers(s)
	if err != nil {
		return nil, err
	}

	rawResults := fanOutUsageWorkers(s.ctx, s.c, plan.workerIDs, func(callCtx context.Context, workerID string, w workerCall) (workerLimitsPayload, error) {
		if refresh {
			var resp leapmuxv1.RefreshUsageQuotasResponse
			err := w.Call(callCtx, leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure, &leapmuxv1.RefreshUsageQuotasRequest{
				Providers: providers,
				Force:     true,
			}, &resp)
			if err != nil {
				return workerLimitsPayload{}, err
			}
			return workerLimitsPayload{
				workerID:         workerID,
				snapshots:        resp.GetSnapshots(),
				accounts:         resp.GetAccounts(),
				burningTabs:      resp.GetBurningTabs(),
				scheduledRetries: resp.GetScheduledRetries(),
				refreshStatuses:  resp.GetProviderStatuses(),
			}, nil
		}
		var resp leapmuxv1.ListUsageQuotasResponse
		err := w.Call(callCtx, leapmuxv1connect.WorkerPrivateServiceListUsageQuotasProcedure, &leapmuxv1.ListUsageQuotasRequest{
			Providers: providers,
		}, &resp)
		if err != nil {
			return workerLimitsPayload{}, err
		}
		return workerLimitsPayload{
			workerID:         workerID,
			snapshots:        resp.GetSnapshots(),
			accounts:         resp.GetAccounts(),
			burningTabs:      resp.GetBurningTabs(),
			scheduledRetries: resp.GetScheduledRetries(),
		}, nil
	})

	payloads, warnings, err := collectUsageWorkerResults(plan, rawResults)
	if err != nil {
		return nil, err
	}

	out := deduplicateAndFormatLimits(payloads, warnings)
	emitUsageWarnings(inv, warnings, len(payloads))
	return out, nil
}

type quotaDedupKey struct {
	provider    leapmuxv1.AgentProvider
	identityKey string
	bucketKey   string
}

type dedupedQuotaEntry struct {
	snap        *leapmuxv1.UsageQuotaSnapshot
	observedAt  time.Time
	account     *leapmuxv1.UsageAccount
	identityKey string
	workers     []string
}

// deduplicateAndFormatLimits merges UsageQuotaSnapshots across Workers by
// (agent_provider, identity_key, bucket_key), resolving UsageAccount via
// account_id, keeping the freshest observed_at and never summing percentages.
func deduplicateAndFormatLimits(payloads []workerLimitsPayload, warnings []usageWorkerWarning) usageLimitsResult {
	entries := map[quotaDedupKey]*dedupedQuotaEntry{}
	var burningTabs []usageBurningTabRow
	var scheduledRetries []usageScheduledRetryRow
	var refreshStatuses []usageRefreshStatusRow

	for _, p := range payloads {
		acctByID := make(map[string]*leapmuxv1.UsageAccount, len(p.accounts))
		for _, a := range p.accounts {
			if id := strings.TrimSpace(a.GetId()); id != "" {
				acctByID[id] = a
			}
		}

		for _, snap := range p.snapshots {
			acct := acctByID[strings.TrimSpace(snap.GetAccountId())]
			identityKey := strings.TrimSpace(acct.GetIdentityKey())
			if identityKey == "" {
				identityKey = strings.TrimSpace(snap.GetAccountId())
			}
			key := quotaDedupKey{
				provider:    snap.GetAgentProvider(),
				identityKey: identityKey,
				bucketKey:   snap.GetBucketKey(),
			}
			obs := parseRFC3339Loose(snap.GetObservedAt())

			existing, ok := entries[key]
			if !ok {
				entries[key] = &dedupedQuotaEntry{
					snap:        snap,
					observedAt:  obs,
					account:     acct,
					identityKey: identityKey,
					workers:     []string{p.workerID},
				}
				continue
			}
			if !slices.Contains(existing.workers, p.workerID) {
				existing.workers = append(existing.workers, p.workerID)
			}
			// Keep the freshest snapshot; break ties deterministically.
			if obs.After(existing.observedAt) {
				existing.snap = snap
				existing.observedAt = obs
			}
			existing.account = mergeUsageAccount(existing.account, acct)
		}

		for _, bt := range p.burningTabs {
			ctxDisplay := "-"
			var ctxPctPtr *float64
			if bt.ContextPercent != nil {
				v := roundTo1(*bt.ContextPercent)
				ctxPctPtr = &v
				ctxDisplay = fmt.Sprintf("%.1f%%", v)
			}
			burningTabs = append(burningTabs, usageBurningTabRow{
				AgentID:        bt.GetAgentId(),
				WorkerID:       p.workerID,
				Provider:       usageProviderLabel(bt.GetAgentProvider()),
				Title:          bt.GetTitle(),
				Model:          bt.GetModelId(),
				TokensPerMin:   bt.GetTokensPerMin(),
				ContextDisplay: ctxDisplay,
				ContextPct:     ctxPctPtr,
				ContextTokens:  bt.GetContextTokens(),
				ContextWindow:  bt.GetContextWindow(),
				CacheHitPct:    roundTo1(bt.GetCacheHitPercent()),
				ActiveTurn:     bt.GetActiveTurn(),
				WorkspaceHint:  bt.GetWorkspaceHint(),
			})
		}
		for _, sr := range p.scheduledRetries {
			scheduledRetries = append(scheduledRetries, usageScheduledRetryRow{
				AgentID:     sr.GetAgentId(),
				WorkerID:    p.workerID,
				InputID:     sr.GetInputId(),
				Provider:    usageProviderLabel(sr.GetAgentProvider()),
				Title:       sr.GetTitle(),
				ScheduledAt: sr.GetScheduledAt(),
				Reason:      sr.GetReason(),
			})
		}
		for _, st := range p.refreshStatuses {
			refreshStatuses = append(refreshStatuses, usageRefreshStatusRow{
				WorkerID:        p.workerID,
				Provider:        usageProviderLabel(st.GetAgentProvider()),
				ServedFromCache: st.GetServedFromCache(),
				RetryAfter:      st.GetRetryAfter(),
				Error:           st.GetErrorMessage(),
			})
		}
	}

	sortedEntries := make([]*dedupedQuotaEntry, 0, len(entries))
	for _, e := range entries {
		slices.Sort(e.workers)
		sortedEntries = append(sortedEntries, e)
	}
	slices.SortFunc(sortedEntries, compareQuotaRisk)

	quotas := make([]usageQuotaRow, 0, len(sortedEntries))
	for _, e := range sortedEntries {
		snap := e.snap
		providerLabel := usageProviderLabel(snap.GetAgentProvider())
		bucketLabel := strings.TrimSpace(snap.GetLabel())
		if bucketLabel == "" {
			bucketLabel = snap.GetBucketKey()
		}
		shortWorkers := make([]string, len(e.workers))
		for i, wid := range e.workers {
			shortWorkers[i] = cli.ShortID(wid)
		}
		resets := strings.TrimSpace(snap.GetResetsAt())
		if resets == "" {
			resets = strings.TrimSpace(snap.GetResetsOn())
		}
		var utilPtr *float64
		if snap.Utilization != nil {
			v := roundTo4(*snap.Utilization)
			utilPtr = &v
		}
		id := providerLabel + ":" + snap.GetBucketKey()
		if e.identityKey != "" {
			id = providerLabel + ":" + e.identityKey + ":" + snap.GetBucketKey()
		}
		var remPtr *int64
		if snap.AmountRemainingMicros != nil {
			v := *snap.AmountRemainingMicros
			remPtr = &v
		}
		quotas = append(quotas, usageQuotaRow{
			ID:                    id,
			Provider:              providerLabel,
			Account:               usageAccountDisplay(e.account, e.identityKey),
			AccountIdentity:       e.identityKey,
			PlanTier:              e.account.GetPlanTier(),
			Bucket:                bucketLabel,
			BucketKey:             snap.GetBucketKey(),
			Primitive:             usageQuotaPrimitiveLabel(snap.GetPrimitiveKind()),
			Usage:                 formatQuotaUsage(snap),
			Utilization:           utilPtr,
			AmountUsedMicros:      snap.GetAmountUsedMicros(),
			AmountLimitMicros:     snap.GetAmountLimitMicros(),
			AmountRemainingMicros: remPtr,
			AmountCurrency:        snap.GetAmountCurrency(),
			Status:                usageQuotaStatusLabel(snap.GetStatus()),
			Resets:                resets,
			IsUsingOverage:        snap.GetIsUsingOverage(),
			IsUnlimited:           snap.GetIsUnlimited(),
			BankedResets:          snap.GetBankedResets(),
			Provenance:            usageQuotaProvenanceLabel(snap.GetSourceProvenance()),
			ObservedAt:            snap.GetObservedAt(),
			WorkersDisplay:        strings.Join(shortWorkers, ","),
			Workers:               e.workers,
		})
	}

	slices.SortFunc(burningTabs, func(a, b usageBurningTabRow) int {
		if c := cmp.Compare(b.TokensPerMin, a.TokensPerMin); c != 0 {
			return c
		}
		return cmp.Compare(a.AgentID, b.AgentID)
	})
	slices.SortFunc(scheduledRetries, func(a, b usageScheduledRetryRow) int {
		if c := cmp.Compare(a.ScheduledAt, b.ScheduledAt); c != 0 {
			return c
		}
		return cmp.Compare(a.AgentID, b.AgentID)
	})

	return usageLimitsResult{
		Quotas:           quotas,
		BurningTabs:      burningTabs,
		ScheduledRetries: scheduledRetries,
		RefreshStatuses:  refreshStatuses,
		WorkerWarnings:   warnings,
	}
}

func mergeUsageAccount(a, b *leapmuxv1.UsageAccount) *leapmuxv1.UsageAccount {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &leapmuxv1.UsageAccount{
		Id:            firstNonEmpty(a.GetId(), b.GetId()),
		AgentProvider: a.GetAgentProvider(),
		IdentityKey:   firstNonEmpty(a.GetIdentityKey(), b.GetIdentityKey()),
		DisplayLabel:  firstNonEmpty(a.GetDisplayLabel(), b.GetDisplayLabel()),
		EmailRedacted: firstNonEmpty(a.GetEmailRedacted(), b.GetEmailRedacted()),
		PlanTier:      firstNonEmpty(a.GetPlanTier(), b.GetPlanTier()),
		AuthMode:      firstNonEmpty(a.GetAuthMode(), b.GetAuthMode()),
		OrgName:       firstNonEmpty(a.GetOrgName(), b.GetOrgName()),
		UpdatedAt:     firstNonEmpty(a.GetUpdatedAt(), b.GetUpdatedAt()),
	}
}

func quotaRiskRank(s *leapmuxv1.UsageQuotaSnapshot) int {
	switch s.GetStatus() {
	case leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED:
		return 0
	case leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING:
		return 1
	case leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED:
		if s.Utilization != nil && *s.Utilization >= usageWarningThreshold {
			return 1
		}
		return 2
	default:
		if s.Utilization != nil && *s.Utilization >= 1.0 {
			return 0
		}
		if s.Utilization != nil && *s.Utilization >= usageWarningThreshold {
			return 1
		}
		return 3
	}
}

func compareQuotaRisk(a, b *dedupedQuotaEntry) int {
	if c := cmp.Compare(quotaRiskRank(a.snap), quotaRiskRank(b.snap)); c != 0 {
		return c
	}
	au := -1.0
	if a.snap.Utilization != nil {
		au = *a.snap.Utilization
	}
	bu := -1.0
	if b.snap.Utilization != nil {
		bu = *b.snap.Utilization
	}
	if c := cmp.Compare(bu, au); c != 0 {
		return c
	}
	ar := parseRFC3339Loose(a.snap.GetResetsAt())
	br := parseRFC3339Loose(b.snap.GetResetsAt())
	switch {
	case !ar.IsZero() && !br.IsZero():
		if ar.Before(br) {
			return -1
		}
		if br.Before(ar) {
			return 1
		}
	case !ar.IsZero():
		return -1
	case !br.IsZero():
		return 1
	}
	if c := cmp.Compare(usageProviderLabel(a.snap.GetAgentProvider()), usageProviderLabel(b.snap.GetAgentProvider())); c != 0 {
		return c
	}
	if c := cmp.Compare(a.snap.GetBucketKey(), b.snap.GetBucketKey()); c != 0 {
		return c
	}
	return cmp.Compare(a.identityKey, b.identityKey)
}

func formatQuotaUsage(snap *leapmuxv1.UsageQuotaSnapshot) string {
	var base string
	switch {
	case snap.GetIsUnlimited():
		base = "Unlimited"
	case snap.GetPrimitiveKind() == leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE ||
		snap.GetPrimitiveKind() == leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND:
		if formatted := formatQuotaAmount(snap.GetAmountUsedMicros(), snap.GetAmountLimitMicros(), snap.AmountRemainingMicros, snap.GetAmountCurrency()); formatted != "" {
			base = formatted
		} else if snap.Utilization != nil {
			base = fmt.Sprintf("%.0f%%", *snap.Utilization*100)
		}
	default:
		if snap.Utilization != nil {
			base = fmt.Sprintf("%.0f%%", *snap.Utilization*100)
		} else if formatted := formatQuotaAmount(snap.GetAmountUsedMicros(), snap.GetAmountLimitMicros(), snap.AmountRemainingMicros, snap.GetAmountCurrency()); formatted != "" {
			base = formatted
		}
	}
	if base == "" {
		return "-"
	}
	if snap.GetIsUsingOverage() {
		return base + " (overage)"
	}
	return base
}

func formatQuotaAmount(usedMicros, limitMicros int64, remainingMicros *int64, currency string) string {
	unit := strings.TrimSpace(currency)
	fmtVal := func(micros int64) string {
		v := float64(micros) / 1e6
		switch strings.ToUpper(unit) {
		case "USD":
			return formatUSDMicros(micros)
		case "CNY":
			sign := ""
			if micros < 0 {
				sign = "-"
			}
			return fmt.Sprintf("%sCNY %s", sign, formatGroupedDecimal(fmt.Sprintf("%.2f", math.Abs(v))))
		case "":
			return fmt.Sprintf("%.2f", v)
		default:
			return fmt.Sprintf("%.2f %s", v, unit)
		}
	}
	if limitMicros > 0 {
		if strings.EqualFold(unit, "USD") || strings.EqualFold(unit, "CNY") || unit == "" {
			return fmt.Sprintf("%s / %s", fmtVal(usedMicros), fmtVal(limitMicros))
		}
		return fmt.Sprintf("%.2f / %.2f %s", float64(usedMicros)/1e6, float64(limitMicros)/1e6, unit)
	}
	if remainingMicros != nil {
		if usedMicros > 0 {
			return fmt.Sprintf("%s used (%s remaining)", fmtVal(usedMicros), fmtVal(*remainingMicros))
		}
		return fmt.Sprintf("%s remaining", fmtVal(*remainingMicros))
	}
	if usedMicros == 0 {
		return ""
	}
	return fmtVal(usedMicros)
}
