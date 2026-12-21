package antigravity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityQuotaPublishesNativeGroupsAndWindows(t *testing.T) {
	a, sink := testAgent(t)
	var mu sync.Mutex
	var requests []string
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case languageServerService + "GetCascadeModelConfigData":
			_, _ = w.Write([]byte(`{"clientModelConfigs":[
                {"modelId":"gemini-4-neon-high","modelOrAlias":{"model":"NEONH"},"quotaInfo":{"remainingFraction":0.8719}},
                {"modelId":"gemini-4-neon-low","modelOrAlias":{"model":"NEONL"},"quotaInfo":{"remainingFraction":0.8719}},
                {"modelId":"claude-opus-5.5-high","modelOrAlias":{"model":"OPUS"},"quotaInfo":{"remainingFraction":1}}
            ]}`))
		case languageServerService + "RetrieveUserQuotaSummary":
			var request json.RawMessage
			if assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
				assert.JSONEq(t, `{"request":{}}`, string(request))
			}
			_, _ = w.Write([]byte(`{"response":{"groups":[
                {"displayName":"Gemini Models","buckets":[
                    {"bucketId":"gemini-weekly","displayName":"Weekly Limit Remaining","window":"weekly","remainingFraction":0.8719,"resetTime":"2026-11-28T12:01:30Z"},
                    {"bucketId":"gemini-5h","displayName":"Five Hour Limit Remaining","window":"5h","remainingFraction":0.25}
                ]},
                {"displayName":"Claude and GPT models","buckets":[
                    {"bucketId":"3p-weekly","displayName":"Weekly Limit Remaining","window":"weekly","remainingFraction":1},
                    {"bucketId":"3p-5h","displayName":"Five Hour Limit Remaining","window":"5h","remainingFraction":0}
                ]}
            ],"buckets":[
                {"bucketId":"gemini-weekly","remainingFraction":0},
                {"bucketId":"credits","displayName":"AI credits","remainingAmount":"42"}
            ]}}`))
		default:
			http.NotFound(w, r)
		}
	})
	a.refreshAccountQuota()
	a.refreshAccountCatalog()
	mu.Lock()
	assert.ElementsMatch(t, []string{
		languageServerService + "GetCascadeModelConfigData",
		languageServerService + "RetrieveUserQuotaSummary",
		languageServerService + "GetUserStatus",
		languageServerService + "GetAuthStatus",
	}, requests)
	mu.Unlock()
	value, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	require.True(t, ok)
	update := value.(map[string]any)
	assert.Equal(t, contracts.RateLimitUpdateModeReplace, update[contracts.RateLimitUpdateFieldMode])
	values := update[contracts.RateLimitUpdateFieldValues].(map[string]any)
	require.Len(t, values, 4)
	weekly, ok := values["gemini-weekly"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Gemini Models · Weekly", weekly[contracts.RateLimitFieldLabel])
	assert.Equal(t, contracts.RateLimitStatusAllowed, weekly[contracts.RateLimitFieldStatus])
	assert.InDelta(t, 0.1281, weekly[contracts.RateLimitFieldUtilization], 1e-9)
	assert.Equal(t, time.Date(2026, 11, 28, 12, 1, 30, 0, time.UTC).Unix(), weekly[contracts.RateLimitFieldResetsAt])
	assert.Equal(t, map[string]any{
		contracts.RateLimitFieldLabel:       "Gemini Models · 5-hour",
		contracts.RateLimitFieldStatus:      contracts.RateLimitStatusAllowed,
		contracts.RateLimitFieldUtilization: 0.75,
	}, values["gemini-5h"])
	assert.Equal(t, map[string]any{
		contracts.RateLimitFieldLabel:       "Claude and GPT models · Weekly",
		contracts.RateLimitFieldStatus:      contracts.RateLimitStatusAllowed,
		contracts.RateLimitFieldUtilization: float64(0),
	}, values["3p-weekly"])
	assert.Equal(t, map[string]any{
		contracts.RateLimitFieldLabel:       "Claude and GPT models · 5-hour",
		contracts.RateLimitFieldStatus:      contracts.RateLimitStatusExceeded,
		contracts.RateLimitFieldUtilization: float64(1),
	}, values["3p-5h"])
}

func TestAntigravityQuotaFractionLimitsAndEmptyReplacement(t *testing.T) {
	for _, tc := range []struct {
		name, bucket string
		count        int
		utilization  float64
		status       string
	}{
		{"below zero", `{"bucketId":"pool","remainingFraction":-0.2}`, 1, 1, contracts.RateLimitStatusExceeded},
		{"above one", `{"bucketId":"pool","remainingFraction":1.2}`, 1, 0, contracts.RateLimitStatusAllowed},
		{"disabled", `{"bucketId":"pool","remainingFraction":0,"disabled":true}`, 0, 0, ""},
		{"no fraction", `{"bucketId":"pool","resetTime":"2026-11-22T12:00:00Z"}`, 0, 0, ""},
		{"no ID", `{"displayName":"Unnamed limit","remainingFraction":0.5}`, 0, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != languageServerService+"RetrieveUserQuotaSummary" {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				_, _ = fmt.Fprintf(w, `{"response":{"buckets":[%s]}}`, tc.bucket)
			})
			a.refreshAccountQuota()
			value, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
			require.True(t, ok)
			values := value.(map[string]any)[contracts.RateLimitUpdateFieldValues].(map[string]any)
			require.Len(t, values, tc.count)
			if tc.count > 0 {
				pool := values["pool"].(map[string]any)
				assert.Equal(t, tc.utilization, pool[contracts.RateLimitFieldUtilization])
				assert.Equal(t, tc.status, pool[contracts.RateLimitFieldStatus])
			}

			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"response":{}}`)) })
			a.refreshAccountQuota()
			value, ok = sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
			require.True(t, ok)
			assert.Empty(t, value.(map[string]any)[contracts.RateLimitUpdateFieldValues])
		})
	}
}

func TestAntigravityQuotaFailureKeepsLastSnapshotAndRefreshesCatalog(t *testing.T) {
	a, sink := testAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == languageServerService+"RetrieveUserQuotaSummary" {
			_, _ = w.Write([]byte(`{"response":{"buckets":[{"bucketId":"gemini-weekly","remainingFraction":0.8}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	a.refreshAccountQuota()
	before, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	require.True(t, ok)

	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == languageServerService+"RetrieveUserQuotaSummary" {
			http.Error(w, "The quota service is unavailable.", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"clientModelConfigs":[{"modelId":"gemini-updated","modelOrAlias":{"model":"UPDATED"}}]}`))
	})
	a.refreshAccountQuota()
	a.refreshAccountCatalog()
	after, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	require.True(t, ok)
	assert.Equal(t, before, after)
	assert.NotNil(t, agent.FindAvailableModel(a.catalog.models, "gemini-updated"))
}

func TestAntigravityKeepsQuotaWhenResponseIsMissing(t *testing.T) {
	a, sink := testAgent(t)
	for _, body := range []string{`{"response":{"buckets":[{"bucketId":"pool","remainingFraction":0.8}]}}`, `{}`, `{"response":null}`, ""} {
		a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == languageServerService+"RetrieveUserQuotaSummary" {
				_, _ = w.Write([]byte(body))
			} else {
				_, _ = w.Write([]byte(`{}`))
			}
		})
		a.refreshAccountQuota()
		value, present := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
		require.True(t, present)
		assert.Contains(t, value.(map[string]any)[contracts.RateLimitUpdateFieldValues], "pool", "reply %q", body)
	}
}

func TestAntigravityQuotaRefreshContinuesWhileCatalogIsHeld(t *testing.T) {
	mockClock := quartz.NewMock(t)
	mockClock.Set(time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC))
	sink := &agenttest.Sink{Plugin: Registration().Plugin}
	a := newAgentState(agent.NewProviderServices(sink), antigravityRPC{}, t.TempDir(), mockClock)
	t.Cleanup(a.streamCancel)
	a.Mu.Lock()
	a.installRoot("cascade", false)
	a.Mu.Unlock()

	catalog := make(chan struct{}, 2)
	quota := make(chan struct{}, 2)
	release, unblock := newTestGate(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetCascadeModelConfigData":
			catalog <- struct{}{}
			<-release
			_, _ = w.Write([]byte(`{}`))
		case languageServerService + "RetrieveUserQuotaSummary":
			quota <- struct{}{}
			_, _ = w.Write([]byte(`{"response":{}}`))
		default:
			http.NotFound(w, r)
		}
	})
	defer func() { unblock(); a.accountRefreshWork.CloseAndWait() }()
	a.beginTurn(a.root)
	require.NoError(t, a.endTurn(a.root, agent.MessageCompletionComplete))
	receiveTestValue(t, catalog)
	receiveTestValue(t, quota)
	require.Eventually(t, func() bool {
		return a.quotaRefreshWithinCooldown()
	}, time.Second, time.Millisecond)
	mockClock.Advance(antigravityQuotaRefreshCooldown)
	a.beginTurn(a.root)
	require.NoError(t, a.endTurn(a.root, agent.MessageCompletionComplete))
	receiveTestValue(t, quota)
}

func TestAntigravityPostTurnQuotaRefreshRespectsCooldown(t *testing.T) {
	t.Parallel()
	mockClock := quartz.NewMock(t)
	mockClock.Set(time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC))
	sink := &agenttest.Sink{Plugin: Registration().Plugin}
	a := newAgentState(agent.NewProviderServices(sink), antigravityRPC{}, t.TempDir(), mockClock)
	t.Cleanup(a.streamCancel)
	a.Mu.Lock()
	a.installRoot("cascade", false)
	a.Mu.Unlock()

	var quotaCalls atomic.Int32
	quotaDone := make(chan struct{}, 4)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "RetrieveUserQuotaSummary":
			quotaCalls.Add(1)
			_, _ = w.Write([]byte(`{"response":{"buckets":[{"bucketId":"gemini-5h","remainingFraction":0.7}]}}`))
			quotaDone <- struct{}{}
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	defer a.accountRefreshWork.CloseAndWait()

	// First turn fetches quota once.
	a.beginTurn(a.root)
	require.NoError(t, a.endTurn(a.root, agent.MessageCompletionComplete))
	receiveTestValue(t, quotaDone)
	require.Eventually(t, func() bool {
		return a.quotaRefreshWithinCooldown()
	}, time.Second, time.Millisecond)

	// Second turn inside the 60s cooldown skips RetrieveUserQuotaSummary.
	mockClock.Advance(antigravityQuotaRefreshCooldown - time.Second)
	a.beginTurn(a.root)
	require.NoError(t, a.endTurn(a.root, agent.MessageCompletionComplete))
	a.accountRefreshWork.CloseAndWait()
	assert.Equal(t, int32(1), quotaCalls.Load())

	// Third turn once the cooldown elapses fetches quota again.
	a.accountRefreshWork = providerkit.CoalescingWork{}
	mockClock.Advance(time.Second)
	a.beginTurn(a.root)
	require.NoError(t, a.endTurn(a.root, agent.MessageCompletionComplete))
	receiveTestValue(t, quotaDone)
	assert.Equal(t, int32(2), quotaCalls.Load())
}

func TestAntigravityLateQuotaCannotReplaceNewSessionReading(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	entered := make(chan struct{})
	release, unblock := newTestGate(t)
	var started atomic.Bool
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if !started.Swap(true) {
			close(entered)
			<-release
			_, _ = w.Write([]byte(`{"response":{"buckets":[{"bucketId":"old","remainingFraction":0}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"response":{"buckets":[{"bucketId":"current","remainingFraction":1}]}}`))
	})
	defer unblock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.refreshAccountQuota()
	}()
	receiveTestValue(t, entered)
	a.Mu.Lock()
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	a.sink.AdoptNativeSession("replacement")
	a.refreshAccountQuota()
	unblock()
	receiveTestValue(t, done)

	updates := sink.SessionInfoValues(contracts.SessionInfoKeyRateLimits)
	require.Len(t, updates, 1)
	windows := updates[0].(map[string]any)[contracts.RateLimitUpdateFieldValues]
	assert.Contains(t, windows, "current")
	assert.NotContains(t, windows, "old")
}
