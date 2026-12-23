package usage

import (
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiveTrackerBurnWindowCrashCloseDecayAndStopLatch(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC)
	clock.Set(now)

	var mu sync.Mutex
	var snapshots []*leapmuxv1.UsageLiveActivityLevel
	tracker := NewLiveTracker(clock, nil, func(level *leapmuxv1.UsageLiveActivityLevel) {
		mu.Lock()
		snapshots = append(snapshots, level)
		mu.Unlock()
	})

	metaA := LiveAgentMeta{
		AgentID:            "agent-a",
		Title:              "Refactor Pool",
		Provider:           leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		AccountIdentityKey: "claude:acct:1",
		ModelID:            "claude-opus-4-6",
		WorkspaceHint:      "leapmux",
	}
	metaB := LiveAgentMeta{
		AgentID:  "agent-b",
		Title:    "Matrix Run",
		Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}

	// Start active turn on A and B, emit context usage and tokens on A.
	pctA := 62.5
	tracker.OnTurnStateChanged("agent-a", true, &metaA)
	tracker.OnContextUsage("agent-a", ContextUsageReading{
		ContextPercent: &pctA,
		ContextTokens:  125_000,
		ContextWindow:  200_000,
	}, &metaA)
	tracker.OnUsageRecorded("agent-a", agent.UsageRecord{
		UncachedInputTokens:      10_000,
		CacheReadTokens:          90_000,
		NonReasoningOutputTokens: 5_000,
	}, metaA)
	tracker.OnTurnStateChanged("agent-b", true, &metaB)
	// Emit tokens without context_window on B: ContextPercent stays nil while ContextTokens is preserved.
	tracker.OnContextUsage("agent-b", ContextUsageReading{
		ContextTokens: 80_000,
	}, &metaB)

	snap := tracker.Snapshot()
	require.Len(t, snap.BurningTabs, 2)
	assert.Equal(t, "agent-a", snap.BurningTabs[0].AgentId)
	assert.True(t, snap.BurningTabs[0].ActiveTurn)
	require.NotNil(t, snap.BurningTabs[0].ContextPercent)
	assert.InDelta(t, 62.5, snap.BurningTabs[0].GetContextPercent(), 1e-6)
	assert.Equal(t, int64(125_000), snap.BurningTabs[0].ContextTokens)
	assert.Equal(t, int64(200_000), snap.BurningTabs[0].ContextWindow)
	assert.InDelta(t, 90.0, snap.BurningTabs[0].CacheHitPercent, 1e-6)
	assert.Equal(t, int64(21_000), snap.BurningTabs[0].TokensPerMin) // 105,000 / 5m
	assert.Equal(t, "agent-b", snap.BurningTabs[1].AgentId)
	assert.Nil(t, snap.BurningTabs[1].ContextPercent)
	assert.Equal(t, int64(80_000), snap.BurningTabs[1].ContextTokens)

	// Scheduled retries appear in snapshot.
	tracker.OnRetryQueueChanged([]*leapmuxv1.UsageScheduledRetry{
		{
			AgentId:       "agent-b",
			InputId:       "inp-1",
			Title:         "Matrix Run",
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			ScheduledAt:   now.Add(15 * time.Minute).Format(time.RFC3339),
			Reason:        "usage_limit",
		},
	})
	assert.Len(t, tracker.Snapshot().ScheduledRetries, 1)

	// Crash on B clears active_turn and removes B (0 recent tokens).
	tracker.OnTurnStateChanged("agent-b", false, nil)
	snap = tracker.Snapshot()
	require.Len(t, snap.BurningTabs, 1)
	assert.Equal(t, "agent-a", snap.BurningTabs[0].AgentId)

	// End turn on A: A remains in burning_tabs until 5-minute decay timer fires.
	// OnTurnStateChanged arms the decay timer synchronously on the mock clock.
	tracker.OnTurnStateChanged("agent-a", false, nil)

	snap = tracker.Snapshot()
	require.Len(t, snap.BurningTabs, 1)
	assert.False(t, snap.BurningTabs[0].ActiveTurn)

	// Advance clock by 5 minutes: decay timer fires and drops idle A.
	w := clock.Advance(LiveBurnWindow)
	w.MustWait(t.Context())
	assert.Empty(t, tracker.Snapshot().BurningTabs)

	// Close/archive removes an active agent immediately.
	tracker.OnTurnStateChanged("agent-a", true, &metaA)
	require.Len(t, tracker.Snapshot().BurningTabs, 1)
	tracker.OnAgentClosed("agent-a")
	assert.Empty(t, tracker.Snapshot().BurningTabs)

	// Post-Stop latch: late callbacks never mutate state or re-arm timers.
	tracker.Stop()
	tracker.OnTurnStateChanged("agent-a", true, &metaA)
	tracker.OnUsageRecorded("agent-a", agent.UsageRecord{UncachedInputTokens: 5000}, metaA)
	assert.Empty(t, tracker.Snapshot().BurningTabs)
}

// The model catalog supplies the window only when the agent states neither a window nor a percentage.
func TestLiveTrackerContextWindowOfTheCatalog(t *testing.T) {
	t.Parallel()

	percent := 9.0
	for name, tc := range map[string]struct {
		reading     ContextUsageReading
		model       string
		wantWindow  int64
		wantPercent *float64
	}{
		"no window and no percentage": {ContextUsageReading{ContextTokens: 12_000}, "known", 48_000, new(25.0)},
		"an unknown model":            {ContextUsageReading{ContextTokens: 12_000}, "unknown", 0, nil},
		"a percentage of the agent":   {ContextUsageReading{ContextTokens: 12_000, ContextPercent: &percent}, "known", 0, &percent},
		"a window of the agent":       {ContextUsageReading{ContextTokens: 12_000, ContextWindow: 96_000}, "known", 96_000, nil},
	} {
		tracker := NewLiveTracker(testutil.NewQuartzMock(t), func(provider leapmuxv1.AgentProvider, model string) int64 {
			assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, provider)
			if model == "known" {
				return 48_000
			}
			return 0
		}, nil)
		meta := LiveAgentMeta{AgentID: "agent", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, ModelID: tc.model}
		tracker.OnTurnStateChanged("agent", true, &meta)
		tracker.OnContextUsage("agent", tc.reading, &meta)
		tabs := tracker.Snapshot().BurningTabs
		tracker.Stop()
		require.Len(t, tabs, 1, name)
		assert.Equal(t, tc.wantWindow, tabs[0].ContextWindow, name)
		assert.Equal(t, tc.wantPercent, tabs[0].ContextPercent, name)
	}
}
