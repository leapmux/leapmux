package usage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testStubRegistration(p leapmuxv1.AgentProvider, plugin agent.Provider) agent.Registration {
	return agent.Registration{
		Provider: p,
		Plugin:   plugin,
		Locator:  agenttest.RetryableLocator("stub", func(context.Context) bool { return true }),
		Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
	}
}

type stubUsageProvider struct {
	agent.ProviderDefaults
	pollFn func(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error)
	scanFn func(ctx context.Context, q agent.UsageScanQuery, emit func(agent.UsageRecord) error, emitAccount func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error)
}

func (p *stubUsageProvider) ReadControlRequest(agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	return nil
}

func (p *stubUsageProvider) AnswerControlRequest(agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	return agent.ControlAnswer{}, nil
}

func (p *stubUsageProvider) ResolveControlResponse(agent.ControlResponseContext) agent.ControlResponseResolution {
	return agent.ControlResponseResolution{}
}

func (p *stubUsageProvider) ValidateAttachment(agent.ClassifiedAttachment) error { return nil }

func (p *stubUsageProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	if p.pollFn != nil {
		return p.pollFn(ctx, q)
	}
	return agent.UsageQuotaPollResult{}, nil
}

func (p *stubUsageProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	if p.scanFn != nil {
		return p.scanFn(ctx, q, emit, emitAccount)
	}
	return agent.UsageScanResult{}, nil
}

type stubLiveRefresher struct {
	fn func(ctx context.Context) (agent.UsageQuotaPollResult, error)
}

func (r *stubLiveRefresher) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	return r.fn(ctx)
}

func TestQuotaCollectorCacheSingleflightRetryAfterAndIsolation(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	var claudeCalls atomic.Int32
	var codexCalls atomic.Int32
	gate := make(chan struct{})

	claudePlugin := &stubUsageProvider{
		pollFn: func(ctx context.Context, _ agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			claudeCalls.Add(1)
			<-gate
			u := 0.42
			return agent.UsageQuotaPollResult{
				Account: &agent.UsageAccountInfo{
					IdentityKey:  "claude:acct:1",
					DisplayLabel: "Work",
				},
				Snapshots: []agent.UsageQuotaObservation{
					{
						BucketKey:        "five_hour",
						Utilization:      &u,
						Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
						SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
						ObservedAt:       clock.Now().UTC(),
					},
				},
			}, nil
		},
	}

	codexPlugin := &stubUsageProvider{
		pollFn: func(ctx context.Context, _ agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			codexCalls.Add(1)
			return agent.UsageQuotaPollResult{
				RetryAfter: clock.Now().UTC().Add(10 * time.Minute),
			}, errors.New("http 429 rate limited")
		},
	}

	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codexPlugin),
	)
	require.NoError(t, err)

	var liveRefresher agent.LiveQuotaRefresher
	var liveMu sync.Mutex
	var notifyCount atomic.Int32
	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
		LiveLookup: func(p leapmuxv1.AgentProvider) []agent.LiveQuotaRefresher {
			if p != leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE {
				return nil
			}
			liveMu.Lock()
			defer liveMu.Unlock()
			if liveRefresher == nil {
				return nil
			}
			return []agent.LiveQuotaRefresher{liveRefresher}
		},
		OnQuotaChanged: func(context.Context) {
			notifyCount.Add(1)
		},
	})

	// 1. 10 concurrent Refresh calls coalesce through singleflight into 1 provider call.
	const callers = 10
	var wg sync.WaitGroup
	results := make([]*leapmuxv1.RefreshUsageQuotasResponse, callers)
	for i := range callers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
				leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			}, false)
			require.NoError(t, err)
			results[idx] = resp
		}(i)
	}
	close(gate)
	wg.Wait()

	assert.Equal(t, int32(1), claudeCalls.Load())
	assert.Equal(t, int32(1), codexCalls.Load())
	assert.GreaterOrEqual(t, notifyCount.Load(), int32(1))
	require.Len(t, results[0].Snapshots, 1)
	assert.InDelta(t, 0.42, results[0].Snapshots[0].GetUtilization(), 1e-9)

	// Verify per-provider error isolation: Codex error recorded while Claude succeeded.
	var codexStatus *leapmuxv1.UsageQuotaRefreshStatus
	for _, st := range results[0].ProviderStatuses {
		if st.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX {
			codexStatus = st
		}
	}
	require.NotNil(t, codexStatus)
	assert.Contains(t, codexStatus.ErrorMessage, "429")
	assert.NotEmpty(t, codexStatus.RetryAfter)

	// 2. Within 5m TTL, non-force Refresh serves from cache with zero new calls.
	clock.Advance(3 * time.Minute)
	cachedResp, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(1), claudeCalls.Load())
	assert.Equal(t, int32(1), codexCalls.Load())
	for _, ps := range cachedResp.ProviderStatuses {
		assert.True(t, ps.ServedFromCache)
	}

	// 3. Even with force=true, Codex retryAfter (+10m) is strictly honored while Claude invokes LiveQuotaRefresher.
	var liveCalled atomic.Int32
	liveMu.Lock()
	liveRefresher = &stubLiveRefresher{
		fn: func(ctx context.Context) (agent.UsageQuotaPollResult, error) {
			liveCalled.Add(1)
			u := 0.77
			return agent.UsageQuotaPollResult{
				Account: &agent.UsageAccountInfo{IdentityKey: "claude:acct:1", DisplayLabel: "Work"},
				Snapshots: []agent.UsageQuotaObservation{
					{BucketKey: "five_hour", Utilization: &u, Status: leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, ObservedAt: clock.Now().UTC()},
				},
			}, nil
		},
	}
	liveMu.Unlock()

	forceResp, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), liveCalled.Load(), "live refresher takes priority over stateless poll")
	assert.Equal(t, int32(1), claudeCalls.Load(), "stateless poll skipped when live refresher succeeded")
	assert.Equal(t, int32(1), codexCalls.Load(), "force=true must still honor retryAfter")
	assert.InDelta(t, 0.77, forceResp.Snapshots[0].GetUtilization(), 1e-9)

	// 4. Advance past 10m retryAfter: Codex is polled again.
	clock.Advance(8 * time.Minute)
	_, err = collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(2), codexCalls.Load())
}

func TestQuotaCollectorRecordPassivePersistsNotifiesWithoutActivePoll(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	var activePolls atomic.Int32
	claudePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			activePolls.Add(1)
			return agent.UsageQuotaPollResult{}, nil
		},
	}
	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
	)
	require.NoError(t, err)

	var notifyCount atomic.Int32
	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
		OnQuotaChanged: func(context.Context) {
			notifyCount.Add(1)
		},
	})

	u := 0.63
	err = collector.RecordPassive(
		t.Context(),
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		"claude:acct:passive",
		&agent.UsageAccountInfo{
			IdentityKey:  "claude:acct:passive",
			DisplayLabel: "Passive Account",
			PlanTier:     "Max",
		},
		[]agent.UsageQuotaObservation{
			{
				BucketKey:        "five_hour",
				Label:            "5h Window",
				Utilization:      &u,
				Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
				SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
				ObservedAt:       now,
			},
		},
	)
	require.NoError(t, err)
	assert.Equal(t, int32(0), activePolls.Load(), "RecordPassive must never trigger active RPC/HTTP polling")
	assert.Equal(t, int32(1), notifyCount.Load(), "RecordPassive must notify OnQuotaChanged")

	snaps, accts, err := st.ListQuotas(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE})
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	require.Len(t, accts, 1)
	assert.Equal(t, accts[0].Id, snaps[0].AccountId)
	assert.Equal(t, "five_hour", snaps[0].BucketKey)
	assert.InDelta(t, 0.63, snaps[0].GetUtilization(), 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, snaps[0].SourceProvenance)
}

func TestQuotaCollectorCancellingFirstWaiterDoesNotAbortSharedSingleflight(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	started := make(chan struct{})
	release := make(chan struct{})
	var polls atomic.Int32
	claudePlugin := &stubUsageProvider{
		pollFn: func(ctx context.Context, _ agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			if polls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-ctx.Done():
				return agent.UsageQuotaPollResult{}, ctx.Err()
			}
			u := 0.55
			return agent.UsageQuotaPollResult{
				Snapshots: []agent.UsageQuotaObservation{
					{
						BucketKey:        "five_hour",
						Utilization:      &u,
						Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
						SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP,
						ObservedAt:       now,
					},
				},
			}, nil
		},
	}
	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
	)
	require.NoError(t, err)

	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
	})

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	err1Ch := make(chan error, 1)
	go func() {
		_, rErr := collector.Refresh(ctx1, []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, true)
		err1Ch <- rErr
	}()

	<-started

	resp2Ch := make(chan *leapmuxv1.RefreshUsageQuotasResponse, 1)
	err2Ch := make(chan error, 1)
	go func() {
		res, rErr := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, true)
		if rErr != nil {
			err2Ch <- rErr
			return
		}
		resp2Ch <- res
	}()

	// Cancel waiter 1 while shared poll is in flight; waiter 1 gets context.Canceled
	// while waiter 2 still receives the completed singleflight result.
	cancel1()
	require.ErrorIs(t, <-err1Ch, context.Canceled)
	close(release)

	select {
	case rErr := <-err2Ch:
		require.NoError(t, rErr)
	case res := <-resp2Ch:
		require.Len(t, res.Snapshots, 1)
		assert.InDelta(t, 0.55, res.Snapshots[0].GetUtilization(), 1e-9)
	}
	assert.Equal(t, int32(1), polls.Load())
}

func TestQuotaCollectorPassiveCompleteFlagAndFailover(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	var claudeStatelessCalls atomic.Int32
	claudePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			claudeStatelessCalls.Add(1)
			// Account-only stateless result (no snapshots) must NOT mask a live failure.
			return agent.UsageQuotaPollResult{
				Account: &agent.UsageAccountInfo{IdentityKey: "claude:auth"},
			}, nil
		},
	}

	var museStatelessCalls atomic.Int32
	musePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			museStatelessCalls.Add(1)
			u := 0.42
			return agent.UsageQuotaPollResult{
				Snapshots: []agent.UsageQuotaObservation{
					{
						BucketKey:        "five_hour",
						Utilization:      &u,
						Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
						SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP,
						ObservedAt:       now,
					},
				},
			}, nil
		},
	}

	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, musePlugin),
	)
	require.NoError(t, err)

	var liveByProvider sync.Map
	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
		LiveLookup: func(p leapmuxv1.AgentProvider) []agent.LiveQuotaRefresher {
			if v, ok := liveByProvider.Load(p); ok {
				return v.([]agent.LiveQuotaRefresher)
			}
			return nil
		},
	})

	// 1. CompleteSnapshot=false passive event does NOT suppress active Refresh(force=false).
	partialUtil := 0.20
	require.NoError(t, collector.RecordPassive(
		t.Context(),
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		"codex:acct:1",
		nil,
		[]agent.UsageQuotaObservation{{
			BucketKey:        "five_hour",
			Utilization:      &partialUtil,
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
			ObservedAt:       now,
			CompleteSnapshot: false,
		}},
	))
	respPartial, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}, false)
	require.NoError(t, err)
	require.Len(t, respPartial.ProviderStatuses, 1)
	assert.False(t, respPartial.ProviderStatuses[0].ServedFromCache)
	assert.Equal(t, int32(1), museStatelessCalls.Load())

	// 2. CompleteSnapshot=true passive event refreshes the 5-minute TTL cache.
	clock.Advance(QuotaCacheTTL + time.Second)
	completeUtil := 0.35
	require.NoError(t, collector.RecordPassive(
		t.Context(),
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		"codex:acct:1",
		nil,
		[]agent.UsageQuotaObservation{{
			BucketKey:        "five_hour",
			Utilization:      &completeUtil,
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
			ObservedAt:       clock.Now().UTC(),
			CompleteSnapshot: true,
		}},
	))
	respComplete, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}, false)
	require.NoError(t, err)
	require.Len(t, respComplete.ProviderStatuses, 1)
	assert.True(t, respComplete.ProviderStatuses[0].ServedFromCache)
	assert.Equal(t, int32(1), museStatelessCalls.Load())

	// 3. Sibling live refresher failover: broken first tab fails over to healthy second tab.
	siblingUtil := 0.77
	liveByProvider.Store(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, []agent.LiveQuotaRefresher{
		&stubLiveRefresher{
			fn: func(context.Context) (agent.UsageQuotaPollResult, error) {
				return agent.UsageQuotaPollResult{}, errors.New("initializing session")
			},
		},
		&stubLiveRefresher{
			fn: func(context.Context) (agent.UsageQuotaPollResult, error) {
				return agent.UsageQuotaPollResult{
					Snapshots: []agent.UsageQuotaObservation{{
						BucketKey:        "five_hour",
						Utilization:      &siblingUtil,
						Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
						SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
						ObservedAt:       clock.Now().UTC(),
					}},
				}, nil
			},
		},
	})
	respSibling, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, true)
	require.NoError(t, err)
	require.Len(t, respSibling.ProviderStatuses, 1)
	assert.Empty(t, respSibling.ProviderStatuses[0].ErrorMessage)
	assert.Equal(t, int32(0), claudeStatelessCalls.Load())

	// 4. Account-only stateless PollUsageQuota does NOT mask a live error.
	clock.Advance(QuotaForceCooldown)
	liveByProvider.Store(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, []agent.LiveQuotaRefresher{
		&stubLiveRefresher{
			fn: func(context.Context) (agent.UsageQuotaPollResult, error) {
				return agent.UsageQuotaPollResult{}, errors.New("live rpc 500")
			},
		},
	})
	respNoMask, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, true)
	require.NoError(t, err)
	require.Len(t, respNoMask.ProviderStatuses, 1)
	assert.Contains(t, respNoMask.ProviderStatuses[0].ErrorMessage, "live rpc 500")
	assert.Equal(t, int32(1), claudeStatelessCalls.Load())

	// 5. Stateless PollUsageQuota with real snapshots recovers from a broken live pipe unless DisableStatelessFallback is set.
	clock.Advance(QuotaForceCooldown)
	liveByProvider.Store(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, []agent.LiveQuotaRefresher{
		&stubLiveRefresher{
			fn: func(context.Context) (agent.UsageQuotaPollResult, error) {
				return agent.UsageQuotaPollResult{}, errors.New("broken rpc pipe")
			},
		},
	})
	respFallback, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}, true)
	require.NoError(t, err)
	require.Len(t, respFallback.ProviderStatuses, 1)
	assert.Empty(t, respFallback.ProviderStatuses[0].ErrorMessage)
	assert.Equal(t, int32(2), museStatelessCalls.Load())

	clock.Advance(QuotaForceCooldown)
	liveByProvider.Store(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, []agent.LiveQuotaRefresher{
		&stubLiveRefresher{
			fn: func(context.Context) (agent.UsageQuotaPollResult, error) {
				return agent.UsageQuotaPollResult{DisableStatelessFallback: true}, errors.New("scoped endpoint failed")
			},
		},
	})
	respDisabled, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}, true)
	require.NoError(t, err)
	require.Len(t, respDisabled.ProviderStatuses, 1)
	assert.Contains(t, respDisabled.ProviderStatuses[0].ErrorMessage, "scoped endpoint failed")
	assert.Equal(t, int32(2), museStatelessCalls.Load(), "DisableStatelessFallback must skip PollUsageQuota")
}

func TestQuotaCollectorForceCooldownAndInferredRateLimitBackoff(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	var claudeCalls atomic.Int32
	claudePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			claudeCalls.Add(1)
			u := 0.30
			return agent.UsageQuotaPollResult{
				Snapshots: []agent.UsageQuotaObservation{{
					BucketKey:        "five_hour",
					Utilization:      &u,
					Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
					SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
					ObservedAt:       clock.Now().UTC(),
				}},
			}, nil
		},
	}

	var agyCalls atomic.Int32
	agyPlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			agyCalls.Add(1)
			// Return a rate-limit error without setting RetryAfter explicitly.
			return agent.UsageQuotaPollResult{}, errors.New("rpc error: code = RESOURCE_EXHAUSTED desc = quota exceeded")
		},
	}

	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, agyPlugin),
	)
	require.NoError(t, err)

	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
	})

	// Initial fetch succeeds for Claude and triggers inferred 15m backoff for Antigravity.
	resp1, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(1), claudeCalls.Load())
	assert.Equal(t, int32(1), agyCalls.Load())

	var agyStatus *leapmuxv1.UsageQuotaRefreshStatus
	for _, ps := range resp1.ProviderStatuses {
		if ps.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI {
			agyStatus = ps
		}
	}
	require.NotNil(t, agyStatus)
	assert.Equal(t, now.Add(QuotaRateLimitBackoff).Format(time.RFC3339), agyStatus.RetryAfter)

	// Within QuotaForceCooldown (60s), even force=true serves Claude from cache and skips polling.
	clock.Advance(30 * time.Second)
	respCooldown, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), claudeCalls.Load(), "force=true must honor QuotaForceCooldown")
	assert.Equal(t, int32(1), agyCalls.Load(), "force=true must honor inferred QuotaRateLimitBackoff")
	for _, ps := range respCooldown.ProviderStatuses {
		assert.True(t, ps.ServedFromCache)
		assert.NotEmpty(t, ps.RetryAfter)
	}

	// Past QuotaForceCooldown (60s) but still inside QuotaCacheTTL (5m):
	// force=false stays cached, force=true polls Claude while Antigravity stays backed off.
	clock.Advance(31 * time.Second)
	respStillCached, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, false)
	require.NoError(t, err)
	assert.True(t, respStillCached.ProviderStatuses[0].ServedFromCache)
	assert.Equal(t, int32(1), claudeCalls.Load())

	_, err = collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, true)
	require.NoError(t, err)
	assert.Equal(t, int32(2), claudeCalls.Load(), "force=true polls once QuotaForceCooldown elapses")
	assert.Equal(t, int32(1), agyCalls.Load(), "Antigravity remains backed off during 15m window")

	// Past the 15m inferred backoff: Antigravity is eligible to poll again.
	clock.Advance(QuotaRateLimitBackoff)
	_, err = collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(2), agyCalls.Load())
}
