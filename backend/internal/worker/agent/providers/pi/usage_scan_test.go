package pi

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPiLiveMessageEndRecordsFiveBucketsCostAndPAYGMarker(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	clock := quartz.NewMock(t)
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	clock.Set(now)
	a := newPiAgentWithClock(agent.NewProviderServices(sink), clock)
	a.sessionID = "sess-pi-live"
	a.workingDir = "/workspace/app"
	a.provider = "anthropic"
	a.model = "claude-opus-4-6"
	a.availableModels = []*agent.ModelInfo{{Id: "claude-opus-4-6", ContextWindow: 200000}}

	// 1. Entry with explicit entry.id, reasoning-inclusive output, provider/api/model, durationMs, cost.total.
	raw1 := []byte(`{
		"type":"message_end",
		"entry":{"id":"entry-live-1"},
		"message":{
			"role":"assistant",
			"provider":"anthropic",
			"api":"anthropic-messages",
			"model":"claude-opus-4-6",
			"responseId":"resp-1",
			"durationMs":1450,
			"timestamp":1790856001000,
			"usage":{
				"input":1200,
				"output":500,
				"reasoning":200,
				"cacheRead":3000,
				"cacheWrite":400,
				"cost":{"total":0.0425}
			}
		}
	}`)
	a.piMessageEndContent(raw1)

	// 2. Fallback dedup key (sessionId:responseId:timestamp) when entry.id is absent,
	// reasoning > output clamped to 0, zero cost -> UNPRICED.
	raw2 := []byte(`{
		"type":"message_end",
		"message":{
			"role":"assistant",
			"provider":"openai-codex",
			"api":"openai-responses",
			"model":"gpt-5",
			"responseId":"resp-2",
			"timestamp":1790856005000,
			"usage":{
				"input":500,
				"output":100,
				"reasoning":180,
				"cacheRead":0,
				"cacheWrite":0,
				"cost":{"total":0}
			}
		}
	}`)
	a.piMessageEndContent(raw2)

	// 3. Zero-token, zero-cost aborted message must emit no UsageRecord.
	raw3 := []byte(`{"type":"message_end","message":{"role":"assistant","usage":{"input":0,"output":0,"cost":{"total":0}}}}`)
	a.piMessageEndContent(raw3)

	records := sink.UsageRecords()
	require.Len(t, records, 2)

	r1 := records[0]
	assert.Equal(t, "entry-live-1", r1.DedupKey)
	assert.Equal(t, "sess-pi-live", r1.AgentSessionID)
	assert.Empty(t, r1.ParentSessionID)
	assert.Equal(t, "pi:payg:anthropic", r1.AccountIdentityKey)
	assert.Equal(t, "anthropic/claude-opus-4-6", r1.ModelID)
	assert.Equal(t, "anthropic-messages/claude-opus-4-6", r1.ServingModelID)
	assert.Equal(t, "/workspace/app", r1.WorkingDir)
	assert.Equal(t, time.UnixMilli(1790856001000).UTC(), r1.OccurredAt)
	assert.Equal(t, int64(1200), r1.UncachedInputTokens)
	assert.Equal(t, int64(3000), r1.CacheReadTokens)
	assert.Equal(t, int64(400), r1.CacheWriteTokens)
	assert.Equal(t, int64(300), r1.NonReasoningOutputTokens, "output must subtract reasoning")
	assert.Equal(t, int64(200), r1.ReasoningTokens)
	assert.Equal(t, int64(42500), r1.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, r1.CostSource)
	assert.Equal(t, int64(1450), r1.LatencyMS)

	r2 := records[1]
	assert.Equal(t, "sess-pi-live:resp-2:1790856005000", r2.DedupKey)
	assert.Equal(t, "openai-codex/gpt-5", r2.ModelID)
	assert.Equal(t, "openai-responses/gpt-5", r2.ServingModelID)
	assert.Equal(t, int64(0), r2.NonReasoningOutputTokens, "reasoning > output must clamp non-reasoning output to 0")
	assert.Equal(t, int64(180), r2.ReasoningTokens)
	assert.Equal(t, int64(0), r2.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, r2.CostSource)

	accounts := sink.UsageAccounts()
	require.Len(t, accounts, 2)
	assert.Equal(t, "pi:payg:anthropic", accounts[0].IdentityKey)
	assert.Equal(t, "payg", accounts[0].PlanTier)
	assert.Equal(t, "anthropic-messages", accounts[0].AuthMode)

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 2)
	assert.Equal(t, "pi:payg:anthropic", quotas[0].AccountIdentityKey)
	require.Len(t, quotas[0].Observations, 1)
	obs := quotas[0].Observations[0]
	assert.Equal(t, "payg_spend:sess-pi-live", obs.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND, obs.PrimitiveKind)
	assert.Equal(t, int64(42500), obs.AmountUsedMicros)
	assert.Equal(t, "USD", obs.AmountCurrency)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, obs.Status)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, obs.SourceProvenance)
}

func TestPiScanUsageHistoryForkDedupAndSubagentTasks(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cwd := testutil.NativeAbsPath("/Users/dev/project")
	root := filepath.Join(home, ".pi", "agent", "sessions")
	base := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)

	// Original session with two assistant entries.
	writePiTranscript(t, root, cwd, "2026-10-02T10-00-00-000Z_sess-orig.jsonl", base,
		`{"type":"session","version":3,"id":"sess-orig","timestamp":"2026-10-02T10:00:00.000Z","cwd":`+agenttest.JSONString(cwd)+`}`,
		`{"type":"model_change","provider":"anthropic","modelId":"claude-opus-4-6"}`,
		`{"type":"message","id":"entry-shared","timestamp":"2026-10-02T10:00:05.000Z","message":{"role":"assistant","api":"anthropic-messages","durationMs":900,"usage":{"input":1000,"output":400,"reasoning":150,"cacheRead":2000,"cacheWrite":100,"cost":{"total":0.031}}}}`,
		`{"type":"message","id":"entry-orig-only","timestamp":"2026-10-02T10:00:10.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-opus-4-6","usage":{"input":500,"output":120,"cacheRead":1000,"cacheWrite":0,"cost":{"total":0.012}}}}`,
	)

	// Forked branch created later: shares entry-shared (must be deduplicated) and adds entry-fork-new.
	origPath := filepath.Join(root, manglePiPath(cwd), "2026-10-02T10-00-00-000Z_sess-orig.jsonl")
	writePiTranscript(t, root, cwd, "2026-10-02T10-05-00-000Z_sess-fork.jsonl", base.Add(5*time.Minute),
		`{"type":"session","version":3,"id":"sess-fork","timestamp":"2026-10-02T10:05:00.000Z","cwd":`+agenttest.JSONString(cwd)+`,"parentSession":`+agenttest.JSONString(origPath)+`}`,
		`{"type":"message","id":"entry-shared","timestamp":"2026-10-02T10:00:05.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-opus-4-6","usage":{"input":1000,"output":400,"reasoning":150,"cacheRead":2000,"cacheWrite":100,"cost":{"total":0.031}}}}`,
		`{"type":"message","id":"entry-fork-new","timestamp":"2026-10-02T10:05:10.000Z","message":{"role":"assistant","provider":"openai-codex","api":"openai-responses","model":"gpt-5","usage":{"input":800,"output":200,"reasoning":50,"cacheRead":400,"cacheWrite":0,"cost":{"total":0.008}}}}`,
	)

	// Subagent transcript under `<parentStem>/tasks/*.jsonl`.
	taskPath := filepath.Join(root, manglePiPath(cwd), "2026-10-02T10-00-00-000Z_sess-orig", "tasks", "task-research.jsonl")
	agenttest.WriteFixtureFile(t, taskPath,
		`{"type":"session","version":3,"id":"sess-task-1","timestamp":"2026-10-02T10:01:00.000Z","cwd":`+agenttest.JSONString(cwd)+`}`+"\n"+
			`{"type":"message","id":"entry-sub-1","timestamp":"2026-10-02T10:01:05.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-haiku-4-5","usage":{"input":300,"output":90,"reasoning":30,"cacheRead":500,"cacheWrite":20,"cost":{"total":0.002}}}`+"}\n",
	)
	agenttest.TouchFixture(t, taskPath, base.Add(time.Minute))

	var records []agent.UsageRecord
	var accounts []agent.UsageAccountInfo
	res, err := (piProvider{}).ScanUsageHistory(
		context.Background(),
		agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}},
		func(r agent.UsageRecord) error {
			records = append(records, r)
			return nil
		},
		func(a agent.UsageAccountInfo) error {
			accounts = append(accounts, a)
			return nil
		},
	)
	require.NoError(t, err)
	require.Len(t, res.UpdatedCursors, 3)

	byKey := make(map[string]agent.UsageRecord, len(records))
	for _, r := range records {
		_, dup := byKey[r.DedupKey]
		require.False(t, dup, "duplicate dedup key %q emitted", r.DedupKey)
		byKey[r.DedupKey] = r
	}
	require.Len(t, byKey, 4, "shared entry from fork must be deduped, yielding 4 unique entries")

	shared := byKey["entry-shared"]
	assert.Equal(t, "sess-orig", shared.AgentSessionID)
	assert.Empty(t, shared.ParentSessionID)
	assert.Equal(t, "anthropic/claude-opus-4-6", shared.ModelID)
	assert.Equal(t, "anthropic-messages/claude-opus-4-6", shared.ServingModelID)
	assert.Equal(t, int64(1000), shared.UncachedInputTokens)
	assert.Equal(t, int64(2000), shared.CacheReadTokens)
	assert.Equal(t, int64(100), shared.CacheWriteTokens)
	assert.Equal(t, int64(250), shared.NonReasoningOutputTokens)
	assert.Equal(t, int64(150), shared.ReasoningTokens)
	assert.Equal(t, int64(31000), shared.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, shared.CostSource)
	assert.Equal(t, int64(900), shared.LatencyMS)
	assert.Equal(t, cwd, shared.WorkingDir)

	forkNew := byKey["entry-fork-new"]
	assert.Equal(t, "sess-fork", forkNew.AgentSessionID)
	assert.Empty(t, forkNew.ParentSessionID, "a forked root session must not be marked as a subagent")
	assert.Equal(t, "openai-codex/gpt-5", forkNew.ModelID)
	assert.Equal(t, int64(150), forkNew.NonReasoningOutputTokens)
	assert.Equal(t, int64(50), forkNew.ReasoningTokens)
	assert.Equal(t, int64(8000), forkNew.CostUSDMicros)

	sub := byKey["entry-sub-1"]
	assert.Equal(t, "sess-task-1", sub.AgentSessionID)
	assert.Equal(t, "sess-orig", sub.ParentSessionID, "subagent task transcript must link to parent_session_id")
	assert.Equal(t, "task", sub.SubagentRole)
	assert.Equal(t, int64(60), sub.NonReasoningOutputTokens)
	assert.Equal(t, int64(30), sub.ReasoningTokens)
	assert.Equal(t, int64(2000), sub.CostUSDMicros)

	acctKeys := make([]string, 0, len(accounts))
	for _, a := range accounts {
		acctKeys = append(acctKeys, a.IdentityKey)
	}
	assert.ElementsMatch(t, []string{"pi:payg:anthropic", "pi:payg:openai-codex"}, acctKeys)
}

func TestPiScanUsageHistoryIncrementalCursorsAndTruncationReset(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cwd := testutil.NativeAbsPath("/Users/dev/project")
	root := filepath.Join(home, ".pi", "agent", "sessions")
	base := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)

	// Absent store returns empty with no error.
	emptyRes, err := (piProvider{}).ScanUsageHistory(
		context.Background(),
		agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}},
		func(agent.UsageRecord) error { t.Fatal("unexpected record on absent store"); return nil },
		nil,
	)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.UpdatedCursors)

	sessionPath := filepath.Join(root, manglePiPath(cwd), "2026-10-03T09-00-00-000Z_sess-inc.jsonl")
	line1 := `{"type":"session","version":3,"id":"sess-inc","timestamp":"2026-10-03T09:00:00.000Z","cwd":` + agenttest.JSONString(cwd) + `}` + "\n"
	line2 := `{"type":"message","id":"e-1","timestamp":"2026-10-03T09:00:01.000Z","message":{"role":"assistant","provider":"anthropic","model":"claude-opus-4-6","usage":{"input":100,"output":50,"cost":{"total":0.001}}}}` + "\n"
	partial := `{"type":"message","id":"e-partial","message":{"role":"assistant"`
	agenttest.WriteFixtureFile(t, sessionPath, line1+line2+partial)
	agenttest.TouchFixture(t, sessionPath, base)

	cursors := make(map[string]agent.UsageScanCursor)
	runScan := func() []agent.UsageRecord {
		var recs []agent.UsageRecord
		res, scanErr := (piProvider{}).ScanUsageHistory(
			context.Background(),
			agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors},
			func(r agent.UsageRecord) error {
				recs = append(recs, r)
				return nil
			},
			nil,
		)
		require.NoError(t, scanErr)
		for _, c := range res.UpdatedCursors {
			cursors[c.SourcePath] = c
		}
		return recs
	}

	// Pass 1: reads e-1, stops before incomplete trailing partial line.
	recs1 := runScan()
	require.Len(t, recs1, 1)
	assert.Equal(t, "e-1", recs1[0].DedupKey)
	require.Contains(t, cursors, sessionPath)
	assert.Equal(t, int64(len(line1)+len(line2)), cursors[sessionPath].ByteOffset)

	// Pass 2: complete the partial line and append a newline.
	restOfPartial := `,"provider":"anthropic","model":"claude-opus-4-6","usage":{"input":200,"output":80,"cost":{"total":0.002}}}}` + "\n"
	f, err := os.OpenFile(sessionPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(restOfPartial)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	recs2 := runScan()
	require.Len(t, recs2, 1, "incremental scan must emit only the newly completed line")
	assert.Equal(t, "e-partial", recs2[0].DedupKey)
	assert.Equal(t, "sess-inc", recs2[0].AgentSessionID)
	assert.Equal(t, int64(200), recs2[0].UncachedInputTokens)

	// Pass 3: unchanged file emits nothing.
	recs3 := runScan()
	assert.Empty(t, recs3)

	// Pass 4: truncate and rewrite file (changing FileGuardHash) resets offset to 0.
	rewritten := `{"type":"session","version":3,"id":"sess-rewritten","timestamp":"2026-10-03T10:00:00.000Z","cwd":` + agenttest.JSONString(cwd) + `}` + "\n" +
		`{"type":"message","id":"e-rewritten","timestamp":"2026-10-03T10:00:01.000Z","message":{"role":"assistant","provider":"anthropic","model":"claude-opus-4-6","usage":{"input":42,"output":11,"cost":{"total":0.005}}}}` + "\n"
	require.NoError(t, os.WriteFile(sessionPath, []byte(rewritten), 0o600))

	recs4 := runScan()
	require.Len(t, recs4, 1)
	assert.Equal(t, "e-rewritten", recs4[0].DedupKey)
	assert.Equal(t, "sess-rewritten", recs4[0].AgentSessionID)
	assert.Equal(t, int64(5000), recs4[0].CostUSDMicros)
}
