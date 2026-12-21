package usage

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"
)

const singleflightPollTimeout = 30 * time.Second

type providerFetchState struct {
	lastFetchedAt time.Time
	retryAfter    time.Time
	lastError     string
}

// QuotaCollector captures passive quota observations from live session streams
// and coordinates coalesced, rate-limit-aware on-demand quota refreshes.
type QuotaCollector struct {
	store               *Store
	registry            *agent.Registry
	liveLookup          LiveRefresherLookup
	clock               quartz.Clock
	homeDir             string
	env                 map[string]string
	onQuotaChanged      func(ctx context.Context)
	onQuotaLevelChanged func(level *leapmuxv1.UsageQuotaStateLevel)

	baseCtx context.Context
	cancel  context.CancelFunc

	mu     sync.Mutex
	states map[leapmuxv1.AgentProvider]*providerFetchState
	flight singleflight.Group
}

// QuotaCollectorConfig configures a QuotaCollector.
type QuotaCollectorConfig struct {
	Store               *Store
	Registry            *agent.Registry
	LiveLookup          LiveRefresherLookup
	Clock               quartz.Clock
	HomeDir             string
	Env                 map[string]string
	OnQuotaChanged      func(ctx context.Context)
	OnQuotaLevelChanged func(level *leapmuxv1.UsageQuotaStateLevel)
}

// NewQuotaCollector creates a QuotaCollector.
func NewQuotaCollector(cfg QuotaCollectorConfig) *QuotaCollector {
	clock := cfg.Clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	return &QuotaCollector{
		store:               cfg.Store,
		registry:            cfg.Registry,
		liveLookup:          cfg.LiveLookup,
		clock:               clock,
		homeDir:             cfg.HomeDir,
		env:                 cfg.Env,
		onQuotaChanged:      cfg.OnQuotaChanged,
		onQuotaLevelChanged: cfg.OnQuotaLevelChanged,
		baseCtx:             baseCtx,
		cancel:              cancel,
		states:              make(map[leapmuxv1.AgentProvider]*providerFetchState),
	}
}

// Stop cancels any in-flight detached singleflight quota polls.
func (c *QuotaCollector) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
}

// RecordPassive immediately persists passively observed quota/account data from
// a live session stream without invoking active RPC/HTTP calls. When any
// observation carries CompleteSnapshot=true, it also refreshes the provider's
// 5-minute TTL cache so non-forced active polls avoid redundant fetches.
func (c *QuotaCollector) RecordPassive(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	accountIdentityKey string,
	accountInfo *agent.UsageAccountInfo,
	observations []agent.UsageQuotaObservation,
) error {
	if err := c.store.UpsertQuotaSnapshots(ctx, provider, accountIdentityKey, accountInfo, observations); err != nil {
		return err
	}
	complete := false
	for _, obs := range observations {
		if obs.CompleteSnapshot {
			complete = true
			break
		}
	}
	if complete {
		now := c.clock.Now().UTC()
		c.mu.Lock()
		st := c.states[provider]
		if st == nil {
			st = &providerFetchState{}
			c.states[provider] = st
		}
		st.lastFetchedAt = now
		st.lastError = ""
		c.mu.Unlock()
	}
	if c.onQuotaChanged != nil {
		c.onQuotaChanged(ctx)
	}
	return nil
}

// Refresh refreshes quotas for the requested providers (or all registered
// providers when providers is empty). Concurrent callers per provider coalesce
// through singleflight, honoring the 5-minute cache TTL (unless force is true)
// and strictly honoring provider retryAfter backoff even when force is true.
func (c *QuotaCollector) Refresh(
	ctx context.Context,
	providers []leapmuxv1.AgentProvider,
	force bool,
) (*leapmuxv1.RefreshUsageQuotasResponse, error) {
	targets, err := c.resolveTargets(providers)
	if err != nil {
		return nil, err
	}
	statuses := make([]*leapmuxv1.UsageQuotaRefreshStatus, len(targets))

	var wg sync.WaitGroup
	var anyUpdated sync.Map
	for i, provider := range targets {
		wg.Add(1)
		go func(idx int, p leapmuxv1.AgentProvider) {
			defer wg.Done()
			st, updated := c.refreshOne(ctx, p, force)
			statuses[idx] = st
			if updated {
				anyUpdated.Store(p, true)
			}
		}(i, provider)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	hasUpdate := false
	anyUpdated.Range(func(_, _ any) bool {
		hasUpdate = true
		return false
	})

	var snapshots []*leapmuxv1.UsageQuotaSnapshot
	var accounts []*leapmuxv1.UsageAccount
	if hasUpdate && c.onQuotaLevelChanged != nil {
		allSnaps, allAccts, listErr := c.store.ListQuotas(ctx, nil)
		if listErr != nil {
			return nil, listErr
		}
		c.onQuotaLevelChanged(&leapmuxv1.UsageQuotaStateLevel{
			Snapshots: allSnaps,
			Accounts:  allAccts,
		})
		accounts = allAccts
		snapshots = filterQuotaSnapshotsByProviders(allSnaps, providers)
	} else {
		if hasUpdate && c.onQuotaChanged != nil {
			c.onQuotaChanged(ctx)
		}
		var listErr error
		snapshots, accounts, listErr = c.store.ListQuotas(ctx, providers)
		if listErr != nil {
			return nil, listErr
		}
	}
	return &leapmuxv1.RefreshUsageQuotasResponse{
		Snapshots:        snapshots,
		Accounts:         accounts,
		ProviderStatuses: statuses,
	}, nil
}

func filterQuotaSnapshotsByProviders(
	snapshots []*leapmuxv1.UsageQuotaSnapshot,
	providers []leapmuxv1.AgentProvider,
) []*leapmuxv1.UsageQuotaSnapshot {
	if len(providers) == 0 {
		return snapshots
	}
	allowed := make(map[leapmuxv1.AgentProvider]struct{}, len(providers))
	for _, p := range providers {
		allowed[p] = struct{}{}
	}
	out := make([]*leapmuxv1.UsageQuotaSnapshot, 0, len(snapshots))
	for _, s := range snapshots {
		if _, ok := allowed[s.AgentProvider]; ok {
			out = append(out, s)
		}
	}
	return out
}

func (c *QuotaCollector) resolveTargets(providers []leapmuxv1.AgentProvider) ([]leapmuxv1.AgentProvider, error) {
	if len(providers) > 0 {
		out := make([]leapmuxv1.AgentProvider, 0, len(providers))
		seen := make(map[leapmuxv1.AgentProvider]struct{}, len(providers))
		for _, p := range providers {
			if !IsValidAgentProvider(p) {
				return nil, fmt.Errorf("%w: invalid agent provider %d", ErrInvalidFilter, p)
			}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
		return out, nil
	}
	if c.registry != nil {
		return c.registry.Providers(), nil
	}
	return AllProviders(), nil
}

type refreshOneOutcome struct {
	status  *leapmuxv1.UsageQuotaRefreshStatus
	updated bool
}

func (c *QuotaCollector) refreshOne(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	force bool,
) (*leapmuxv1.UsageQuotaRefreshStatus, bool) {
	now := c.clock.Now().UTC()
	if st, skip := c.checkCacheLocked(provider, now, force); skip {
		return st, false
	}

	key := strconv.Itoa(int(provider))
	ch := c.flight.DoChan(key, func() (any, error) {
		// Re-check cache after acquiring singleflight slot.
		nowInner := c.clock.Now().UTC()
		if st, skip := c.checkCacheLocked(provider, nowInner, force); skip {
			return refreshOneOutcome{status: st, updated: false}, nil
		}

		// Detach the shared poll from the first caller's cancellation so one
		// caller navigating away cannot cancel coalesced waiters or persist
		// a spurious "context canceled" lastError.
		pollCtx, pollCancel := context.WithTimeout(c.baseCtx, singleflightPollTimeout)
		defer pollCancel()

		res, err := c.pollProvider(pollCtx, provider)
		nowAfter := c.clock.Now().UTC()

		c.mu.Lock()
		st := c.states[provider]
		if st == nil {
			st = &providerFetchState{}
			c.states[provider] = st
		}
		retryAfterCandidate := res.RetryAfter
		if retryAfterCandidate.IsZero() && isRateLimitQuotaError(err) {
			retryAfterCandidate = nowAfter.Add(QuotaRateLimitBackoff)
		}
		if !retryAfterCandidate.IsZero() && retryAfterCandidate.After(nowAfter) {
			st.retryAfter = retryAfterCandidate.UTC()
		}
		if err == nil {
			st.lastFetchedAt = nowAfter
			st.lastError = ""
		} else {
			st.lastError = err.Error()
		}
		retryAfter := st.retryAfter
		c.mu.Unlock()

		status := &leapmuxv1.UsageQuotaRefreshStatus{
			AgentProvider: provider,
		}
		if !retryAfter.IsZero() && retryAfter.After(nowAfter) {
			status.RetryAfter = retryAfter.Format(time.RFC3339)
		}
		if err != nil {
			status.ErrorMessage = err.Error()
			return refreshOneOutcome{status: status, updated: false}, nil
		}

		updated := false
		if res.Account != nil || len(res.Snapshots) > 0 {
			var identityKey string
			if res.Account != nil {
				identityKey = res.Account.IdentityKey
			}
			if persistErr := c.store.UpsertQuotaSnapshots(pollCtx, provider, identityKey, res.Account, res.Snapshots); persistErr != nil {
				status.ErrorMessage = persistErr.Error()
				return refreshOneOutcome{status: status, updated: false}, nil
			}
			updated = true
		}
		return refreshOneOutcome{status: status, updated: updated}, nil
	})

	select {
	case <-ctx.Done():
		return &leapmuxv1.UsageQuotaRefreshStatus{
			AgentProvider: provider,
			ErrorMessage:  ctx.Err().Error(),
		}, false
	case result := <-ch:
		outcome := result.Val.(refreshOneOutcome)
		// Clone status so concurrent singleflight waiters do not share mutable pointers.
		return proto.CloneOf(outcome.status), outcome.updated
	}
}

func (c *QuotaCollector) checkCacheLocked(
	provider leapmuxv1.AgentProvider,
	now time.Time,
	force bool,
) (*leapmuxv1.UsageQuotaRefreshStatus, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.states[provider]
	if st == nil {
		return nil, false
	}
	if !st.retryAfter.IsZero() && now.Before(st.retryAfter) {
		return &leapmuxv1.UsageQuotaRefreshStatus{
			AgentProvider:   provider,
			ServedFromCache: true,
			RetryAfter:      st.retryAfter.UTC().Format(time.RFC3339),
			ErrorMessage:    st.lastError,
		}, true
	}
	if !st.lastFetchedAt.IsZero() {
		elapsed := now.Sub(st.lastFetchedAt)
		if force && elapsed < QuotaForceCooldown {
			return &leapmuxv1.UsageQuotaRefreshStatus{
				AgentProvider:   provider,
				ServedFromCache: true,
				RetryAfter:      st.lastFetchedAt.Add(QuotaForceCooldown).UTC().Format(time.RFC3339),
			}, true
		}
		if !force && elapsed < QuotaCacheTTL {
			return &leapmuxv1.UsageQuotaRefreshStatus{
				AgentProvider:   provider,
				ServedFromCache: true,
			}, true
		}
	}
	return nil, false
}

func isRateLimitQuotaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"429",
		"too many requests",
		"resource_exhausted",
		"resource exhausted",
		"rate limit",
		"rate_limit",
		"rate-limit",
		"ratelimit",
		"quota exceeded",
		"quota_exceeded",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (c *QuotaCollector) pollProvider(ctx context.Context, provider leapmuxv1.AgentProvider) (agent.UsageQuotaPollResult, error) {
	var firstErr error
	var firstErrRes agent.UsageQuotaPollResult
	disableFallback := false

	if c.liveLookup != nil {
		for _, refresher := range c.liveLookup(provider) {
			if refresher == nil {
				continue
			}
			if ctx.Err() != nil {
				if firstErr != nil {
					return firstErrRes, firstErr
				}
				return agent.UsageQuotaPollResult{}, ctx.Err()
			}
			res, err := refresher.RefreshUsageQuota(ctx)
			if err == nil && (res.Account != nil || len(res.Snapshots) > 0 || !res.RetryAfter.IsZero()) {
				return res, nil
			}
			if !res.RetryAfter.IsZero() {
				return res, err
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
					firstErrRes = res
				}
				if res.DisableStatelessFallback {
					disableFallback = true
				}
			}
		}
	}

	if firstErr != nil && (disableFallback || ctx.Err() != nil) {
		return firstErrRes, firstErr
	}

	if c.registry == nil {
		if firstErr != nil {
			return firstErrRes, firstErr
		}
		return agent.UsageQuotaPollResult{}, nil
	}
	plugin := c.registry.Plugin(provider)
	if plugin == nil {
		if firstErr != nil {
			return firstErrRes, firstErr
		}
		return agent.UsageQuotaPollResult{}, nil
	}
	query := agent.StoredSessionQuery{
		HomeDir: c.homeDir,
	}
	if c.env != nil {
		entries := make([]string, 0, len(c.env))
		for k, v := range c.env {
			entries = append(entries, k+"="+v)
		}
		slices.Sort(entries)
		query.EnvEntries = entries
		query.Getenv = func(key string) string { return c.env[key] }
	}
	fallbackRes, fallbackErr := plugin.PollUsageQuota(ctx, query)
	if firstErr != nil {
		// Accept stateless fallback after a live error only when it returns
		// actual quota snapshots; account-only results (for example, CLI auth
		// status) or errors must not mask the live failure.
		if fallbackErr == nil && len(fallbackRes.Snapshots) > 0 {
			return fallbackRes, nil
		}
		if !fallbackRes.RetryAfter.IsZero() && firstErrRes.RetryAfter.IsZero() {
			firstErrRes.RetryAfter = fallbackRes.RetryAfter
		}
		return firstErrRes, firstErr
	}
	return fallbackRes, fallbackErr
}
