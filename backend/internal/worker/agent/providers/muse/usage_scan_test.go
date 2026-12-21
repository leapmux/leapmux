package muse

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestMuseBug4OptionalTokenFieldsCostAndSingleWindowQuota(t *testing.T) {
	t.Parallel()

	t.Run("tokenUsage with partial optional fields and cumulative cost", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		feed(t, a, contracts.MuseMethodTokenUsage, map[string]any{
			"sessionId": "session",
			"turnId":    "turn-1",
			"usage": map[string]any{
				"inputTokens":     120,
				"outputTokens":    45,
				"reasoningTokens": 15,
			},
			"cumulative": map[string]any{
				"cost": map[string]any{
					"usd": 0.042,
				},
			},
		})

		costVal, hasCost := sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
		require.True(t, hasCost, "handleTokenUsage must broadcast total_cost_usd from cumulative.cost.usd")
		assert.InDelta(t, 0.042, costVal, 1e-9)

		usageVal, hasUsage := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
		require.True(t, hasUsage, "handleTokenUsage must accept frames with omitted optional counters")
		usageMap := usageVal.(map[string]any)
		assert.EqualValues(t, 120, usageMap[contracts.ContextUsageFieldInputTokens])
		assert.EqualValues(t, 45, usageMap[contracts.ContextUsageFieldOutputTokens])

		records := sink.UsageRecords()
		require.Len(t, records, 1)
		assert.Equal(t, "session:turn-1", records[0].DedupKey)
		assert.Equal(t, "native", records[0].ModelID)
		assert.EqualValues(t, 120, records[0].UncachedInputTokens)
		assert.EqualValues(t, 30, records[0].NonReasoningOutputTokens)
		assert.EqualValues(t, 15, records[0].ReasoningTokens)
		assert.EqualValues(t, 42_000, records[0].CostUSDMicros)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, records[0].CostSource)

		// Second turn with higher cumulative cost emits per-turn delta (never double-counting cumulative cost).
		feed(t, a, contracts.MuseMethodTokenUsage, map[string]any{
			"sessionId": "session",
			"turnId":    "turn-2",
			"usage": map[string]any{
				"inputTokens":      200,
				"outputTokens":     60,
				"cacheReadTokens":  50,
				"cacheWriteTokens": 25,
				"reasoningTokens":  10,
			},
			"cumulative": map[string]any{
				"cost": map[string]any{
					"usd": 0.100,
				},
			},
		})
		costVal, hasCost = sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
		require.True(t, hasCost)
		assert.InDelta(t, 0.100, costVal, 1e-9)

		records = sink.UsageRecords()
		require.Len(t, records, 2)
		assert.Equal(t, "session:turn-2", records[1].DedupKey)
		assert.EqualValues(t, 200, records[1].UncachedInputTokens)
		assert.EqualValues(t, 50, records[1].CacheReadTokens)
		assert.EqualValues(t, 25, records[1].CacheWriteTokens)
		assert.EqualValues(t, 50, records[1].NonReasoningOutputTokens)
		assert.EqualValues(t, 10, records[1].ReasoningTokens)
		assert.EqualValues(t, 58_000, records[1].CostUSDMicros)
	})

	t.Run("cost-only tokenUsage frame broadcasts total_cost_usd without clobbering context_usage", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		feed(t, a, contracts.MuseMethodContextUsage, map[string]any{"sessionId": "session", "usedTokens": 400, "windowTokens": 1000})
		feed(t, a, contracts.MuseMethodTokenUsage, map[string]any{
			"sessionId": "session",
			"turnId":    "turn-cost-only",
			"cumulative": map[string]any{
				"cost": map[string]any{"usd": 0.05},
			},
		})
		costVal, hasCost := sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
		require.True(t, hasCost)
		assert.InDelta(t, 0.05, costVal, 1e-9)
		assert.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyContextUsage), 1, "context_usage must not be overwritten by cost-only tokenUsage")
		records := sink.UsageRecords()
		require.Len(t, records, 1)
		assert.Equal(t, "session:turn-cost-only", records[0].DedupKey)
		assert.EqualValues(t, 50_000, records[0].CostUSDMicros)
	})

	t.Run("negative cumulative cost is rejected atomically", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		feed(t, a, contracts.MuseMethodTokenUsage, map[string]any{
			"sessionId":  "session",
			"turnId":     "turn-bad",
			"usage":      map[string]any{"inputTokens": 10, "outputTokens": 5},
			"cumulative": map[string]any{"cost": map[string]any{"usd": -0.01}},
		})
		assert.Zero(t, sink.SessionInfoCount())
		assert.Empty(t, sink.UsageRecords())
	})

	t.Run("usage/changed with single window and nil weekly", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		feed(t, a, contracts.MuseMethodUsageChanged, map[string]any{
			"observedAtMs": int64(1791593354940),
			"tier":         "pro",
			"window": map[string]any{
				"usedPercent":        42,
				"windowDurationMins": 300,
				"resetsAtMs":         int64(1791611340000),
			},
		})

		rateVal, hasRate := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
		require.True(t, hasRate, "handleUsage must accept single-window updates when weekly is absent")
		update := rateVal.(map[string]any)
		windows := update[contracts.RateLimitUpdateFieldValues].(map[string]any)
		require.Contains(t, windows, contracts.RateLimitTypeFiveHour)
		assert.NotContains(t, windows, contracts.RateLimitTypeSevenDay)

		quotas := sink.UsageQuotas()
		require.Len(t, quotas, 1)
		require.Len(t, quotas[0].Observations, 1)
		assert.Equal(t, contracts.RateLimitTypeFiveHour, quotas[0].Observations[0].BucketKey)
		assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, quotas[0].Observations[0].SourceProvenance)
		require.NotNil(t, quotas[0].Observations[0].Utilization)
		assert.InDelta(t, 0.42, *quotas[0].Observations[0].Utilization, 1e-9)
	})

	t.Run("usage/changed with single weekly window and nil 5h window", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		feed(t, a, contracts.MuseMethodUsageChanged, map[string]any{
			"observedAtMs": int64(1791593354940),
			"tier":         "pro",
			"weekly": map[string]any{
				"usedPercent": 85,
				"resetsAtMs":  int64(1791993600000),
			},
		})
		rateVal, hasRate := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
		require.True(t, hasRate, "handleUsage must accept weekly-only updates when window is absent")
		windows := rateVal.(map[string]any)[contracts.RateLimitUpdateFieldValues].(map[string]any)
		require.Contains(t, windows, contracts.RateLimitTypeSevenDay)
		assert.NotContains(t, windows, contracts.RateLimitTypeFiveHour)

		quotas := sink.UsageQuotas()
		require.Len(t, quotas, 1)
		require.Len(t, quotas[0].Observations, 1)
		assert.Equal(t, contracts.RateLimitTypeSevenDay, quotas[0].Observations[0].BucketKey)
		assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, quotas[0].Observations[0].Status)
	})
}

func TestMuseAccountChangedNotificationRecordsRedactedAccount(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)

	// Global account/changed without sessionId.
	feed(t, a, methodAccountChanged, map[string]any{
		"accountId":   "acct-42",
		"email":       "trustin@company.com",
		"displayName": "trustin@company.com",
		"planTier":    "max",
		"authMode":    "oauth",
		"orgName":     "LeapMux",
	})
	accounts := sink.UsageAccounts()
	require.Len(t, accounts, 1)
	assert.Equal(t, "muse:acct-42", accounts[0].IdentityKey)
	assert.Equal(t, "t***@company.com", accounts[0].EmailRedacted)
	assert.Equal(t, "t***@company.com", accounts[0].DisplayLabel, "email-shaped displayName must be redacted")
	assert.Equal(t, "max", accounts[0].PlanTier)
	assert.Equal(t, "oauth", accounts[0].AuthMode)
	assert.Equal(t, "LeapMux", accounts[0].OrgName)
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())

	// Subsequent usage/changed and tokenUsage tag records with the resolved account identity.
	feed(t, a, contracts.MuseMethodUsageChanged, map[string]any{
		"observedAtMs": int64(1791593354940),
		"window":       map[string]any{"usedPercent": 20, "windowDurationMins": 300, "resetsAtMs": int64(1791611340000)},
	})
	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	assert.Equal(t, "muse:acct-42", quotas[0].AccountIdentityKey)

	// Session-scoped account/changed with nested account object.
	feed(t, a, methodAccountChanged, map[string]any{
		"sessionId": "session",
		"account": map[string]any{
			"email":       "second@example.org",
			"displayName": "Second User",
			"plan":        "pro",
		},
	})
	accounts = sink.UsageAccounts()
	require.Len(t, accounts, 2)
	assert.Equal(t, "muse:"+providerkit.HashEmailForIdentity("second@example.org"), accounts[1].IdentityKey)
	assert.Equal(t, "s***@example.org", accounts[1].EmailRedacted)
	assert.Equal(t, "Second User", accounts[1].DisplayLabel)
}

func TestMuseLiveQuotaRefresherCallsUsageAndAccountRPCs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		refreshRefused bool
	}{
		{name: "usage/refresh succeeds", refreshRefused: false},
		{name: "falls back to usage/read when usage/refresh fails", refreshRefused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := testAgent(t)
			var called []string
			a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
				called = append(called, method)
				switch method {
				case methodAccountRead:
					return agenttest.RPCReply{
						Result: json.RawMessage(`{"accountId":"acct-live","email":"dev@muse.example","planTier":"team"}`),
					}
				case methodUsageRefresh:
					if tc.refreshRefused {
						return agenttest.RPCReply{
							Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`),
						}
					}
					return agenttest.RPCReply{
						Result: json.RawMessage(`{"observedAtMs":1791593354940,"tier":"team","window":{"usedPercent":33,"windowDurationMins":300,"resetsAtMs":1791611340000}}`),
					}
				case methodUsageRead:
					return agenttest.RPCReply{
						Result: json.RawMessage(`{"observedAtMs":1791593354940,"tier":"team","weekly":{"usedPercent":71,"resetsAtMs":1791993600000}}`),
					}
				default:
					return agenttest.RPCReply{
						Error: json.RawMessage(`{"code":-32601,"message":"unexpected method"}`),
					}
				}
			}})

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			res, err := a.RefreshUsageQuota(ctx)
			require.NoError(t, err)

			require.NotNil(t, res.Account)
			assert.Equal(t, "muse:acct-live", res.Account.IdentityKey)
			assert.Equal(t, "d***@muse.example", res.Account.EmailRedacted)
			require.Len(t, res.Snapshots, 1)
			assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, res.Snapshots[0].SourceProvenance)
			if tc.refreshRefused {
				assert.Equal(t, []string{methodAccountRead, methodUsageRefresh, methodUsageRead}, called)
				assert.Equal(t, contracts.RateLimitTypeSevenDay, res.Snapshots[0].BucketKey)
				assert.InDelta(t, 0.71, *res.Snapshots[0].Utilization, 1e-9)
			} else {
				assert.Equal(t, []string{methodAccountRead, methodUsageRefresh}, called)
				assert.Equal(t, contracts.RateLimitTypeFiveHour, res.Snapshots[0].BucketKey)
				assert.InDelta(t, 0.33, *res.Snapshots[0].Utilization, 1e-9)
			}
		})
	}
}

func TestMusePollUsageQuotaCLIFallback(t *testing.T) {
	t.Parallel()

	t.Run("missing muse binary returns empty result without error", func(t *testing.T) {
		t.Parallel()
		missing := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{}, launch.Missing
		})
		res, err := (museProvider{locator: &missing}).PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			HomeDir: t.TempDir(),
		})
		require.NoError(t, err)
		assert.Nil(t, res.Account)
		assert.Empty(t, res.Snapshots)
	})

	if runtime.GOOS == "windows" {
		return
	}

	t.Run("parses muse usage --json output", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		script := filepath.Join(dir, "muse-fake")
		testutil.WriteExecutable(t, script, `#!/bin/sh
if [ "$1" = "usage" ] && [ "$2" = "--json" ]; then
  printf '{"account":{"accountId":"cli-acct","email":"cli@muse.io","planTier":"pro"},"usage":{"observedAtMs":1791593354940,"tier":"pro","window":{"usedPercent":55,"windowDurationMins":300,"resetsAtMs":1791611340000},"weekly":{"usedPercent":20,"resetsAtMs":1791993600000}}}\n'
  exit 0
fi
exit 1
`)
		locator := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{Program: script}, launch.Found
		})
		res, err := (museProvider{locator: &locator}).PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			HomeDir: dir,
		})
		require.NoError(t, err)
		require.NotNil(t, res.Account)
		assert.Equal(t, "muse:cli-acct", res.Account.IdentityKey)
		assert.Equal(t, "c***@muse.io", res.Account.EmailRedacted)
		assert.Equal(t, "pro", res.Account.PlanTier)
		require.Len(t, res.Snapshots, 2)
		assert.Equal(t, contracts.RateLimitTypeFiveHour, res.Snapshots[0].BucketKey)
		assert.InDelta(t, 0.55, *res.Snapshots[0].Utilization, 1e-9)
		assert.Equal(t, contracts.RateLimitTypeSevenDay, res.Snapshots[1].BucketKey)
		assert.InDelta(t, 0.20, *res.Snapshots[1].Utilization, 1e-9)
	})
}

func TestMuseScanUsageHistoryIncrementalAndTruncation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	sessionDir := filepath.Join(home, ".local", "share", "muse", "sessions", "2026", "12", "21", "sess-root")
	sessionFile := filepath.Join(sessionDir, "session.jsonl")
	childDir := filepath.Join(home, ".local", "share", "muse", "sessions", "2026", "12", "21", "sess-child")
	childFile := filepath.Join(childDir, "session.jsonl")

	initialLines := "" +
		`{"method":"session/started","params":{"session":{"sessionId":"sess-root","workspaceRoot":"/work/app","modelId":"muse-pro-1"}}}` + "\n" +
		`{"emittedAtMs":1797500001000,"method":"session/tokenUsage","params":{"sessionId":"sess-root","turnId":"turn-1","usage":{"inputTokens":100,"outputTokens":40,"reasoningTokens":10,"cacheReadTokens":25,"cacheWriteTokens":15},"cumulative":{"cost":{"usd":0.04}}}}` + "\n" +
		`{"emittedAtMs":1797500002000,"type":"tokenUsage","sourceRange":{"stream":{"kind":"session","id":"sess-root"},"first":{"id":"rec-9","sequence":9},"last":{"id":"rec-9","sequence":9}},"usage":{"inputTokens":50,"outputTokens":20},"cumulative":{"cost":{"usd":0.06}}}` + "\n"
	agenttest.WriteFixtureFile(t, sessionFile, initialLines)

	childLines := "" +
		`{"method":"session/started","params":{"session":{"sessionId":"sess-child","parentSessionId":"sess-root","kind":"subagent","workspaceRoot":"/work/app","modelId":"muse-fast-1"}}}` + "\n" +
		`{"emittedAtMs":1797500003000,"method":"session/tokenUsage","params":{"sessionId":"sess-child","turnId":"child-turn-1","usage":{"inputTokens":80,"outputTokens":30}}}` + "\n"
	agenttest.WriteFixtureFile(t, childFile, childLines)

	// 1. First scan reads both files and emits 3 records.
	var records []agent.UsageRecord
	res, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
	}, func(rec agent.UsageRecord) error {
		records = append(records, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, records, 3)
	require.Len(t, res.UpdatedCursors, 2)

	byKey := make(map[string]agent.UsageRecord, len(records))
	for _, rec := range records {
		byKey[rec.DedupKey] = rec
	}

	r1, ok := byKey["sess-root:turn-1"]
	require.True(t, ok, "turnId record must use sessionId:turnId matching live handleTokenUsage")
	assert.Equal(t, "/work/app", r1.WorkingDir)
	assert.Equal(t, "muse-pro-1", r1.ModelID)
	assert.EqualValues(t, 100, r1.UncachedInputTokens)
	assert.EqualValues(t, 25, r1.CacheReadTokens)
	assert.EqualValues(t, 15, r1.CacheWriteTokens)
	assert.EqualValues(t, 30, r1.NonReasoningOutputTokens)
	assert.EqualValues(t, 10, r1.ReasoningTokens)
	assert.EqualValues(t, 40_000, r1.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, r1.CostSource)

	r2, ok := byKey["sess-root:rec-9:9"]
	require.True(t, ok, "turn without turnId must dedup by sourceRange.last.{id,sequence}")
	assert.EqualValues(t, 50, r2.UncachedInputTokens)
	assert.EqualValues(t, 20, r2.NonReasoningOutputTokens)
	assert.EqualValues(t, 20_000, r2.CostUSDMicros)

	rc, ok := byKey["sess-child:child-turn-1"]
	require.True(t, ok)
	assert.Equal(t, "sess-root", rc.ParentSessionID)
	assert.Equal(t, "subagent", rc.SubagentRole)
	assert.Equal(t, "muse-fast-1", rc.ModelID)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rc.CostSource)

	// 2. Rescan with cursors emits nothing when files are unchanged.
	cursors := make(map[string]agent.UsageScanCursor, len(res.UpdatedCursors))
	for _, c := range res.UpdatedCursors {
		cursors[c.SourcePath] = c
	}
	var second []agent.UsageRecord
	res2, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		second = append(second, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	assert.Empty(t, second)
	assert.Empty(t, res2.UpdatedCursors)

	// 3. Appending a new line reads only the appended bytes and preserves header metadata.
	f, err := os.OpenFile(sessionFile, os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"emittedAtMs":1797500004000,"method":"session/tokenUsage","params":{"sessionId":"sess-root","turnId":"turn-3","usage":{"inputTokens":60,"outputTokens":15},"cost":{"usd":0.01}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var appended []agent.UsageRecord
	res3, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		appended = append(appended, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, appended, 1)
	assert.Equal(t, "sess-root:turn-3", appended[0].DedupKey)
	assert.Equal(t, "/work/app", appended[0].WorkingDir)
	assert.Equal(t, "muse-pro-1", appended[0].ModelID)
	assert.EqualValues(t, 10_000, appended[0].CostUSDMicros)
	require.Len(t, res3.UpdatedCursors, 1)
	cursors[res3.UpdatedCursors[0].SourcePath] = res3.UpdatedCursors[0]

	// 3b. Appending another line with cumulative.cost.usd must emit only the incremental delta
	// above the prior cumulative high-water mark (0.085 - 0.06 = 0.025 -> 25_000 micros), not 85_000.
	fCum, err := os.OpenFile(sessionFile, os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(t, err)
	_, err = fCum.WriteString(`{"emittedAtMs":1797500005000,"method":"session/tokenUsage","params":{"sessionId":"sess-root","turnId":"turn-4","usage":{"inputTokens":70,"outputTokens":25},"cumulative":{"cost":{"usd":0.085}}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, fCum.Close())

	var appendedCum []agent.UsageRecord
	res3b, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		appendedCum = append(appendedCum, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, appendedCum, 1)
	assert.Equal(t, "sess-root:turn-4", appendedCum[0].DedupKey)
	assert.EqualValues(t, 25_000, appendedCum[0].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, appendedCum[0].CostSource)
	require.Len(t, res3b.UpdatedCursors, 1)
	cursors[res3b.UpdatedCursors[0].SourcePath] = res3b.UpdatedCursors[0]

	// 3c. Appending a line with unchanged cumulative.cost.usd (0.085) emits 0 delta cost (UNPRICED)
	// while still emitting the turn's token counts.
	fSame, err := os.OpenFile(sessionFile, os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(t, err)
	_, err = fSame.WriteString(`{"emittedAtMs":1797500006000,"method":"session/tokenUsage","params":{"sessionId":"sess-root","turnId":"turn-5","usage":{"inputTokens":30,"outputTokens":10},"cumulative":{"cost":{"usd":0.085}}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, fSame.Close())

	var appendedSame []agent.UsageRecord
	res3c, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		appendedSame = append(appendedSame, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, appendedSame, 1)
	assert.Equal(t, "sess-root:turn-5", appendedSame[0].DedupKey)
	assert.Zero(t, appendedSame[0].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, appendedSame[0].CostSource)
	require.Len(t, res3c.UpdatedCursors, 1)
	cursors[res3c.UpdatedCursors[0].SourcePath] = res3c.UpdatedCursors[0]

	// 4. Truncating/rewriting the file resets offset to 0 via FileGuardHash.
	rewritten := `{"method":"session/tokenUsage","params":{"sessionId":"sess-root","turnId":"turn-rewritten","usage":{"inputTokens":99,"outputTokens":11}}}` + "\n"
	require.NoError(t, os.WriteFile(sessionFile, []byte(rewritten), 0o600))

	var rescanned []agent.UsageRecord
	res4, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		rescanned = append(rescanned, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, rescanned, 1)
	assert.Equal(t, "sess-root:turn-rewritten", rescanned[0].DedupKey)
	assert.EqualValues(t, 99, rescanned[0].UncachedInputTokens)
	require.Len(t, res4.UpdatedCursors, 1)
	cursors[res4.UpdatedCursors[0].SourcePath] = res4.UpdatedCursors[0]

	// 4b. Rewriting in-place with a LARGER file that mutates the prefix also resets offset to 0.
	largerRewrite := `{"method":"session/started","params":{"session":{"sessionId":"sess-root","workspaceRoot":"/work/rotated","modelId":"muse-pro-2"}}}` + "\n" +
		`{"method":"session/tokenUsage","params":{"sessionId":"sess-root","turnId":"turn-rotated","usage":{"inputTokens":123,"outputTokens":45}}}` + "\n"
	require.NoError(t, os.WriteFile(sessionFile, []byte(largerRewrite), 0o600))
	var rotated []agent.UsageRecord
	_, err = (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		rotated = append(rotated, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, rotated, 1)
	assert.Equal(t, "sess-root:turn-rotated", rotated[0].DedupKey)
	assert.Equal(t, "/work/rotated", rotated[0].WorkingDir)
	assert.Equal(t, "muse-pro-2", rotated[0].ModelID)

	// 5. Missing sessions root returns empty result cleanly.
	emptyRes, err := (museProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{},
	}, func(agent.UsageRecord) error {
		t.Fatal("unexpected record from missing sessions root")
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	assert.Empty(t, emptyRes.UpdatedCursors)
}
