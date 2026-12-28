package usage

import (
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTestUsageStore(t *testing.T, clock quartz.Clock) (*Store, *sql.DB) {
	t.Helper()
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), sqlDB))

	st, err := NewStore(StoreConfig{DB: sqlDB, Catalog: testCatalogSource(t), Registry: testRegistry(t), Clock: clock})
	require.NoError(t, err)
	return st, sqlDB
}

func TestStoreIdempotentIngestionAndForeignKeys(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	// Empty AccountIdentityKey commits cleanly (binds SQL NULL under PRAGMA foreign_keys=1).
	inserted, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		AgentID:       "agent-1",
		WorkspaceHint: "leapmux",
		Record: agent.UsageRecord{
			DedupKey:                 "msg-1:req-1",
			AgentSessionID:           "sess-1",
			ModelID:                  "claude-opus-4-6",
			WorkingDir:               "/work/leapmux",
			OccurredAt:               now,
			UncachedInputTokens:      -100, // clamped to 0
			CacheReadTokens:          2_000_000,
			CacheWriteTokens:         500_000,
			NonReasoningOutputTokens: 100_000,
			ReasoningTokens:          50_000,
		},
	})
	require.NoError(t, err)
	assert.True(t, inserted)

	// Duplicate (provider, dedup_key) from NATIVE_SCAN inserts 0 rows and does NOT increment rollups.
	insertedDup, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
		WorkspaceHint: "leapmux",
		Record: agent.UsageRecord{
			DedupKey:                 "msg-1:req-1",
			AgentSessionID:           "sess-1",
			ModelID:                  "claude-opus-4-6",
			WorkingDir:               "/work/leapmux",
			OccurredAt:               now,
			UncachedInputTokens:      999_999,
			CacheReadTokens:          2_000_000,
			NonReasoningOutputTokens: 100_000,
		},
	})
	require.NoError(t, err)
	assert.False(t, insertedDup)

	// Deferred AccountIdentityKey before UpsertAccount creates a stub account row cleanly.
	insertedAcct, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:                 "resp-1",
			AgentSessionID:           "codex-s1",
			AccountIdentityKey:       "codex:acct:abc",
			ModelID:                  "",
			ServingModelID:           "gpt-5.4-codex",
			OccurredAt:               now,
			UncachedInputTokens:      1_000_000,
			NonReasoningOutputTokens: 100_000,
		},
	})
	require.NoError(t, err)
	assert.True(t, insertedAcct)

	// Invalid provider fails loudly (never silently swallowed).
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider: leapmuxv1.AgentProvider(999),
		Record:   agent.UsageRecord{DedupKey: "bad"},
	})
	require.Error(t, err)

	// Verify rollups counted msg-1:req-1 only once and serving_model_id resolved pricing.
	resp, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Add(time.Hour).Format(time.RFC3339),
		},
	})
	require.NoError(t, err)
	require.Len(t, resp.Buckets, 2)
	assert.Equal(t, int64(2), resp.DistinctSessions)

	var claudeBucket, codexBucket *leapmuxv1.UsageHourlyBucket
	for _, b := range resp.Buckets {
		if b.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE {
			claudeBucket = b
		} else {
			codexBucket = b
		}
	}
	require.NotNil(t, claudeBucket)
	require.NotNil(t, codexBucket)
	assert.Equal(t, int64(1), claudeBucket.TurnCount)
	assert.Equal(t, int64(0), claudeBucket.Tokens.UncachedInputTokens)
	assert.Equal(t, int64(2_000_000), claudeBucket.Tokens.CacheReadTokens)

	// Codex had empty model_id + serving_model_id="gpt-5.4-codex":
	// 1M * $2.50 + 0.1M * $15.00 = $4.00 = 4_000_000 micros.
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, codexBucket.CostSource)
	assert.Equal(t, int64(4_000_000), codexBucket.CostUsdMicros)

	// QuerySessionTurns also resolves pricing through serving_model_id when model_id is empty.
	codexTurns, err := st.QuerySessionTurns(t.Context(), &leapmuxv1.QueryUsageSessionTurnsRequest{
		AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		AgentSessionId: "codex-s1",
	})
	require.NoError(t, err)
	require.Len(t, codexTurns.Turns, 1)
	assert.Empty(t, codexTurns.Turns[0].ModelId)
	assert.Equal(t, "gpt-5.4-codex", codexTurns.Turns[0].ServingModelId)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE, codexTurns.Turns[0].CostSource)
	assert.Equal(t, int64(4_000_000), codexTurns.Turns[0].CostUsdMicros)
}

func TestStoreQueryTimeOverridesPreserveAuthoritativeCosts(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	// Insert an UNPRICED custom model event and a PROVIDER_REPORTED event.
	_, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:            "u-1",
			AgentSessionID:      "s-u",
			ModelID:             "custom-private-model",
			OccurredAt:          now,
			UncachedInputTokens: 1_000_000,
		},
	})
	require.NoError(t, err)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:            "p-1",
			AgentSessionID:      "s-p",
			ModelID:             "custom-private-model",
			OccurredAt:          now,
			UncachedInputTokens: 1_000_000,
			CostUSDMicros:       7_777_000,
			CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
		},
	})
	require.NoError(t, err)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:            "se-1",
			AgentSessionID:      "s-se",
			ModelID:             "custom-private-model",
			OccurredAt:          now,
			UncachedInputTokens: 1_000_000,
			CostUSDMicros:       3_333_000,
			CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE,
		},
	})
	require.NoError(t, err)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:            "cr-1",
			AgentSessionID:      "s-cr",
			ModelID:             "custom-private-model",
			OccurredAt:          now,
			UncachedInputTokens: 1_000_000,
			CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY,
			CreditsAmountMicros: 2_500_000,
			CreditsUnit:         "qoder_credits",
		},
	})
	require.NoError(t, err)

	filter := &leapmuxv1.UsageFilter{
		StartRfc3339: now.Add(-time.Hour).Format(time.RFC3339),
		EndRfc3339:   now.Add(time.Hour).Format(time.RFC3339),
	}

	// Before override: Claude row is UNPRICED ($0, 0 priced_tokens); authoritative rows keep their source/cost.
	before, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{Filter: filter})
	require.NoError(t, err)
	require.Len(t, before.Buckets, 4)
	for _, b := range before.Buckets {
		switch b.AgentProvider {
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, b.CostSource)
			assert.Zero(t, b.CostUsdMicros)
			assert.Zero(t, b.PricedTokens)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_PI:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, b.CostSource)
			assert.Equal(t, int64(7_777_000), b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, b.CostSource)
			assert.Equal(t, int64(3_333_000), b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, b.CostSource)
			assert.Zero(t, b.CostUsdMicros)
			assert.Equal(t, int64(2_500_000), b.CreditsAmountMicros)
		default:
			t.Fatalf("unexpected provider %v", b.AgentProvider)
		}
	}

	// Upsert override: applies immediately to UNPRICED row, leaves PROVIDER_REPORTED, SERVER_ESTIMATE, and CREDITS_ONLY untouched.
	_, err = st.SetPriceOverride(t.Context(), &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{
			ModelPattern:          "custom-private-model",
			InputUsdPerMtokMicros: 5_000_000,
		},
	})
	require.NoError(t, err)

	after, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{Filter: filter})
	require.NoError(t, err)
	require.Len(t, after.Buckets, 4)
	for _, b := range after.Buckets {
		switch b.AgentProvider {
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, b.CostSource)
			assert.Equal(t, int64(5_000_000), b.CostUsdMicros)
			assert.Equal(t, int64(1_000_000), b.PricedTokens)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_PI:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, b.CostSource)
			assert.Equal(t, int64(7_777_000), b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, b.CostSource)
			assert.Equal(t, int64(3_333_000), b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, b.CostSource)
			assert.Zero(t, b.CostUsdMicros)
			assert.Equal(t, int64(2_500_000), b.CreditsAmountMicros)
		default:
			t.Fatalf("unexpected provider %v", b.AgentProvider)
		}
	}

	// Delete override: Claude row reverts to UNPRICED, authoritative rows remain untouched.
	_, err = st.SetPriceOverride(t.Context(), &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "custom-private-model"},
		Delete:   true,
	})
	require.NoError(t, err)

	reverted, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{Filter: filter})
	require.NoError(t, err)
	require.Len(t, reverted.Buckets, 4)
	for _, b := range reverted.Buckets {
		switch b.AgentProvider {
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, b.CostSource)
			assert.Zero(t, b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_PI:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, b.CostSource)
			assert.Equal(t, int64(7_777_000), b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, b.CostSource)
			assert.Equal(t, int64(3_333_000), b.CostUsdMicros)
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER:
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, b.CostSource)
			assert.Zero(t, b.CostUsdMicros)
		default:
			t.Fatalf("unexpected provider %v", b.AgentProvider)
		}
	}
}

func TestStoreQuotaPlaceholderCleanupAndOverviewFilters(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, sqlDB := openTestUsageStore(t, clock)

	// 1. Passive quota with empty account_id, then resolved account_id deletes placeholder.
	u1 := 0.5
	require.NoError(t, st.UpsertQuotaSnapshots(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "", nil, []agent.UsageQuotaObservation{
		{BucketKey: "five_hour", Utilization: &u1, Status: leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, ObservedAt: now},
	}))
	snaps1, _, err := st.ListQuotas(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, snaps1, 1)
	assert.Empty(t, snaps1[0].AccountId)

	u2 := 0.87
	require.NoError(t, st.UpsertQuotaSnapshots(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "", &agent.UsageAccountInfo{
		IdentityKey:  "claude:org:1:acct:1",
		DisplayLabel: "Work",
		PlanTier:     "Max 20x",
	}, []agent.UsageQuotaObservation{
		{BucketKey: "five_hour", Utilization: &u2, Status: leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, ObservedAt: now.Add(time.Minute)},
	}))
	snaps2, accts2, err := st.ListQuotas(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, snaps2, 1, "placeholder account_id='' row must be deleted when resolved account arrives")
	require.Len(t, accts2, 1)
	assert.Equal(t, accts2[0].Id, snaps2[0].AccountId)
	assert.InDelta(t, 0.87, snaps2[0].GetUtilization(), 1e-9)

	// 2. Prior-period session key overlap + dedup digests + subagent runs.
	priorAt := now.Add(-48 * time.Hour)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
		WorkspaceHint: "repo-a",
		Record: agent.UsageRecord{
			DedupKey:            "prior-1",
			AgentSessionID:      "prior-sess",
			ModelID:             "claude-sonnet-4-6",
			OccurredAt:          priorAt,
			UncachedInputTokens: 500_000,
		},
	})
	require.NoError(t, err)

	// Current-period root + child subagent.
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		AgentID:       "live-agent-1",
		WorkspaceHint: "repo-a",
		Record: agent.UsageRecord{
			DedupKey:            "cur-root",
			AgentSessionID:      "cur-sess",
			ModelID:             "claude-sonnet-4-6",
			OccurredAt:          now.Add(-time.Hour),
			UncachedInputTokens: 1_000_000,
		},
	})
	require.NoError(t, err)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		AgentID:       "live-agent-1",
		WorkspaceHint: "repo-a",
		Record: agent.UsageRecord{
			DedupKey:            "cur-sub",
			AgentSessionID:      "sub-sess-1",
			ParentSessionID:     "cur-sess",
			SubagentRole:        "sql-audit",
			ModelID:             "claude-haiku-4-5",
			OccurredAt:          now.Add(-30 * time.Minute),
			UncachedInputTokens: 200_000,
		},
	})
	require.NoError(t, err)

	ov, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Scope:        leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_ALL_ACTIVITY,
		},
		IncludePriorPeriod:  true,
		IncludeDedupDigests: true,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), ov.DistinctSessions)
	assert.Equal(t, int64(1), ov.DistinctSubagentRuns)
	assert.Equal(t, int64(500_000), ov.PriorPeriodTotalTokens)
	assert.Contains(t, ov.SessionKeys, "1:prior-sess", "session_keys must include prior-period keys when include_prior_period is true")
	assert.Contains(t, ov.SessionKeys, "1:cur-sess")
	assert.Len(t, ov.DedupDigests, 2)
	assert.Len(t, ov.PriorPeriodDedupDigests, 1)

	// LEAPMUX_ONLY scope omits session_keys and filters out NATIVE_SCAN.
	ovLiveOnly, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-72 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Scope:        leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY,
		},
	})
	require.NoError(t, err)
	assert.Empty(t, ovLiveOnly.SessionKeys)
	assert.Equal(t, int64(1), ovLiveOnly.DistinctSessions)

	// 3. QueryOverview dimension filters (providers, model_ids, account_ids, workspace_hints).
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		WorkspaceHint: "repo-b",
		Record: agent.UsageRecord{
			DedupKey:            "codex-other",
			AgentSessionID:      "codex-sess-b",
			AccountIdentityKey:  "codex:acct:personal",
			ModelID:             "gpt-5.4-codex",
			OccurredAt:          now.Add(-20 * time.Minute),
			UncachedInputTokens: 300_000,
		},
	})
	require.NoError(t, err)

	allOv, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
		},
	})
	require.NoError(t, err)
	var codexAcctID string
	for _, a := range allOv.Accounts {
		if a.IdentityKey == "codex:acct:personal" {
			codexAcctID = a.Id
		}
	}
	require.NotEmpty(t, codexAcctID)

	byProvider, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Providers:    []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
		},
	})
	require.NoError(t, err)
	require.Len(t, byProvider.Buckets, 1)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, byProvider.Buckets[0].AgentProvider)

	byModel, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			ModelIds:     []string{"claude-haiku-4-5"},
		},
	})
	require.NoError(t, err)
	require.Len(t, byModel.Buckets, 1)
	assert.Equal(t, "claude-haiku-4-5", byModel.Buckets[0].ModelId)

	byAccount, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Accounts: []*leapmuxv1.UsageAccountFilter{
				{
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					IdentityKey:   "codex:acct:personal",
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, byAccount.Buckets, 1)
	assert.Equal(t, codexAcctID, byAccount.Buckets[0].AccountId)

	// Unknown canonical account returns 0 rows cleanly rather than dropping the filter.
	byUnknownAccount, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Accounts: []*leapmuxv1.UsageAccountFilter{
				{
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					IdentityKey:   "codex:acct:does-not-exist-on-worker",
				},
			},
		},
	})
	require.NoError(t, err)
	assert.Empty(t, byUnknownAccount.Buckets)

	byWorkspace, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339:   now.Add(-24 * time.Hour).Format(time.RFC3339),
			EndRfc3339:     now.Format(time.RFC3339),
			WorkspaceHints: []string{"repo-b"},
		},
	})
	require.NoError(t, err)
	require.Len(t, byWorkspace.Buckets, 1)
	assert.Equal(t, "repo-b", byWorkspace.Buckets[0].WorkspaceHint)

	// 4. QuerySessions pagination, live-tab join, search, and QuerySessionTurns subagent nesting.
	_, err = sqlDB.ExecContext(t.Context(),
		`INSERT INTO agents (id, title, agent_provider) VALUES ('live-agent-1', 'Refactor DB Pool', 1)`)
	require.NoError(t, err)

	sessPage1, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-72 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Providers:    []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		},
		Limit: 1,
	})
	require.NoError(t, err)
	require.Len(t, sessPage1.Sessions, 1)
	assert.NotEmpty(t, sessPage1.NextCursor)
	assert.Equal(t, "cur-sess", sessPage1.Sessions[0].AgentSessionId)
	assert.True(t, sessPage1.Sessions[0].IsLiveTab)
	assert.Equal(t, "Refactor DB Pool", sessPage1.Sessions[0].Title)
	assert.Equal(t, int64(1), sessPage1.Sessions[0].SubagentCount)

	sessPage2, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-72 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Providers:    []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		},
		Limit:  1,
		Cursor: sessPage1.NextCursor,
	})
	require.NoError(t, err)
	require.Len(t, sessPage2.Sessions, 1)
	assert.Equal(t, "prior-sess", sessPage2.Sessions[0].AgentSessionId)
	assert.Empty(t, sessPage2.NextCursor)

	// SearchQuery matches live tab title and excludes non-matching queries.
	sessMatch, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-72 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
		},
		SearchQuery: "DB Pool",
	})
	require.NoError(t, err)
	require.Len(t, sessMatch.Sessions, 1)
	assert.Equal(t, "cur-sess", sessMatch.Sessions[0].AgentSessionId)

	sessMiss, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-72 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
		},
		SearchQuery: "nonexistent-session-needle",
	})
	require.NoError(t, err)
	assert.Empty(t, sessMiss.Sessions)

	turnsResp, err := st.QuerySessionTurns(t.Context(), &leapmuxv1.QueryUsageSessionTurnsRequest{
		AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		AgentSessionId: "cur-sess",
	})
	require.NoError(t, err)
	require.Len(t, turnsResp.Turns, 2)
	assert.Equal(t, "cur-root", turnsResp.Turns[0].DedupKey)
	assert.Equal(t, "cur-sub", turnsResp.Turns[1].DedupKey)
	assert.Equal(t, "cur-sess", turnsResp.Turns[1].ParentSessionId)
	assert.Equal(t, "sql-audit", turnsResp.Turns[1].SubagentRole)

	// 4. Retention isolation from ClearDisplayName (worker_settings) and PruneExpired.
	zero := int32(0)
	_, err = st.UpdateConfig(t.Context(), &leapmuxv1.UpdateUsageConfigRequest{RetentionDays: &zero}, nil)
	require.NoError(t, err)
	q := db.New(sqlDB)
	require.NoError(t, q.ClearWorkerDisplayName(t.Context()))
	retDays, err := st.GetRetentionDays(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int32(0), retDays, "ClearDisplayName must not wipe usage_settings.retention_days")

	// Unlimited retention prunes nothing.
	evDel, rDel, err := st.PruneExpired(t.Context())
	require.NoError(t, err)
	assert.Zero(t, evDel)
	assert.Zero(t, rDel)

	// Setting retention to 1 day prunes the 48h-old event and its rollup immediately.
	priorBucketHour := priorAt.UTC().Truncate(time.Hour).Format(time.RFC3339)
	oneDay := int32(1)
	_, err = st.UpdateConfig(t.Context(), &leapmuxv1.UpdateUsageConfigRequest{RetentionDays: &oneDay}, nil)
	require.NoError(t, err)

	afterPrune, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-72 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
		},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), afterPrune.DistinctSessions) // cur-sess + codex-sess-b; prior-sess pruned
	require.NotEmpty(t, afterPrune.Buckets)
	for _, b := range afterPrune.Buckets {
		assert.NotEqual(t, priorBucketHour, b.UtcHourBucket, "expired 48h-old rollup bucket must be pruned")
	}

	// Verify explicit PruneExpired deletes both expired events and expired rollups when clock advances.
	clock.Advance(48 * time.Hour)
	evDel2, rDel2, err := st.PruneExpired(t.Context())
	require.NoError(t, err)
	assert.Positive(t, evDel2)
	assert.Positive(t, rDel2)
}

func TestStoreConcurrentWrites(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	const workers = 8
	const perWorker = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)

	for w := range workers {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			for i := range perWorker {
				_, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
					Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
					Record: agent.UsageRecord{
						DedupKey:            fmt.Sprintf("w%d-e%d", workerIdx, i),
						AgentSessionID:      fmt.Sprintf("s%d", workerIdx),
						ModelID:             "gpt-5.4-codex",
						OccurredAt:          now,
						UncachedInputTokens: 1000,
					},
				})
				if err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	ov, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Add(time.Hour).Format(time.RFC3339),
		},
	})
	require.NoError(t, err)
	require.Len(t, ov.Buckets, 1)
	assert.Equal(t, int64(workers*perWorker), ov.Buckets[0].TurnCount)
	assert.Equal(t, int64(workers*perWorker*1000), ov.Buckets[0].TotalTokens)
}

func TestStoreRegressionDisjointPriorNormalizedOverridesAndDigestsOnly(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	// SCAN-1: Event at exact currentStart boundary hour (12:00Z) must count ONLY in current,
	// never in prior-period rollups.
	boundary := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	priorEvt := time.Date(2026, 12, 21, 11, 30, 0, 0, time.UTC)
	_, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:            "cur-boundary",
			AgentSessionID:      "sess-cur",
			ModelID:             "claude-opus-4-6",
			OccurredAt:          boundary,
			UncachedInputTokens: 1000,
		},
	})
	require.NoError(t, err)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Record: agent.UsageRecord{
			DedupKey:            "prior-evt",
			AgentSessionID:      "sess-prior",
			ModelID:             "claude-opus-4-6",
			OccurredAt:          priorEvt,
			UncachedInputTokens: 500,
		},
	})
	require.NoError(t, err)

	ov, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: boundary.Format(time.RFC3339Nano),
			EndRfc3339:   now.Format(time.RFC3339Nano),
		},
		IncludePriorPeriod:  true,
		IncludeDedupDigests: true,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(500), ov.PriorPeriodTotalTokens, "boundary hour event must not double-count into prior period")
	require.Len(t, ov.PriorPeriodDedupDigests, 1)
	assert.Equal(t, leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE, ov.PriorPeriodDedupDigests[0].SourceOrigin)

	// EFFICIENCY-5: DigestsOnly skips rollup buckets while returning dedup digests.
	digestsOnly, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: boundary.Format(time.RFC3339Nano),
			EndRfc3339:   now.Format(time.RFC3339Nano),
		},
		IncludePriorPeriod:  true,
		IncludeDedupDigests: true,
		DigestsOnly:         true,
	})
	require.NoError(t, err)
	assert.Empty(t, digestsOnly.Buckets)
	require.Len(t, digestsOnly.DedupDigests, 1)
	require.Len(t, digestsOnly.PriorPeriodDedupDigests, 1)

	// SCAN-2: SetPriceOverride normalizes model_pattern on both upsert and delete.
	_, err = st.SetPriceOverride(t.Context(), &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{
			ModelPattern:          "  My-Custom-Model  ",
			InputUsdPerMtokMicros: 2_000_000,
		},
	})
	require.NoError(t, err)
	list, err := st.ListPriceOverrides(t.Context())
	require.NoError(t, err)
	require.Len(t, list.Overrides, 1)
	assert.Equal(t, "my-custom-model", list.Overrides[0].ModelPattern)

	_, err = st.SetPriceOverride(t.Context(), &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "MY-CUSTOM-MODEL"},
		Delete:   true,
	})
	require.NoError(t, err)
	listAfterDel, err := st.ListPriceOverrides(t.Context())
	require.NoError(t, err)
	assert.Empty(t, listAfterDel.Overrides)

	// SCAN-4: mergeCostSource must be commutative across all source pairs.
	sources := []leapmuxv1.UsageCostSource{
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNSPECIFIED,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE,
		leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
	}
	for _, a := range sources {
		for _, b := range sources {
			assert.Equal(t, mergeCostSource(a, b), mergeCostSource(b, a), "mergeCostSource must be commutative for (%v, %v)", a, b)
		}
	}
}

func TestStoreSubagentRollupFilteredSubagentCountAndWorkspaceFilters(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	// Root turn on claude-opus-4-6 (100k tokens, $0.50), LEAPMUX_LIVE, workspace hint "repo-main".
	_, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		AgentID:       "root-agent",
		WorkspaceHint: "repo-main",
		Record: agent.UsageRecord{
			DedupKey:            "root-1",
			AgentSessionID:      "sess-parent",
			ModelID:             "claude-opus-4-6",
			OccurredAt:          now.Add(-30 * time.Minute),
			UncachedInputTokens: 100_000,
			CostUSDMicros:       500_000,
			CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
		},
	})
	require.NoError(t, err)

	// Child subagent 1 on claude-haiku-4-5 (400k tokens, $0.40), LEAPMUX_LIVE.
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		WorkspaceHint: "repo-main",
		Record: agent.UsageRecord{
			DedupKey:            "child-live-1",
			AgentSessionID:      "sess-child-live",
			ParentSessionID:     "sess-parent",
			ModelID:             "claude-haiku-4-5",
			OccurredAt:          now.Add(-20 * time.Minute),
			UncachedInputTokens: 400_000,
			CostUSDMicros:       400_000,
			CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
		},
	})
	require.NoError(t, err)

	// Child subagent 2 from NATIVE_SCAN (200k tokens, $0.20) to verify LEAPMUX_ONLY filtering on subagent_count.
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
		WorkspaceHint: "repo-main",
		Record: agent.UsageRecord{
			DedupKey:            "child-scan-2",
			AgentSessionID:      "sess-child-scan",
			ParentSessionID:     "sess-parent",
			ModelID:             "claude-haiku-4-5",
			OccurredAt:          now.Add(-15 * time.Minute),
			UncachedInputTokens: 200_000,
			CostUSDMicros:       200_000,
			CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
		},
	})
	require.NoError(t, err)

	// Working-dir-only event (workspace_hint == "") and truly unassigned event (both empty).
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
		Record: agent.UsageRecord{
			DedupKey:            "workdir-only",
			AgentSessionID:      "sess-workdir",
			WorkingDir:          "/srv/custom-app",
			ModelID:             "gpt-5.4-codex",
			OccurredAt:          now.Add(-10 * time.Minute),
			UncachedInputTokens: 50_000,
		},
	})
	require.NoError(t, err)
	_, err = st.RecordUsageEvent(t.Context(), RecordEventInput{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
		Record: agent.UsageRecord{
			DedupKey:            "unassigned-1",
			AgentSessionID:      "sess-unassigned",
			ModelID:             "gpt-5.4-codex",
			OccurredAt:          now.Add(-5 * time.Minute),
			UncachedInputTokens: 25_000,
		},
	})
	require.NoError(t, err)

	// ALTITUDE-5: QuerySessions rolls up child tokens & cost into parent session while keeping TurnCount root-only.
	allSess, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-2 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Providers:    []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		},
	})
	require.NoError(t, err)
	require.Len(t, allSess.Sessions, 1)
	assert.Equal(t, "sess-parent", allSess.Sessions[0].AgentSessionId)
	assert.Equal(t, int64(1), allSess.Sessions[0].TurnCount)
	assert.Equal(t, int64(2), allSess.Sessions[0].SubagentCount)
	assert.Equal(t, int64(700_000), allSess.Sessions[0].Tokens.UncachedInputTokens)
	assert.Equal(t, int64(1_100_000), allSess.Sessions[0].CostUsdMicros)

	// ALTITUDE-5: LEAPMUX_ONLY excludes NATIVE_SCAN child from both totals and subagent_count.
	liveSess, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-2 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			Providers:    []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
			Scope:        leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY,
		},
	})
	require.NoError(t, err)
	require.Len(t, liveSess.Sessions, 1)
	assert.Equal(t, int64(1), liveSess.Sessions[0].SubagentCount)
	assert.Equal(t, int64(500_000), liveSess.Sessions[0].Tokens.UncachedInputTokens)
	assert.Equal(t, int64(900_000), liveSess.Sessions[0].CostUsdMicros)

	// ALTITUDE-5: Filtering by child-only model surfaces the parent session with child metrics.
	childModelSess, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-2 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
			ModelIds:     []string{"claude-haiku-4-5"},
		},
	})
	require.NoError(t, err)
	require.Len(t, childModelSess.Sessions, 1)
	assert.Equal(t, "sess-parent", childModelSess.Sessions[0].AgentSessionId)
	assert.Equal(t, int64(0), childModelSess.Sessions[0].TurnCount)
	assert.Equal(t, int64(2), childModelSess.Sessions[0].SubagentCount)
	assert.Equal(t, int64(600_000), childModelSess.Sessions[0].Tokens.UncachedInputTokens)

	// ALTITUDE-3: Workspace filter matches working_dir fallback, and include_unassigned_workspace matches truly unassigned rows only.
	byWorkDir, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339:   now.Add(-2 * time.Hour).Format(time.RFC3339),
			EndRfc3339:     now.Format(time.RFC3339),
			WorkspaceHints: []string{"/srv/custom-app"},
		},
	})
	require.NoError(t, err)
	require.Len(t, byWorkDir.Buckets, 1)
	assert.Equal(t, "/srv/custom-app", byWorkDir.Buckets[0].WorkingDir)

	byUnassigned, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339:               now.Add(-2 * time.Hour).Format(time.RFC3339),
			EndRfc3339:                 now.Format(time.RFC3339),
			IncludeUnassignedWorkspace: true,
		},
	})
	require.NoError(t, err)
	require.Len(t, byUnassigned.Buckets, 1)
	assert.Equal(t, int64(25_000), byUnassigned.Buckets[0].TotalTokens)
}

func TestStoreOverageTokensAndUnlimitedQuota(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	// Insert a non-overage turn, then promote it to overage via UpdateIfHigher with higher tokens.
	changed, err := st.RecordUsageEventBatch(t.Context(), []RecordEventInput{
		{
			Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
			Record: agent.UsageRecord{
				DedupKey:                 "ov-promote-1",
				AgentSessionID:           "sess-ov-1",
				ModelID:                  "gpt-5.4-codex",
				OccurredAt:               now.Add(-20 * time.Minute),
				UncachedInputTokens:      1_000,
				NonReasoningOutputTokens: 200,
				IsOverage:                false,
				UpdateIfHigher:           true,
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, changed)

	changed, err = st.RecordUsageEventBatch(t.Context(), []RecordEventInput{
		{
			Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
			Record: agent.UsageRecord{
				DedupKey:                 "ov-promote-1",
				AgentSessionID:           "sess-ov-1",
				ModelID:                  "gpt-5.4-codex",
				OccurredAt:               now.Add(-20 * time.Minute),
				UncachedInputTokens:      1_000,
				NonReasoningOutputTokens: 500,
				IsOverage:                true,
				UpdateIfHigher:           true,
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, changed)

	// Insert a second already-overage turn and update monotonically (only delta adds to rollup overage).
	_, err = st.RecordUsageEventBatch(t.Context(), []RecordEventInput{
		{
			Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
			Record: agent.UsageRecord{
				DedupKey:                 "ov-direct-2",
				AgentSessionID:           "sess-ov-1",
				ModelID:                  "gpt-5.4-codex",
				OccurredAt:               now.Add(-15 * time.Minute),
				UncachedInputTokens:      2_000,
				NonReasoningOutputTokens: 500,
				IsOverage:                true,
				UpdateIfHigher:           true,
			},
		},
	})
	require.NoError(t, err)

	_, err = st.RecordUsageEventBatch(t.Context(), []RecordEventInput{
		{
			Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
			Record: agent.UsageRecord{
				DedupKey:                 "ov-direct-2",
				AgentSessionID:           "sess-ov-1",
				ModelID:                  "gpt-5.4-codex",
				OccurredAt:               now.Add(-15 * time.Minute),
				UncachedInputTokens:      2_000,
				NonReasoningOutputTokens: 800,
				IsOverage:                true,
				UpdateIfHigher:           true,
			},
		},
	})
	require.NoError(t, err)

	// Insert a regular non-overage turn in the same session.
	_, err = st.RecordUsageEventBatch(t.Context(), []RecordEventInput{
		{
			Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
			Record: agent.UsageRecord{
				DedupKey:                 "ov-regular-3",
				AgentSessionID:           "sess-ov-1",
				ModelID:                  "gpt-5.4-codex",
				OccurredAt:               now.Add(-10 * time.Minute),
				UncachedInputTokens:      700,
				NonReasoningOutputTokens: 300,
				IsOverage:                false,
			},
		},
	})
	require.NoError(t, err)

	// Expected totals: turn1 = 1500 (overage), turn2 = 2800 (overage), turn3 = 1000 (regular) => 5300 total, 4300 overage.
	ovResp, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-1 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
		},
		IncludeDedupDigests: true,
	})
	require.NoError(t, err)
	require.Len(t, ovResp.Buckets, 1)
	assert.Equal(t, int64(5_300), ovResp.Buckets[0].TotalTokens)
	assert.Equal(t, int64(4_300), ovResp.Buckets[0].OverageTokens)
	require.Len(t, ovResp.DedupDigests, 3)

	digestOverageByKey := map[string]bool{}
	for _, d := range ovResp.DedupDigests {
		digestOverageByKey[d.DedupKey] = d.IsOverage
	}
	assert.True(t, digestOverageByKey["ov-promote-1"])
	assert.True(t, digestOverageByKey["ov-direct-2"])
	assert.False(t, digestOverageByKey["ov-regular-3"])

	sessResp, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.Add(-1 * time.Hour).Format(time.RFC3339),
			EndRfc3339:   now.Format(time.RFC3339),
		},
	})
	require.NoError(t, err)
	require.Len(t, sessResp.Sessions, 1)
	assert.Equal(t, int64(4_300), sessResp.Sessions[0].OverageTokens)

	turnsResp, err := st.QuerySessionTurns(t.Context(), &leapmuxv1.QueryUsageSessionTurnsRequest{
		AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		AgentSessionId: "sess-ov-1",
	})
	require.NoError(t, err)
	require.Len(t, turnsResp.Turns, 3)
	assert.True(t, turnsResp.Turns[0].IsOverage)
	assert.True(t, turnsResp.Turns[1].IsOverage)
	assert.False(t, turnsResp.Turns[2].IsOverage)

	// Persist and read back IsUnlimited + IsUsingOverage on UsageQuotaSnapshot.
	require.NoError(t, st.UpsertQuotaSnapshots(
		t.Context(),
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		"codex:acct:unlimited",
		&agent.UsageAccountInfo{IdentityKey: "codex:acct:unlimited", DisplayLabel: "Unlimited"},
		[]agent.UsageQuotaObservation{
			{
				BucketKey:        "primary:credits",
				PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
				Label:            "Codex Credits",
				AmountCurrency:   "USD",
				Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
				IsUsingOverage:   true,
				IsUnlimited:      true,
				SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
				ObservedAt:       now,
			},
		},
	))
	snaps, _, err := st.ListQuotas(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX})
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	assert.True(t, snaps[0].IsUnlimited)
	assert.True(t, snaps[0].IsUsingOverage)
}

// A price can change while a session runs, so each query must use the price of the day of each turn.
func TestStorePricesEachTurnByItsDay(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	clock.Set(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC))
	st, _ := openTestUsageStore(t, clock)
	record := func(key, model string, at time.Time, input int64) {
		inserted, err := st.RecordUsageEvent(t.Context(), RecordEventInput{
			Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
			AgentID:      "agent-1",
			Record: agent.UsageRecord{
				DedupKey: key, AgentSessionID: "session-1", ModelID: model, OccurredAt: at, UncachedInputTokens: input,
			},
		})
		require.NoError(t, err)
		require.True(t, inserted)
	}
	// The last hour of the old price, in a time zone where the new year started already.
	record("old", "gemini-3.8-flash", time.Date(2027, 1, 1, 8, 30, 0, 0, time.FixedZone("KST", 9*3600)), 1_000_000)
	record("new", "gemini-3.8-flash", time.Date(2027, 1, 1, 0, 30, 0, 0, time.UTC), 1_000_000)
	// This model has the largest single day, and gemini-3.8-flash has the most tokens of the session.
	record("other", "claude-haiku-4-5", time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC), 1_500_000)

	filter := &leapmuxv1.UsageFilter{StartRfc3339: "2026-12-30T00:00:00Z", EndRfc3339: "2027-01-02T00:00:00Z"}
	overview, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{Filter: filter, IncludeDedupDigests: true})
	require.NoError(t, err)
	costs := map[string]int64{}
	for _, bucket := range overview.Buckets {
		costs[bucket.UtcHourBucket] = bucket.CostUsdMicros
	}
	assert.Equal(t, map[string]int64{"2026-12-31T23:00:00Z": 750_000, "2027-01-01T00:00:00Z": 1_500_000, "2027-01-01T01:00:00Z": 1_500_000}, costs)
	digests := map[string]int64{}
	for _, digest := range overview.DedupDigests {
		digests[digest.DedupKey] = digest.CostUsdMicros
	}
	assert.Equal(t, map[string]int64{"old": 750_000, "new": 1_500_000, "other": 1_500_000}, digests)

	sessions, err := st.QuerySessions(t.Context(), &leapmuxv1.QueryUsageSessionsRequest{Filter: filter})
	require.NoError(t, err)
	require.Len(t, sessions.Sessions, 1)
	assert.Equal(t, int64(3_750_000), sessions.Sessions[0].CostUsdMicros)
	assert.Equal(t, "gemini-3.8-flash", sessions.Sessions[0].PrimaryModelId)

	turns, err := st.QuerySessionTurns(t.Context(), &leapmuxv1.QueryUsageSessionTurnsRequest{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, AgentSessionId: "session-1",
	})
	require.NoError(t, err)
	require.Len(t, turns.Turns, 3)
	assert.Equal(t, int64(750_000), turns.Turns[0].CostUsdMicros)
	assert.Equal(t, int64(1_500_000), turns.Turns[1].CostUsdMicros)
}

func TestStoreRescanResolvesServingTokenWithoutDuplicatingUsage(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	st, _ := openTestUsageStore(t, clock)
	ctx := t.Context()
	now := clock.Now()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI
	input := RecordEventInput{
		Provider: provider, SourceOrigin: leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
		Record: agent.UsageRecord{
			DedupKey: "first", AgentSessionID: "session", OccurredAt: now,
			ModelID: "opaque", ServingModelID: "opaque", UncachedInputTokens: 120,
		},
	}
	other := input
	other.Record.DedupKey = "second"
	other.Record.UncachedInputTokens = 30
	known := input
	known.Record.DedupKey = "third"
	known.Record.ModelID = "model-high"
	count, err := st.RecordUsageEventBatch(ctx, []RecordEventInput{input, other, known})
	require.NoError(t, err)
	require.Equal(t, 3, count)

	input.Record.ResolveServingToken = true
	other.Record.ResolveServingToken = true
	known.Record.ResolveServingToken = true
	input.Record.ModelID = "model-high"
	input.Record.UncachedInputTokens = 999
	other.Record.ModelID = ""
	known.Record.ModelID = "different"
	for range 2 {
		_, err = st.RecordUsageEventBatch(ctx, []RecordEventInput{input, other, known})
		require.NoError(t, err)
	}
	resp, err := st.QueryOverview(ctx, &leapmuxv1.QueryUsageOverviewRequest{Filter: &leapmuxv1.UsageFilter{
		StartRfc3339: now.Add(-time.Hour).Format(time.RFC3339), EndRfc3339: now.Add(time.Hour).Format(time.RFC3339),
	}})
	require.NoError(t, err)
	require.Len(t, resp.Buckets, 2)
	for _, b := range resp.Buckets {
		if b.ModelId == "model" {
			assert.Equal(t, int64(2), b.TurnCount)
			assert.Equal(t, int64(240), b.TotalTokens)
		} else {
			assert.Empty(t, b.ModelId)
			assert.Equal(t, int64(30), b.TotalTokens)
		}
	}
	turns, err := st.QuerySessionTurns(ctx, &leapmuxv1.QueryUsageSessionTurnsRequest{AgentProvider: provider, AgentSessionId: "session"})
	require.NoError(t, err)
	require.Len(t, turns.Turns, 3)
	for _, turn := range turns.Turns {
		assert.Equal(t, "opaque", turn.ServingModelId)
		if turn.DedupKey == "second" {
			assert.Empty(t, turn.ModelId)
			assert.Empty(t, turn.NativeModelId)
			assert.Empty(t, turn.Effort)
		} else {
			assert.Equal(t, "model", turn.ModelId)
			assert.Equal(t, "model-high", turn.NativeModelId)
			assert.Equal(t, "high", turn.Effort)
		}
	}
}
