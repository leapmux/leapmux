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
	// A caller can start after the shared poll ends and be served from cache.
	// That caller must still read the polled snapshot, so every caller holds it.
	for i, resp := range results {
		require.Len(t, resp.Snapshots, 1, "caller %d", i)
		assert.InDelta(t, 0.42, resp.Snapshots[0].GetUtilization(), 1e-9, "caller %d", i)
	}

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

func TestQuotaCollectorReportsRejectedSnapshotAndKeepsTheFetch(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	clock.Set(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	st, _ := openTestUsageStore(t, clock)

	claude := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	var polls atomic.Int32
	plugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			polls.Add(1)
			u := 0.5
			return agent.UsageQuotaPollResult{
				Snapshots: []agent.UsageQuotaObservation{{
					BucketKey:   "five_hour",
					Utilization: &u,
					// Outside the CHECK range of usage_quota_snapshots.status, so the store rejects the snapshot.
					Status:     leapmuxv1.UsageQuotaStatus(99),
					ObservedAt: clock.Now().UTC(),
				}},
			}, nil
		},
	}
	reg, err := agent.NewRegistry(testStubRegistration(claude, plugin))
	require.NoError(t, err)

	var notifyCount atomic.Int32
	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:          st,
		Registry:       reg,
		Clock:          clock,
		OnQuotaChanged: func(context.Context) { notifyCount.Add(1) },
	})

	resp, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{claude}, false)
	require.NoError(t, err)
	require.Len(t, resp.ProviderStatuses, 1)
	assert.Contains(t, resp.ProviderStatuses[0].ErrorMessage, "CHECK constraint failed")
	assert.False(t, resp.ProviderStatuses[0].ServedFromCache)
	assert.Empty(t, resp.Snapshots)
	assert.Zero(t, notifyCount.Load(), "a rejected snapshot changes no stored quota")

	// The poll succeeded, so a local store failure does not make the provider
	// due again: a refresh within the cache TTL serves from cache.
	cached, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{claude}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(1), polls.Load())
	require.Len(t, cached.ProviderStatuses, 1)
	assert.True(t, cached.ProviderStatuses[0].ServedFromCache)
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
	var agySucceed atomic.Bool
	agyPlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			agyCalls.Add(1)
			if agySucceed.Load() {
				u := 0.20
				return agent.UsageQuotaPollResult{
					Snapshots: []agent.UsageQuotaObservation{{
						BucketKey:        "gemini-5h",
						Utilization:      &u,
						Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
						SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
						ObservedAt:       clock.Now().UTC(),
					}},
				}, nil
			}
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

	// Initial fetch succeeds for Claude and triggers initial 5m exponential backoff for Antigravity.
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
	assert.Equal(t, now.Add(5*time.Minute).Format(time.RFC3339), agyStatus.RetryAfter)

	// Within QuotaForceCooldown (60s), even force=true serves Claude from cache and skips polling.
	clock.Advance(30 * time.Second)
	respCooldown, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), claudeCalls.Load(), "force=true must honor QuotaForceCooldown")
	assert.Equal(t, int32(1), agyCalls.Load(), "force=true must honor exponential backoff")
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
	assert.Equal(t, int32(1), agyCalls.Load(), "Antigravity remains backed off during 5m window")

	// Consecutive rate-limit failures double: 5m -> 10m -> 20m -> 40m -> 60m -> 60m.
	clock.Advance(4 * time.Minute)
	expectedDelays := []time.Duration{
		10 * time.Minute,
		20 * time.Minute,
		40 * time.Minute,
		60 * time.Minute,
		60 * time.Minute,
	}
	for i, wantDelay := range expectedDelays {
		before := clock.Now().UTC()
		resp, refreshErr := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
			leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
		}, false)
		require.NoError(t, refreshErr)
		require.Len(t, resp.ProviderStatuses, 1)
		assert.Equal(t, int32(i+2), agyCalls.Load())
		assert.Equal(t, before.Add(wantDelay).Format(time.RFC3339), resp.ProviderStatuses[0].RetryAfter, "failure #%d", i+2)
		clock.Advance(wantDelay)
	}

	// A successful refresh resets consecutive failures so the next failure starts at 5m again.
	agySucceed.Store(true)
	respOK, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, false)
	require.NoError(t, err)
	assert.Empty(t, respOK.ProviderStatuses[0].RetryAfter)

	clock.Advance(QuotaCacheTTL)
	agySucceed.Store(false)
	beforeReset := clock.Now().UTC()
	respReset, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, beforeReset.Add(5*time.Minute).Format(time.RFC3339), respReset.ProviderStatuses[0].RetryAfter)
}

func TestQuotaCollectorParsesExplicitErrorRetryAfterAndClampsToOneHour(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		errText  string
		wantOK   bool
		wantTime time.Time
	}{
		{
			name:     "rfc3339 timestamp",
			errText:  "429 rate limited: retry after 2026-12-21T15:12:00Z",
			wantOK:   true,
			wantTime: now.Add(12 * time.Minute),
		},
		{
			name:     "http date header",
			errText:  "HTTP 429 Too Many Requests (Retry-After: Mon, 21 Dec 2026 15:25:00 GMT)",
			wantOK:   true,
			wantTime: now.Add(25 * time.Minute),
		},
		{
			name:     "go composite duration",
			errText:  "rate_limit_exceeded: retry after 2m30s",
			wantOK:   true,
			wantTime: now.Add(2*time.Minute + 30*time.Second),
		},
		{
			name:     "human minutes",
			errText:  "quota exceeded, please try again in 18 minutes",
			wantOK:   true,
			wantTime: now.Add(18 * time.Minute),
		},
		{
			name:     "bare delta seconds",
			errText:  "HTTP 429: Retry-After: 180",
			wantOK:   true,
			wantTime: now.Add(180 * time.Second),
		},
		{
			name:     "over one hour clamps to 1h",
			errText:  "HTTP 429: retry after 2h30m",
			wantOK:   true,
			wantTime: now.Add(QuotaRetryAfterMax),
		},
		{
			name:    "unrelated non-rate-limit error ignored",
			errText: "socket dial failed after wait 30s",
			wantOK:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parsed, ok := parseRetryAfterFromError(errors.New(tc.errText), now)
			if !tc.wantOK {
				assert.False(t, ok)
				return
			}
			require.True(t, ok)
			clamped, clampedOK := clampRetryAfter(parsed, now)
			require.True(t, clampedOK)
			assert.Equal(t, tc.wantTime, clamped)
		})
	}

	// Explicit res.RetryAfter beyond 1h is also clamped to QuotaRetryAfterMax.
	clock := testutil.NewQuartzMock(t)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	claudePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			return agent.UsageQuotaPollResult{
				RetryAfter: now.Add(3 * time.Hour),
			}, errors.New("HTTP 429")
		},
	}
	codexPlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			return agent.UsageQuotaPollResult{}, errors.New("429 Too Many Requests; please try again in 7 minutes")
		},
	}
	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codexPlugin),
	)
	require.NoError(t, err)

	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
	})
	resp, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, false)
	require.NoError(t, err)
	byProvider := make(map[leapmuxv1.AgentProvider]*leapmuxv1.UsageQuotaRefreshStatus, len(resp.ProviderStatuses))
	for _, ps := range resp.ProviderStatuses {
		byProvider[ps.AgentProvider] = ps
	}
	assert.Equal(t, now.Add(QuotaRetryAfterMax).Format(time.RFC3339), byProvider[leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE].RetryAfter)
	assert.Equal(t, now.Add(7*time.Minute).Format(time.RFC3339), byProvider[leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX].RetryAfter)
}

func TestQuotaCollectorPersistsCooldownAndCacheAcrossRestart(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	var claudeCalls atomic.Int32
	var codexCalls atomic.Int32
	claudePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			claudeCalls.Add(1)
			return agent.UsageQuotaPollResult{}, errors.New("HTTP 429 rate limit exceeded")
		},
	}
	codexPlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			codexCalls.Add(1)
			u := 0.5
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
	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codexPlugin),
	)
	require.NoError(t, err)

	// Collector 1 populates both a 5m rate-limit backoff (Claude) and a fresh fetch (Codex).
	collector1 := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
	})
	_, err = collector1.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(1), claudeCalls.Load())
	assert.Equal(t, int32(1), codexCalls.Load())

	// Simulate Worker restart: Collector 2 reads persisted state from the same Store.
	clock.Advance(30 * time.Second)
	collector2 := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
	})

	// Both Claude (5m backoff) and Codex (60s force cooldown) are still served from cache even with force=true.
	respAfterRestart, err := collector2.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), claudeCalls.Load(), "persisted retryAfter must survive restart")
	assert.Equal(t, int32(1), codexCalls.Load(), "persisted lastFetchedAt must survive restart")
	for _, ps := range respAfterRestart.ProviderStatuses {
		assert.True(t, ps.ServedFromCache)
		assert.NotEmpty(t, ps.RetryAfter)
	}

	// After Claude's first 5m backoff expires, a second failure on Collector 2 doubles to 10m
	// (proving consecutive_failures also survived restart).
	clock.Advance(5 * time.Minute)
	beforeSecondFail := clock.Now().UTC()
	respSecondFail, err := collector2.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, int32(2), claudeCalls.Load())
	assert.Equal(t, beforeSecondFail.Add(10*time.Minute).Format(time.RFC3339), respSecondFail.ProviderStatuses[0].RetryAfter)
}

type stubHTTPStatusRetryError struct {
	code       int
	retryAfter string
	msg        string
}

func (e *stubHTTPStatusRetryError) Error() string          { return e.msg }
func (e *stubHTTPStatusRetryError) HTTPStatusCode() int    { return e.code }
func (e *stubHTTPStatusRetryError) HTTPRetryAfter() string { return e.retryAfter }

func TestQuotaCollectorStructuredHTTPRetryAfterPrecedence(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	// 1. Structured HTTP Retry-After header takes priority over res.RetryAfter and error-text regex.
	claudePlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			return agent.UsageQuotaPollResult{
				RetryAfter: now.Add(20 * time.Minute),
			}, &stubHTTPStatusRetryError{
				code:       429,
				retryAfter: "240",
				msg:        "HTTP 429: retry after 999s",
			}
		},
	}
	// 2. Structured HTTP 429 without Retry-After header and without "429"/"rate limit" text still triggers 5m exponential backoff.
	codexPlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			return agent.UsageQuotaPollResult{}, &stubHTTPStatusRetryError{
				code: 429,
				msg:  "upstream busy",
			}
		},
	}
	// 3. Structured HTTP-date Retry-After header beyond 1h clamps to QuotaRetryAfterMax.
	agyPlugin := &stubUsageProvider{
		pollFn: func(context.Context, agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
			return agent.UsageQuotaPollResult{}, &stubHTTPStatusRetryError{
				code:       429,
				retryAfter: "Mon, 21 Dec 2026 19:30:00 GMT",
				msg:        "upstream throttled",
			}
		},
	}

	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codexPlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, agyPlugin),
	)
	require.NoError(t, err)

	collector := NewQuotaCollector(QuotaCollectorConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
	})
	resp, err := collector.Refresh(t.Context(), []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
	}, false)
	require.NoError(t, err)

	byProvider := make(map[leapmuxv1.AgentProvider]*leapmuxv1.UsageQuotaRefreshStatus, len(resp.ProviderStatuses))
	for _, ps := range resp.ProviderStatuses {
		byProvider[ps.AgentProvider] = ps
	}
	assert.Equal(t, now.Add(240*time.Second).Format(time.RFC3339), byProvider[leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE].RetryAfter)
	assert.Equal(t, now.Add(QuotaBackoffInitial).Format(time.RFC3339), byProvider[leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX].RetryAfter)
	assert.Equal(t, now.Add(QuotaRetryAfterMax).Format(time.RFC3339), byProvider[leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI].RetryAfter)
}
