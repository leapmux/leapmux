package grok

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Bug 5 reproduction: Grok reportContextInUse must populate context_window
// from the current model catalog when totalContextTokens was decorated onto
// availableModels.
func TestGrokReportContextInUsePopulatesContextWindow(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.ApplyHandshakeModelsForTest(&acp.SessionResult{
		CurrentModelID: "grok-4",
		Models: []acp.ModelInfo{
			{
				ModelID: "grok-4",
				Name:    "Grok 4",
				Meta:    json.RawMessage(`{"totalContextTokens":256000}`),
			},
		},
	})

	a.HandleOutput(commandsUpdate(t, grokTestSession, 12040))

	raw, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	usage, ok := raw.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(12040), usage[contracts.ContextUsageFieldInputTokens])
	assert.Equal(t, int64(256000), usage[contracts.ContextUsageFieldContextWindow])
}

func TestGrokPromptEndedRecordsUsageAndTotalCost(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.SetModelForTest("grok-4")
	a.SetWorkingDirForTest("/repo/app")

	// First prompt: exact costUsdTicks conversion (123450000 / 10000 = 12345 micros)
	// and reasoning-exclusive outputTokens (output=400, reasoning=150 stay additive).
	a.SetPromptActiveForTest(true)
	a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{
		"stopReason": "end_turn",
		"_meta": {
			"usage": {
				"inputTokens": 1200,
				"cacheReadTokens": 800,
				"cacheWriteTokens": 100,
				"outputTokens": 400,
				"reasoningTokens": 150,
				"costUsdTicks": 123450000
			}
		}
	}`), nil)

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, grokTestSession, rec.AgentSessionID)
	assert.NotEmpty(t, rec.DedupKey)
	assert.Contains(t, rec.DedupKey, grokTestSession+":")
	assert.Equal(t, "grok-4", rec.ModelID)
	assert.Equal(t, "/repo/app", rec.WorkingDir)
	assert.Equal(t, int64(1200), rec.UncachedInputTokens)
	assert.Equal(t, int64(800), rec.CacheReadTokens)
	assert.Equal(t, int64(100), rec.CacheWriteTokens)
	assert.Equal(t, int64(400), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(150), rec.ReasoningTokens)
	assert.Equal(t, int64(12345), rec.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rec.CostSource)

	costVal, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, ok)
	assert.InDelta(t, 0.012345, costVal, 1e-9)

	// Second prompt: modelUsage breakdown with two models; total_cost_usd accumulates.
	a.SetPromptActiveForTest(true)
	a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{
		"stopReason": "end_turn",
		"_meta": {
			"usage": {
				"costUsdTicks": 200000000,
				"modelUsage": {
					"grok-4": {
						"inputTokens": 500,
						"outputTokens": 100,
						"costUsdTicks": 150000000
					},
					"grok-3-mini": {
						"inputTokens": 300,
						"outputTokens": 50,
						"reasoningTokens": 25,
						"costUsdTicks": 50000000
					}
				}
			}
		}
	}`), nil)

	records = sink.UsageRecords()
	require.Len(t, records, 3)
	assert.Equal(t, "grok-3-mini", records[1].ModelID)
	assert.Equal(t, int64(5000), records[1].CostUSDMicros)
	assert.Equal(t, int64(50), records[1].NonReasoningOutputTokens)
	assert.Equal(t, int64(25), records[1].ReasoningTokens)
	assert.Equal(t, "grok-4", records[2].ModelID)
	assert.Equal(t, int64(15000), records[2].CostUSDMicros)
	assert.NotEqual(t, records[1].DedupKey, records[2].DedupKey)

	costVal, ok = sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, ok)
	assert.InDelta(t, 0.032345, costVal, 1e-9)

	// clearProviderState resets the cumulative session cost.
	a.clearProviderState()
	a.SetPromptActiveForTest(true)
	a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{
		"stopReason": "end_turn",
		"_meta": {"usage": {"inputTokens": 10, "costUsdTicks": 10000000}}
	}`), nil)
	costVal, ok = sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, ok)
	assert.InDelta(t, 0.001, costVal, 1e-9)
}

func TestGrokPromptEndedIgnoresMalformedOrEmptyMeta(t *testing.T) {
	t.Parallel()
	for name, resp := range map[string]string{
		"absent meta":   `{"stopReason":"end_turn"}`,
		"null meta":     `{"stopReason":"end_turn","_meta":null}`,
		"array meta":    `{"stopReason":"end_turn","_meta":[1,2]}`,
		"string meta":   `{"stopReason":"end_turn","_meta":"invalid"}`,
		"non-obj usage": `{"stopReason":"end_turn","_meta":{"usage":"none"}}`,
		"zero usage":    `{"stopReason":"end_turn","_meta":{"usage":{"inputTokens":0,"outputTokens":0,"costUsdTicks":0}}}`,
		"invalid json":  `{not json`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.SetPromptActiveForTest(true)
			a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(resp), nil)
			assert.Empty(t, sink.UsageRecords())
			_, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
			assert.False(t, ok)
		})
	}
}

func TestGrokReactiveWeeklyLimitRecordsUsageQuota(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)
	before := a.Clock().Now().UTC()

	a.FinishPromptRequestForTest(
		grokTestSession,
		nil,
		&providerkit.JSONRPCResponseError{
			Code:    -32003,
			Message: "Rate limited",
			Data:    json.RawMessage(weeklyRefusal),
		},
	)

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	require.Len(t, quotas[0].Observations, 1)
	obs := quotas[0].Observations[0]
	assert.Equal(t, contracts.RateLimitTypeSevenDay, obs.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, obs.PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, obs.Status)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_REACTIVE_ERROR, obs.SourceProvenance)
	require.NotNil(t, obs.Utilization)
	assert.InDelta(t, 1.0, *obs.Utilization, 1e-9)
	require.NotNil(t, obs.ResetsAt)
	assert.False(t, obs.ResetsAt.Before(before.Add(96*time.Hour)))
}

func TestGrokLiveQuotaRefresherCallsAccountUsage(t *testing.T) {
	t.Parallel()
	resetTime := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	a, _, requests := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == grokAccountUsageMethod {
			return agenttest.RPCReply{
				Result: agenttest.MustJSON(t, map[string]any{
					"account": map[string]any{
						"email":    "alice@example.com",
						"planTier": "SuperGrok",
						"authMode": "subscription",
						"orgName":  "xAI Labs",
					},
					"weekly": map[string]any{
						"utilization": 0.42,
						"resetsAt":    resetTime.Format(time.RFC3339),
					},
					"credits": map[string]any{
						"usedUsd":  12.50,
						"limitUsd": 50.00,
						"currency": "USD",
					},
					"spentUsd": 12.50,
				}),
			}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	res, err := a.RefreshUsageQuota(context.Background())
	require.NoError(t, err)
	require.Len(t, requestsFor(requests(), grokAccountUsageMethod), 1)
	require.NotNil(t, res.Account)
	assert.Equal(t, "grok:"+providerkit.HashEmailForIdentity("alice@example.com"), res.Account.IdentityKey)
	assert.Equal(t, "a***@example.com", res.Account.EmailRedacted)
	assert.NotContains(t, res.Account.DisplayLabel, "alice@example.com")
	assert.Equal(t, "SuperGrok", res.Account.PlanTier)
	assert.Equal(t, "xAI Labs", res.Account.OrgName)

	require.Len(t, res.Snapshots, 3)
	assert.Equal(t, contracts.RateLimitTypeSevenDay, res.Snapshots[0].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, res.Snapshots[0].SourceProvenance)
	require.NotNil(t, res.Snapshots[0].Utilization)
	assert.InDelta(t, 0.42, *res.Snapshots[0].Utilization, 1e-9)
	require.NotNil(t, res.Snapshots[0].ResetsAt)
	assert.True(t, res.Snapshots[0].ResetsAt.Equal(resetTime))

	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, res.Snapshots[1].PrimitiveKind)
	assert.Equal(t, int64(12500000), res.Snapshots[1].AmountUsedMicros)
	assert.Equal(t, int64(50000000), res.Snapshots[1].AmountLimitMicros)
	assert.Equal(t, "USD", res.Snapshots[1].AmountCurrency)

	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND, res.Snapshots[2].PrimitiveKind)
	assert.Equal(t, int64(12500000), res.Snapshots[2].AmountUsedMicros)
}

func TestGrokLiveQuotaRefresherFallsBackToUnderscoreMethod(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == grokAccountUsageMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)}
		}
		if req.Method == grokAccountUsageUnderscoreMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"weekly":{"percentUsed":85,"status":"allowed_warning"}}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	res, err := a.RefreshUsageQuota(context.Background())
	require.NoError(t, err)
	require.Len(t, requestsFor(requests(), grokAccountUsageMethod), 1)
	require.Len(t, requestsFor(requests(), grokAccountUsageUnderscoreMethod), 1)
	require.Len(t, res.Snapshots, 1)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, res.Snapshots[0].Status)
	require.NotNil(t, res.Snapshots[0].Utilization)
	assert.InDelta(t, 0.85, *res.Snapshots[0].Utilization, 1e-9)
}

func TestGrokPollUsageQuotaRunsCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses POSIX sh")
	}
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "grok")
	script := `#!/bin/sh
if [ "$1" = "usage" ] && [ "$2" = "--json" ]; then
  printf '{"account":{"accountId":"acct-42","plan":"Pro"},"weekly":{"utilization":0.6,"resetsAt":"2026-12-30T00:00:00Z"}}'
  exit 0
fi
exit 1
`
	testutil.WriteExecutable(t, bin, script)
	loc := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		return shellwrap.Spec{Program: bin}, launch.Found
	})
	p := grokProvider{locator: &loc}

	res, err := p.PollUsageQuota(context.Background(), agent.StoredSessionQuery{HomeDir: dir})
	require.NoError(t, err)
	require.NotNil(t, res.Account)
	assert.Equal(t, "grok:acct-42", res.Account.IdentityKey)
	assert.Equal(t, "Pro", res.Account.PlanTier)
	require.Len(t, res.Snapshots, 1)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP, res.Snapshots[0].SourceProvenance)
	require.NotNil(t, res.Snapshots[0].Utilization)
	assert.InDelta(t, 0.6, *res.Snapshots[0].Utilization, 1e-9)

	// Missing binary degrades cleanly to empty result.
	missingLoc := launch.Binaries("grok-definitely-not-installed-binary-xyz")
	missingProvider := grokProvider{locator: &missingLoc}
	empty, err := missingProvider.PollUsageQuota(context.Background(), agent.StoredSessionQuery{HomeDir: dir})
	require.NoError(t, err)
	assert.Nil(t, empty.Account)
	assert.Empty(t, empty.Snapshots)
}

func TestGrokScanUsageHistoryIncrementalAndTruncationSafe(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	sessionDir := filepath.Join(home, ".grok", "agent-host-v2", "sessions", "sess-uuid-1")
	require.NoError(t, os.MkdirAll(sessionDir, 0o755))

	agenttest.WriteFixtureFile(t, filepath.Join(sessionDir, "session.json"), `{
		"sessionId": "sess-uuid-1",
		"cwd": "/workspace/demo",
		"model": "grok-4"
	}`)
	eventsPath := filepath.Join(sessionDir, "events.jsonl")
	line1 := `{"requestId":"req-1","timestamp":"2026-12-20T10:00:00Z","usage":{"inputTokens":1000,"cacheReadTokens":200,"outputTokens":300,"reasoningTokens":75,"costUsdTicks":123450000}}` + "\n"
	agenttest.WriteFixtureFile(t, eventsPath, line1)

	// Also add a child subagent session under a second agent-host dir.
	childDir := filepath.Join(home, ".grok", "agent-host", "sessions", "child-uuid-2")
	require.NoError(t, os.MkdirAll(childDir, 0o755))
	agenttest.WriteFixtureFile(t, filepath.Join(childDir, "events.jsonl"),
		`{"requestId":"req-child","parentSessionId":"sess-uuid-1","subagentRole":"explore","model":"grok-3-mini","timestamp":"2026-12-20T10:01:00Z","usage":{"promptTokens":500,"cachedPromptTokens":100,"outputTokens":80,"costUsdTicks":20000000}}`+"\n")

	var emitted []agent.UsageRecord
	emit := func(r agent.UsageRecord) error {
		emitted = append(emitted, r)
		return nil
	}

	p := grokProvider{}
	res1, err := p.ScanUsageHistory(context.Background(), agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}}, emit, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 2)

	byDedup := make(map[string]agent.UsageRecord, len(emitted))
	for _, r := range emitted {
		byDedup[r.DedupKey] = r
	}
	childRec, ok := byDedup["child-uuid-2:req-child"]
	require.True(t, ok)
	rootRec, ok := byDedup["sess-uuid-1:req-1"]
	require.True(t, ok)
	assert.Equal(t, "child-uuid-2:req-child", childRec.DedupKey)
	assert.Equal(t, "sess-uuid-1", childRec.ParentSessionID)
	assert.Equal(t, "explore", childRec.SubagentRole)
	assert.Equal(t, int64(400), childRec.UncachedInputTokens) // 500 promptTokens - 100 cachedPromptTokens
	assert.Equal(t, int64(100), childRec.CacheReadTokens)
	assert.Equal(t, int64(2000), childRec.CostUSDMicros)

	assert.Equal(t, "sess-uuid-1:req-1", rootRec.DedupKey)
	assert.Equal(t, "/workspace/demo", rootRec.WorkingDir)
	assert.Equal(t, "grok-4", rootRec.ModelID)
	assert.Equal(t, int64(1000), rootRec.UncachedInputTokens)
	assert.Equal(t, int64(200), rootRec.CacheReadTokens)
	assert.Equal(t, int64(300), rootRec.NonReasoningOutputTokens)
	assert.Equal(t, int64(75), rootRec.ReasoningTokens)
	assert.Equal(t, int64(12345), rootRec.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rootRec.CostSource)

	cursors := make(map[string]agent.UsageScanCursor, len(res1.UpdatedCursors))
	for _, c := range res1.UpdatedCursors {
		cursors[c.SourcePath] = c
	}

	// Second scan with unchanged files emits nothing.
	emitted = nil
	res2, err := p.ScanUsageHistory(context.Background(), agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors}, emit, nil)
	require.NoError(t, err)
	assert.Empty(t, emitted)
	assert.Empty(t, res2.UpdatedCursors)

	// Appending a new line scans only the appended line.
	f, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"requestId":"req-2","timestamp":"2026-12-20T10:02:00Z","usage":{"inputTokens":250,"outputTokens":40,"costUsdTicks":5000000}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	res3, err := p.ScanUsageHistory(context.Background(), agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors}, emit, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-uuid-1:req-2", emitted[0].DedupKey)
	assert.Equal(t, int64(500), emitted[0].CostUSDMicros)
	for _, c := range res3.UpdatedCursors {
		cursors[c.SourcePath] = c
	}

	// Truncating and rewriting the file resets offset via guard hash.
	agenttest.WriteFixtureFile(t, eventsPath, `{"requestId":"req-rotated","timestamp":"2026-12-20T10:05:00Z","usage":{"inputTokens":99,"outputTokens":11}}`+"\n")
	emitted = nil
	_, err = p.ScanUsageHistory(context.Background(), agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors}, emit, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-uuid-1:req-rotated", emitted[0].DedupKey)

	// Absent directory returns empty result with nil error.
	emptyRes, err := p.ScanUsageHistory(context.Background(), agent.UsageScanQuery{HomeDir: t.TempDir(), Env: map[string]string{}}, emit, nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.UpdatedCursors)
}

func TestGrokScanUsageHistory_JSONNoDoubleCountAndEmitErrorPropagated(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	sessionDir := filepath.Join(home, ".grok", "agent-host-v2", "sessions", "sess-json-1")
	require.NoError(t, os.MkdirAll(sessionDir, 0o755))

	// SCAN-15: JSON session file with BOTH turns array AND top-level usage summary
	// must emit only the per-turn items (never double-counting top-level usage).
	agenttest.WriteFixtureFile(t, filepath.Join(sessionDir, "session.json"), `{
		"sessionId": "sess-json-1",
		"model": "grok-4",
		"usage": {"inputTokens": 500, "outputTokens": 100},
		"turns": [
			{"requestId": "turn-1", "usage": {"inputTokens": 500, "outputTokens": 100}}
		]
	}`)

	var emitted []agent.UsageRecord
	_, err := (grokProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
	}, func(r agent.UsageRecord) error {
		emitted = append(emitted, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-json-1:turn-1", emitted[0].DedupKey)

	// SWEEP-4: emit failure must propagate as an error instead of being swallowed.
	sentinel := errors.New("sqlite busy")
	_, err = (grokProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
	}, func(agent.UsageRecord) error {
		return sentinel
	}, nil)
	require.ErrorIs(t, err, sentinel)

	// SCAN-27: balance-only credits must set AmountRemainingMicros without fabricating utilization.
	quotaRes, err := parseGrokAccountUsage([]byte(`{"credits":{"remainingUsd":18.5,"currency":"USD"}}`), time.Now().UTC(), leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP)
	require.NoError(t, err)
	require.Len(t, quotaRes.Snapshots, 1)
	assert.Nil(t, quotaRes.Snapshots[0].Utilization, "balance-only credits must not fabricate utilization")
	assert.Zero(t, quotaRes.Snapshots[0].AmountLimitMicros)
	require.NotNil(t, quotaRes.Snapshots[0].AmountRemainingMicros)
	assert.Equal(t, int64(18_500_000), *quotaRes.Snapshots[0].AmountRemainingMicros)
}
