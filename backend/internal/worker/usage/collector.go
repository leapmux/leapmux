package usage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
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
	lastFetchedAt       time.Time
	retryAfter          time.Time
	consecutiveFailures int
	lastError           string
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
	c := &QuotaCollector{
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
	if c.store != nil {
		if persisted, err := c.store.ListQuotaRefreshStates(context.Background()); err != nil {
			slog.Warn("failed to load persisted usage quota refresh states", "error", err)
		} else {
			for _, st := range persisted {
				c.states[st.Provider] = &providerFetchState{
					lastFetchedAt:       st.LastFetchedAt,
					retryAfter:          st.RetryAfter,
					consecutiveFailures: st.ConsecutiveFailures,
					lastError:           st.LastError,
				}
			}
		}
	}
	return c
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
		persisted := *st
		c.mu.Unlock()
		c.persistState(ctx, provider, persisted)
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

		// Store the polled snapshots before the state below marks the provider
		// fresh. checkCacheLocked lets a caller skip the poll while the provider
		// is fresh, and that caller reads the snapshots from the store.
		updated := false
		var persistErr error
		if err == nil && (res.Account != nil || len(res.Snapshots) > 0) {
			var identityKey string
			if res.Account != nil {
				identityKey = res.Account.IdentityKey
			}
			persistErr = c.store.UpsertQuotaSnapshots(pollCtx, provider, identityKey, res.Account, res.Snapshots)
			updated = persistErr == nil
		}

		c.mu.Lock()
		st := c.states[provider]
		if st == nil {
			st = &providerFetchState{}
			c.states[provider] = st
		}
		if err == nil {
			st.lastFetchedAt = nowAfter
			st.lastError = ""
			st.consecutiveFailures = 0
			if explicit, ok := clampRetryAfter(res.RetryAfter, nowAfter); ok {
				st.retryAfter = explicit
			} else {
				st.retryAfter = time.Time{}
			}
		} else {
			st.lastError = err.Error()
			// Precedence for explicit retry delays:
			// 1. Structured HTTP Retry-After header from HTTPStatusError
			// 2. Provider-reported res.RetryAfter (structured HTTP header or Google RPC RetryInfo/ErrorInfo)
			// 3. Regex fallback on rate-limit error text
			// 4. Exponential doubling backoff (5m -> 10m -> 20m -> 40m -> 60m cap)
			var explicit time.Time
			var hasExplicit bool
			if parsed, ok := parseHTTPStatusRetryAfter(err, nowAfter); ok {
				explicit, hasExplicit = clampRetryAfter(parsed, nowAfter)
			}
			if !hasExplicit {
				explicit, hasExplicit = clampRetryAfter(res.RetryAfter, nowAfter)
			}
			if !hasExplicit {
				if parsed, ok := parseRetryAfterFromError(err, nowAfter); ok {
					explicit, hasExplicit = clampRetryAfter(parsed, nowAfter)
				}
			}
			switch {
			case hasExplicit:
				st.consecutiveFailures++
				st.retryAfter = explicit
			case isRateLimitQuotaError(err):
				st.consecutiveFailures++
				st.retryAfter = nowAfter.Add(exponentialQuotaBackoff(st.consecutiveFailures))
			}
		}
		retryAfter := st.retryAfter
		persisted := *st
		c.mu.Unlock()
		c.persistState(pollCtx, provider, persisted)

		status := &leapmuxv1.UsageQuotaRefreshStatus{
			AgentProvider: provider,
		}
		if !retryAfter.IsZero() && retryAfter.After(nowAfter) {
			status.RetryAfter = retryAfter.Format(time.RFC3339)
		}
		switch {
		case err != nil:
			status.ErrorMessage = err.Error()
		case persistErr != nil:
			status.ErrorMessage = persistErr.Error()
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

func (c *QuotaCollector) persistState(ctx context.Context, provider leapmuxv1.AgentProvider, st providerFetchState) {
	if c.store == nil {
		return
	}
	if err := c.store.UpsertQuotaRefreshState(ctx, QuotaRefreshState{
		Provider:            provider,
		LastFetchedAt:       st.lastFetchedAt,
		RetryAfter:          st.retryAfter,
		ConsecutiveFailures: st.consecutiveFailures,
		LastError:           st.lastError,
	}); err != nil {
		slog.Warn("failed to persist usage quota refresh state", "provider", provider, "error", err)
	}
}

func clampRetryAfter(candidate, now time.Time) (time.Time, bool) {
	if candidate.IsZero() {
		return time.Time{}, false
	}
	candidate = candidate.UTC()
	if !candidate.After(now) {
		return time.Time{}, false
	}
	maxTime := now.Add(QuotaRetryAfterMax)
	if candidate.After(maxTime) {
		return maxTime, true
	}
	return candidate, true
}

func exponentialQuotaBackoff(consecutiveFailures int) time.Duration {
	if consecutiveFailures <= 1 {
		return QuotaBackoffInitial
	}
	delay := QuotaBackoffInitial
	for i := 1; i < consecutiveFailures; i++ {
		if delay >= QuotaBackoffMax/2 {
			return QuotaBackoffMax
		}
		delay *= 2
	}
	if delay > QuotaBackoffMax {
		return QuotaBackoffMax
	}
	return delay
}

var (
	quotaRetryCueRe      = regexp.MustCompile(`(?i)\bretry[-_ ]?after\b`)
	quotaRetryRFC3339Re  = regexp.MustCompile(`(?i)(?:retry[-_ ]?after|resets?[-_ ]?(?:at|on)?|try again (?:at|after))[:=\s]+(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))`)
	quotaRetryHTTPDateRe = regexp.MustCompile(`(?i)retry[-_ ]?after[:=\s]+([A-Z][a-z]{2},\s+\d{2}\s+[A-Z][a-z]{2}\s+\d{4}\s+\d{2}:\d{2}:\d{2}\s+GMT)`)
	quotaRetryGoDurRe    = regexp.MustCompile(`(?i)(?:retry[-_ ]?after|try again in|wait|backoff|resets? in)[:=\s]+((?:\d+(?:\.\d+)?(?:h|m|s|ms))+)`)
	quotaRetryHumanDurRe = regexp.MustCompile(`(?i)(?:retry[-_ ]?after|try again in|wait|backoff|resets? in)[:=\s]+(\d+(?:\.\d+)?)\s*(hours?|hrs?|minutes?|mins?|seconds?|secs?)\b`)
	quotaRetryBareSecsRe = regexp.MustCompile(`(?i)\bretry[-_ ]?after[:=\s]+(\d+)(?:\s*(?:$|[,.;)\]}]))`)
)

// parseRetryAfterFromError extracts an explicit retry timestamp or delay from a
// rate-limit RPC/CLI error message. Only errors that mention retry-after or
// match isRateLimitQuotaError are inspected so unrelated errors cannot trigger
// a rate-limit cooldown.
func parseRetryAfterFromError(err error, now time.Time) (time.Time, bool) {
	if err == nil {
		return time.Time{}, false
	}
	msg := err.Error()
	if !isRateLimitQuotaError(err) && !quotaRetryCueRe.MatchString(msg) {
		return time.Time{}, false
	}
	if m := quotaRetryRFC3339Re.FindStringSubmatch(msg); len(m) == 2 {
		if ts, parseErr := time.Parse(time.RFC3339Nano, m[1]); parseErr == nil && ts.After(now) {
			return ts.UTC(), true
		}
	}
	if m := quotaRetryHTTPDateRe.FindStringSubmatch(msg); len(m) == 2 {
		if ts, parseErr := http.ParseTime(m[1]); parseErr == nil && ts.After(now) {
			return ts.UTC(), true
		}
	}
	if m := quotaRetryHumanDurRe.FindStringSubmatch(msg); len(m) == 3 {
		if val, parseErr := strconv.ParseFloat(m[1], 64); parseErr == nil && val > 0 && !math.IsInf(val, 0) && !math.IsNaN(val) {
			unit := strings.ToLower(m[2])
			var base time.Duration
			switch {
			case strings.HasPrefix(unit, "h"):
				base = time.Hour
			case strings.HasPrefix(unit, "m"):
				base = time.Minute
			case strings.HasPrefix(unit, "s"):
				base = time.Second
			}
			if base > 0 {
				if d := scaledQuotaDuration(val, base); d > 0 {
					return now.Add(d), true
				}
			}
		}
	}
	if m := quotaRetryGoDurRe.FindStringSubmatch(msg); len(m) == 2 {
		if d, parseErr := time.ParseDuration(strings.ToLower(m[1])); parseErr == nil && d > 0 {
			if d < time.Second {
				d = time.Second
			}
			return now.Add(d), true
		}
	}
	if m := quotaRetryBareSecsRe.FindStringSubmatch(msg); len(m) == 2 {
		if secs, parseErr := strconv.ParseInt(m[1], 10, 64); parseErr == nil && secs > 0 {
			if secs > int64(QuotaRetryAfterMax/time.Second) {
				secs = int64(QuotaRetryAfterMax / time.Second)
			}
			return now.Add(time.Duration(secs) * time.Second), true
		}
	}
	return time.Time{}, false
}

func scaledQuotaDuration(val float64, unit time.Duration) time.Duration {
	maxFloat := float64(QuotaRetryAfterMax) / float64(unit)
	if val >= maxFloat {
		return QuotaRetryAfterMax
	}
	d := time.Duration(math.Ceil(val * float64(unit)))
	if d < time.Second {
		return time.Second
	}
	return d
}

type httpStatusCodeError interface {
	HTTPStatusCode() int
}

type httpRetryAfterError interface {
	HTTPRetryAfter() string
}

// parseHTTPStatusRetryAfter extracts a structured RFC 9110 Retry-After value
// (delta-seconds or HTTP-date) carried by an HTTPStatusError.
func parseHTTPStatusRetryAfter(err error, now time.Time) (time.Time, bool) {
	var retryErr httpRetryAfterError
	if !errors.As(err, &retryErr) {
		return time.Time{}, false
	}
	raw := strings.TrimSpace(retryErr.HTTPRetryAfter())
	if raw == "" {
		return time.Time{}, false
	}
	if secs, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && secs > 0 {
		if secs > int64(QuotaRetryAfterMax/time.Second) {
			secs = int64(QuotaRetryAfterMax / time.Second)
		}
		return now.Add(time.Duration(secs) * time.Second), true
	}
	if ts, parseErr := http.ParseTime(raw); parseErr == nil && ts.After(now) {
		return ts.UTC(), true
	}
	return time.Time{}, false
}

func isRateLimitQuotaError(err error) bool {
	if err == nil {
		return false
	}
	var statusErr httpStatusCodeError
	if errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == http.StatusTooManyRequests {
		return true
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
