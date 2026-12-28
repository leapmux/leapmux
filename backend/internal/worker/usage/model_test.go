package usage

import (
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsageModelFamily(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock.Set(now)
	_, database := openTestUsageStore(t, clock)
	engine, err := NewEngine(EngineConfig{SQLDB: database, Catalog: testCatalogSource(t), Registry: testRegistry(t), Clock: clock})
	require.NoError(t, err)
	defer engine.Stop(nil)

	const agy = leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI
	const codex = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	const scan = leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN
	const live = leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE
	const family = "gemini-4-neon"
	record := func(provider leapmuxv1.AgentProvider, origin leapmuxv1.UsageSourceOrigin, key, model string, tokens int64, at time.Time) {
		t.Helper()
		inserted, err := engine.Store.RecordUsageEvent(ctx, RecordEventInput{
			Provider: provider, SourceOrigin: origin,
			Record: agent.UsageRecord{
				DedupKey: key, AgentSessionID: "session", ModelID: model, ServingModelID: "wire-" + key,
				OccurredAt: at, UncachedInputTokens: tokens,
			},
		})
		require.NoError(t, err)
		require.True(t, inserted)
	}
	engine.RecordLiveUsage(ctx, agy, LiveAgentMeta{AgentID: "tab", Provider: agy}, agent.UsageRecord{
		AgentSessionID: "session", DedupKey: "one", ModelID: family + "-high", ServingModelID: "wire-one",
		UncachedInputTokens: 1_000_000, OccurredAt: now,
	})
	active := engine.CurrentLiveActivityLevel()
	require.Len(t, active.BurningTabs, 1)
	assert.Equal(t, family, active.BurningTabs[0].ModelId)
	record(agy, scan, "two", family+"-low", 1_000_000, now.Add(time.Minute))
	record(agy, scan, "other", "gemini-3.8-flash", 1_500_000, now.Add(2*time.Minute))
	record(agy, scan, "prior", family+"-medium", 500_000, now.Add(-90*time.Minute))
	record(codex, live, "unrelated", family+"-high", 100, now)
	record(codex, live, "distinct", "gpt-5.1-codex-max", 200, now)

	for model, rate := range map[string]int64{family: 2_000_000, family + "-high": 5_000_000} {
		_, err := engine.SetPriceOverride(ctx, &leapmuxv1.SetUsagePriceOverrideRequest{
			Override: &leapmuxv1.UsagePriceOverride{ModelPattern: model, InputUsdPerMtokMicros: rate},
		})
		require.NoError(t, err)
	}
	filter := &leapmuxv1.UsageFilter{StartRfc3339: now.Format(time.RFC3339), EndRfc3339: now.Add(2*time.Hour - time.Second).Format(time.RFC3339)}
	sessions, err := engine.QuerySessions(ctx, &leapmuxv1.QueryUsageSessionsRequest{Filter: filter})
	require.NoError(t, err)
	require.Len(t, sessions.Sessions, 2)
	assert.Equal(t, family, sessions.Sessions[0].PrimaryModelId)
	assert.Equal(t, []string{"high", "low"}, sessions.Sessions[0].PrimaryModelEfforts)
	assert.Empty(t, sessions.Sessions[1].PrimaryModelEfforts)
	assert.Equal(t, "gpt-5.1-codex-max", sessions.Sessions[1].PrimaryModelId)

	filter.ModelIds = []string{family}
	overview, err := engine.QueryOverview(ctx, &leapmuxv1.QueryUsageOverviewRequest{Filter: filter, IncludePriorPeriod: true, IncludeDedupDigests: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), overview.DistinctSessions)
	assert.Len(t, overview.SessionKeys, 1)
	assert.Equal(t, int64(500_000), overview.PriorPeriodTotalTokens)
	assert.Equal(t, int64(1_000_000), overview.PriorPeriodCostUsdMicros)
	assert.Len(t, overview.PriorPeriodDedupDigests, 1)
	require.Len(t, overview.DedupDigests, 2)
	for _, digest := range overview.DedupDigests {
		assert.Equal(t, family, digest.ModelId)
		assert.Equal(t, agy, digest.AgentProvider)
	}
	var cost, tokens, turns int64
	for _, bucket := range overview.Buckets {
		assert.Equal(t, family, bucket.ModelId)
		cost += bucket.CostUsdMicros
		tokens += bucket.TotalTokens
		turns += bucket.TurnCount
	}
	assert.Equal(t, int64(7_000_000), cost)
	assert.Equal(t, int64(2_000_000), tokens)
	assert.Equal(t, int64(2), turns)
	sessions, err = engine.QuerySessions(ctx, &leapmuxv1.QueryUsageSessionsRequest{Filter: filter})
	require.NoError(t, err)
	require.Len(t, sessions.Sessions, 1)
	assert.Equal(t, int64(2), sessions.Sessions[0].TurnCount)
	assert.Equal(t, int64(7_000_000), sessions.Sessions[0].CostUsdMicros)

	// An exact variant filter selects just that variant. A second family
	// in the same selection still contributes its own turns.
	filter.Providers = []leapmuxv1.AgentProvider{agy}
	filter.ModelIds = []string{family + "-low", "gemini-3.8-flash"}
	selected, err := engine.QueryOverview(ctx, &leapmuxv1.QueryUsageOverviewRequest{Filter: filter, IncludeDedupDigests: true})
	require.NoError(t, err)
	require.Len(t, selected.DedupDigests, 2)
	assert.Equal(t, "two", selected.DedupDigests[0].DedupKey)
	assert.Equal(t, "other", selected.DedupDigests[1].DedupKey)

	detail, err := engine.QuerySessionTurns(ctx, &leapmuxv1.QueryUsageSessionTurnsRequest{AgentProvider: agy, AgentSessionId: "session"})
	require.NoError(t, err)
	require.Len(t, detail.Turns, 4)
	for _, turn := range detail.Turns {
		assert.Equal(t, "wire-"+turn.DedupKey, turn.ServingModelId)
		if turn.DedupKey == "other" {
			assert.Equal(t, "gemini-3.8-flash", turn.ModelId)
			assert.Empty(t, turn.Effort)
			assert.Empty(t, turn.NativeModelId)
			continue
		}
		effort := map[string]string{"one": "high", "two": "low", "prior": "medium"}[turn.DedupKey]
		assert.Equal(t, family, turn.ModelId)
		assert.Equal(t, effort, turn.Effort)
		assert.Equal(t, family+"-"+effort, turn.NativeModelId)
	}
}
