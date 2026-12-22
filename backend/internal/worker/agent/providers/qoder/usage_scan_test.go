package qoder

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestQoderResultRecordsExposedTokensCreditsAndModelUsage(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.mu.Lock()
	a.sessionID = "sess-q1"
	a.model = "qoder-default"
	a.opts.WorkingDir = "/repo/app"
	a.mu.Unlock()

	a.HandleOutput([]byte(`{
		"type":"result",
		"session_id":"sess-q1",
		"uuid":"turn-uuid-1",
		"duration_ms":1450,
		"total_credits":2.5,
		"usage":{
			"context_usage_ratio":0.4,
			"input_tokens":1200,
			"output_tokens":450,
			"cache_read_input_tokens":8000,
			"cache_creation_input_tokens":500,
			"reasoning_tokens":150
		},
		"modelUsage":{
			"qwen3-coder-plus":{
				"inputTokens":1200,
				"outputTokens":450,
				"cacheReadInputTokens":8000,
				"cacheCreationInputTokens":500,
				"reasoningTokens":150,
				"contextWindow":256000
			}
		}
	}`))

	ctxVal, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	ctxMap, ok := ctxVal.(map[string]any)
	require.True(t, ok)
	assert.InDelta(t, 40.0, ctxMap[contracts.ContextUsageFieldUsagePercent], 1e-9)
	assert.Equal(t, int64(1200), ctxMap[contracts.ContextUsageFieldInputTokens])
	assert.Equal(t, int64(450), ctxMap[contracts.ContextUsageFieldOutputTokens])
	assert.Equal(t, int64(8000), ctxMap[contracts.ContextUsageFieldCacheReadInputTokens])
	assert.Equal(t, int64(500), ctxMap[contracts.ContextUsageFieldCacheCreationInputTokens])
	assert.Equal(t, int64(256000), ctxMap[contracts.ContextUsageFieldContextWindow])

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, "sess-q1:turn-uuid-1", rec.DedupKey)
	assert.Equal(t, "sess-q1", rec.AgentSessionID)
	assert.Equal(t, "qwen3-coder-plus", rec.ModelID)
	assert.Equal(t, "/repo/app", rec.WorkingDir)
	assert.Equal(t, int64(1200), rec.UncachedInputTokens)
	assert.Equal(t, int64(8000), rec.CacheReadTokens)
	assert.Equal(t, int64(500), rec.CacheWriteTokens)
	assert.Equal(t, int64(300), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(150), rec.ReasoningTokens)
	assert.Equal(t, int64(2_500_000), rec.CreditsAmountMicros)
	assert.Equal(t, "qoder_credits", rec.CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, rec.CostSource)
	assert.Equal(t, int64(1450), rec.LatencyMS)
}

func TestQoderResultMultiModelUsageAndRequestIDFallback(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.mu.Lock()
	a.sessionID = "sess-q2"
	a.mu.Unlock()

	a.HandleOutput([]byte(`{
		"type":"result",
		"session_id":"sess-q2",
		"requestId":"req-99",
		"total_credits":3.0,
		"modelUsage":{
			"model-b":{"inputTokens":200,"outputTokens":50},
			"model-a":{"inputTokens":100,"outputTokens":25}
		}
	}`))

	records := sink.UsageRecords()
	require.Len(t, records, 2)
	assert.Equal(t, "sess-q2:req-99:model-a", records[0].DedupKey)
	assert.Equal(t, "model-a", records[0].ModelID)
	assert.Equal(t, int64(3_000_000), records[0].CreditsAmountMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, records[0].CostSource)

	assert.Equal(t, "sess-q2:req-99:model-b", records[1].DedupKey)
	assert.Equal(t, "model-b", records[1].ModelID)
	assert.Zero(t, records[1].CreditsAmountMicros, "total_credits must not be duplicated across models")
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, records[1].CostSource)
}

func TestQoderResultCreditsOnlyWithoutTokensStillRecordsUsage(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.mu.Lock()
	a.sessionID = "sess-q3"
	a.model = "qoder-auto"
	a.mu.Unlock()

	a.HandleOutput([]byte(`{"type":"result","session_id":"sess-q3","uuid":"u-cred","total_credits":0.75,"usage":{"input_tokens":0,"output_tokens":0}}`))

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	assert.Equal(t, "sess-q3:u-cred", records[0].DedupKey)
	assert.Equal(t, int64(750_000), records[0].CreditsAmountMicros)
	assert.Equal(t, "qoder_credits", records[0].CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, records[0].CostSource)
}

func TestQoderRefreshUsageRecordsAllCreditPackagesAndAccount(t *testing.T) {
	t.Parallel()
	const reply = `{
		"usage":{
			"userId":"user-42",
			"userType":"enterprise",
			"organizationName":"Acme Corp",
			"subscriptionType":"pro",
			"isQuotaExceeded":false,
			"userQuota":{"total":1000,"used":420,"remaining":580,"percentage":42,"unit":"credits"},
			"addOnQuota":{"total":200,"used":50,"remaining":150,"percentage":25,"unit":"credits"},
			"orgResourcePackage":{"used":30,"cap":300,"remaining":270,"percentage":10,"available":true,"unit":"credits"},
			"dedicatedResourcePackages":[
				{"id":"pkg-1","name":"Claude Dedicated","model":"claude-sonnet","total":500,"used":125,"remaining":375,"percentage":25,"unit":"credits","expiresAt":1893456000000}
			]
		}
	}`

	a, sink, _ := newUsageAgent(t, map[string][]qoderScriptedReply{"daemon.get_usage_info": {{response: reply}}})
	a.refreshUsage()

	accounts := sink.UsageAccounts()
	require.Len(t, accounts, 1)
	assert.Equal(t, "qoder:user-42", accounts[0].IdentityKey)
	assert.Equal(t, "Acme Corp", accounts[0].OrgName)
	assert.Equal(t, "pro", accounts[0].PlanTier)

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	assert.Equal(t, "qoder:user-42", quotas[0].AccountIdentityKey)
	require.Len(t, quotas[0].Observations, 4)

	byKey := map[string]agent.UsageQuotaObservation{}
	for _, obs := range quotas[0].Observations {
		byKey[obs.BucketKey] = obs
	}

	userObs := byKey["user_quota"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, userObs.PrimitiveKind)
	assert.Equal(t, int64(420_000_000), userObs.AmountUsedMicros)
	assert.Equal(t, int64(1_000_000_000), userObs.AmountLimitMicros)
	assert.Equal(t, "qoder_credits", userObs.AmountCurrency)
	require.NotNil(t, userObs.Utilization)
	assert.InDelta(t, 0.42, *userObs.Utilization, 1e-9)

	addOnObs := byKey["add_on_quota"]
	assert.Equal(t, int64(50_000_000), addOnObs.AmountUsedMicros)
	assert.Equal(t, int64(200_000_000), addOnObs.AmountLimitMicros)

	orgObs := byKey["org_resource_package"]
	assert.Equal(t, int64(30_000_000), orgObs.AmountUsedMicros)
	assert.Equal(t, int64(300_000_000), orgObs.AmountLimitMicros)

	dedObs := byKey["dedicated_resource_package:pkg-1"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, dedObs.PrimitiveKind)
	assert.Equal(t, "Dedicated: Claude Dedicated", dedObs.Label)
	assert.Equal(t, int64(125_000_000), dedObs.AmountUsedMicros)
	assert.Equal(t, int64(500_000_000), dedObs.AmountLimitMicros)
	require.NotNil(t, dedObs.ResetsAt)
	assert.Equal(t, time.UnixMilli(1893456000000).UTC(), *dedObs.ResetsAt)
}

func TestQoderLiveQuotaRefresherCallsUsageAndAccountInfo(t *testing.T) {
	t.Parallel()
	a, _, script := newUsageAgent(t, map[string][]qoderScriptedReply{
		"daemon.get_usage_info": {{response: qoderUsageReply42}},
		"daemon.account_info": {{response: `{
			"userId":"uid-777",
			"userName":"alice",
			"email":"alice@example.com",
			"organizationName":"LeapMux Org",
			"subscriptionType":"enterprise"
		}`}},
	})

	res, err := a.RefreshUsageQuota(context.Background())
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"daemon.get_usage_info", "daemon.account_info"}, script.subtypes())
	require.NotNil(t, res.Account)
	assert.Equal(t, "qoder:uid-777", res.Account.IdentityKey)
	assert.Equal(t, "alice", res.Account.DisplayLabel)
	assert.Equal(t, "a***@example.com", res.Account.EmailRedacted)
	assert.Equal(t, "LeapMux Org", res.Account.OrgName)
	assert.Equal(t, "enterprise", res.Account.PlanTier)
	require.Len(t, res.Snapshots, 3)
}

func TestQoderScanUsageHistoryIncrementalAndTruncation(t *testing.T) {
	t.Parallel()
	configDir := t.TempDir()
	projectDir := filepath.Join(configDir, "projects", "-repo-demo")
	require.NoError(t, os.MkdirAll(projectDir, 0o700))

	transcript := filepath.Join(projectDir, "sess-scan-1.jsonl")
	initialLines := `{"type":"user","sessionId":"sess-scan-1","cwd":"/repo/demo","message":{"role":"user","content":"hi"}}` + "\n" +
		`{"type":"assistant","sessionId":"sess-scan-1","uuid":"msg-1","cwd":"/repo/demo","timestamp":"2026-12-20T10:00:00Z","message":{"id":"m1","role":"assistant","model":"qwen3-coder","usage":{"input_tokens":500,"output_tokens":200,"cache_read_input_tokens":1000,"cache_creation_input_tokens":100}}}` + "\n" +
		`{"type":"result","session_id":"sess-scan-1","uuid":"res-1","total_credits":1.25,"timestamp":"2026-12-20T10:00:05Z","model":"qwen3-coder","usage":{"input_tokens":500,"output_tokens":200}}` + "\n"
	require.NoError(t, os.WriteFile(transcript, []byte(initialLines), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "notes.txt"), []byte("ignore me"), 0o600))

	query := agent.UsageScanQuery{
		Env:     map[string]string{"QODER_CONFIG_DIR": configDir},
		Cursors: map[string]agent.UsageScanCursor{},
	}

	var emitted []agent.UsageRecord
	res, err := (qoderProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	// Assistant line must NOT be double-counted alongside result; only result is emitted.
	require.Len(t, emitted, 1)
	require.Len(t, res.UpdatedCursors, 1)

	assert.Equal(t, "sess-scan-1:res-1", emitted[0].DedupKey)
	assert.Equal(t, "qwen3-coder", emitted[0].ModelID)
	assert.Equal(t, "/repo/demo", emitted[0].WorkingDir)
	assert.Equal(t, int64(500), emitted[0].UncachedInputTokens)
	assert.Equal(t, int64(200), emitted[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(1_250_000), emitted[0].CreditsAmountMicros)
	assert.Equal(t, "qoder_credits", emitted[0].CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, emitted[0].CostSource)

	// Re-scan unchanged file -> fast-skip, nothing emitted.
	query.Cursors[transcript] = res.UpdatedCursors[0]
	emitted = nil
	res2, err := (qoderProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, emitted)
	assert.Empty(t, res2.UpdatedCursors)

	// Append a new result line -> only the appended line is emitted, inheriting cwd from head.
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"result","session_id":"sess-scan-1","uuid":"res-2","timestamp":"2026-12-20T10:05:00Z","model":"qwen3-coder","usage":{"input_tokens":300,"output_tokens":120}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	res3, err := (qoderProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-scan-1:res-2", emitted[0].DedupKey)
	assert.Equal(t, "/repo/demo", emitted[0].WorkingDir)
	assert.Equal(t, int64(300), emitted[0].UncachedInputTokens)
	require.Len(t, res3.UpdatedCursors, 1)

	// Truncate/rewrite file -> GuardHash changes -> rescans from offset 0.
	query.Cursors[transcript] = res3.UpdatedCursors[0]
	emitted = nil
	rewritten := `{"type":"result","session_id":"sess-scan-1","uuid":"res-new","cwd":"/repo/new","timestamp":"2026-12-20T11:00:00Z","model":"qwen3-max","usage":{"input_tokens":77,"output_tokens":33}}` + "\n"
	require.NoError(t, os.WriteFile(transcript, []byte(rewritten), 0o600))

	_, err = (qoderProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-scan-1:res-new", emitted[0].DedupKey)
	assert.Equal(t, "/repo/new", emitted[0].WorkingDir)
}
