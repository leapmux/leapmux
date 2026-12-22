package deepseekharness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeepSeekAssistantMessageRecordsUsageStrictlyOnceOutsideBlockLoop(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	root := a.streams["root"]
	root.sessionID = "dsh-sess-1"
	a.workingDir = "/repo/dsh"

	require.NoError(t, a.handleSessionEvent(root, []byte(`{
		"type":"request/context",
		"seq":1,
		"time":1700000000000,
		"data":{"provider":"deepseek-official","model":"deepseek-reasoner","contextWindow":128000}
	}`)))

	// 4 blocks: reasoning, text, tool_call, text -> 3 persisted message rows, MUST record usage strictly ONCE!
	require.NoError(t, a.handleSessionEvent(root, []byte(`{
		"type":"assistant/message",
		"seq":2,
		"time":1700000005000,
		"data":{
			"turn":1,
			"message":{
				"role":"assistant",
				"content":[
					{"type":"reasoning","text":"First thought."},
					{"type":"text","text":"Part one."},
					{"type":"tool_call","callId":"c1","name":"bash","arguments":"{}"},
					{"type":"text","text":"Part two."}
				]
			},
			"usage":{
				"inputTokens":1400,
				"cacheReadTokens":6000,
				"cacheWriteTokens":200,
				"outputTokens":320,
				"reasoningTokens":480
			}
		}
	}`)))

	// Persisted messages: 3 blocks (reasoning + text + text).
	assert.Len(t, sink.Messages(), 3)

	// Usage record: strictly ONCE (never 4x or 3x), deduped by sessionID:seq!
	records := sink.UsageRecords()
	require.Len(t, records, 1, "multi-block assistant/message must emit exactly one usage record")
	rec := records[0]
	assert.Equal(t, "dsh-sess-1:2", rec.DedupKey)
	assert.Equal(t, "dsh-sess-1", rec.AgentSessionID)
	assert.Empty(t, rec.ParentSessionID)
	assert.Equal(t, "deepseek-reasoner", rec.ModelID)
	assert.Equal(t, "deepseek-official/deepseek-reasoner", rec.ServingModelID)
	assert.Equal(t, "/repo/dsh", rec.WorkingDir)
	assert.Equal(t, time.UnixMilli(1700000005000).UTC(), rec.OccurredAt)
	assert.Equal(t, int64(1400), rec.UncachedInputTokens, "inputTokens is cache-exclusive")
	assert.Equal(t, int64(6000), rec.CacheReadTokens)
	assert.Equal(t, int64(200), rec.CacheWriteTokens)
	assert.Equal(t, int64(320), rec.NonReasoningOutputTokens, "outputTokens is reasoning-exclusive")
	assert.Equal(t, int64(480), rec.ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rec.CostSource)

	// Root context_usage broadcast populated with tokens + context_window.
	ctxVal, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	ctxMap, ok := ctxVal.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(1400), ctxMap[contracts.ContextUsageFieldInputTokens])
	assert.Equal(t, int64(6000), ctxMap[contracts.ContextUsageFieldCacheReadInputTokens])
	assert.Equal(t, int64(200), ctxMap[contracts.ContextUsageFieldCacheCreationInputTokens])
	assert.Equal(t, int64(800), ctxMap[contracts.ContextUsageFieldOutputTokens], "chat context_usage output includes reasoning")
	assert.Equal(t, int64(7600), ctxMap[contracts.ContextUsageFieldContextTokens])
	assert.Equal(t, int64(128000), ctxMap[contracts.ContextUsageFieldContextWindow])

	// Tool-call-only assistant/message (0 persisted text/reasoning blocks) still records usage once!
	require.NoError(t, a.handleSessionEvent(root, []byte(`{
		"type":"assistant/message",
		"seq":3,
		"time":1700000010000,
		"data":{
			"turn":2,
			"message":{
				"role":"assistant",
				"content":[{"type":"tool_call","callId":"c2","name":"read","arguments":"{}"}]
			},
			"usage":{"inputTokens":500,"outputTokens":40,"reasoningTokens":60}
		}
	}`)))
	records = sink.UsageRecords()
	require.Len(t, records, 2)
	assert.Equal(t, "dsh-sess-1:3", records[1].DedupKey)
}

func TestDeepSeekChildStreamUsageAndQuotaError(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	root := a.streams["root"]
	root.sessionID = "root-1"

	child := &sessionStream{
		sessionID:       "child-1",
		parentSessionID: "root-1",
		childAgentID:    "child-agent-1",
		lastSeq:         -1,
		pending:         map[string][]byte{},
		provider:        "deepseek-official",
		model:           "deepseek-chat",
	}
	a.Mu.Lock()
	a.children["child-1"] = &nativeChild{
		descriptor: nativeChildDescriptor{ID: "child-1", Label: "Code Auditor", Mode: "one-shot"},
		agentID:    "child-agent-1",
	}
	a.Mu.Unlock()

	require.NoError(t, a.handleSessionEvent(child, []byte(`{
		"type":"assistant/message",
		"seq":5,
		"time":1700000020000,
		"data":{
			"message":{"role":"assistant","content":[{"type":"text","text":"Audit done."}]},
			"usage":{"inputTokens":300,"outputTokens":100}
		}
	}`)))

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	assert.Equal(t, "child-1:5", records[0].DedupKey)
	assert.Equal(t, "child-1", records[0].AgentSessionID)
	assert.Equal(t, "root-1", records[0].ParentSessionID)
	assert.Equal(t, "Code Auditor", records[0].SubagentRole)
	assert.Zero(t, sink.SessionInfoCount(), "child stream must not broadcast root context_usage")

	// Reactive 429 QUOTA error on root turn/end records REACTIVE_ERROR quota observation.
	require.NoError(t, a.handleSessionEvent(root, []byte(`{
		"type":"turn/end",
		"seq":10,
		"time":1700000030000,
		"data":{
			"turn":1,
			"reason":{"kind":"error","error":{"code":"QUOTA","status":429,"message":"Insufficient balance"}}
		}
	}`)))
	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	require.Len(t, quotas[0].Observations, 1)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_REACTIVE_ERROR, quotas[0].Observations[0].SourceProvenance)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, quotas[0].Observations[0].Status)
}

func TestDeepSeekLiveQuotaRefresherBalanceProfileAndRace(t *testing.T) {
	t.Parallel()
	var calledMu sync.Mutex
	var calledMethods []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     string `json:"rpcId"`
			Method string `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		calledMu.Lock()
		calledMethods = append(calledMethods, req.Method)
		calledMu.Unlock()

		var value any
		switch req.Method {
		case "account/getBalance":
			value = map[string]any{
				"isAvailable": true,
				"balanceInfos": []map[string]any{
					{"currency": "CNY", "totalBalance": "125.50", "toppedUpBalance": "100.00", "grantedBalance": "25.50"},
					{"currency": "USD", "totalBalance": "15.25", "toppedUpBalance": "10.25", "grantedBalance": "5.00"},
				},
			}
		case "account/getProfile":
			value = map[string]any{
				"accountId": "acct-dsh-42",
				"nickname":  "DeepSeek Dev",
				"email":     "dev@deepseek.example",
				"planTier":  "api",
			}
		default:
			http.NotFound(w, r)
			return
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  req.ID,
			"result": map[string]any{"ok": true, "value": value},
		}))
	}))
	defer srv.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(srv.URL, nil)
	require.NoError(t, err)
	defer endpoint.Close()

	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.rpc = remoteRPC{endpoint: endpoint}

	res, err := a.RefreshUsageQuota(context.Background())
	require.NoError(t, err)

	// RefreshUsageQuota issues the two calls concurrently, so either may arrive first.
	calledMu.Lock()
	assert.ElementsMatch(t, []string{"account/getBalance", "account/getProfile"}, calledMethods)
	calledMu.Unlock()

	require.NotNil(t, res.Account)
	assert.Equal(t, "deepseek:acct-dsh-42", res.Account.IdentityKey)
	assert.Equal(t, "DeepSeek Dev", res.Account.DisplayLabel)
	assert.Equal(t, "d***@deepseek.example", res.Account.EmailRedacted)
	assert.Equal(t, "api", res.Account.PlanTier)

	require.Len(t, res.Snapshots, 4)
	byKey := map[string]agent.UsageQuotaObservation{}
	for _, obs := range res.Snapshots {
		byKey[obs.BucketKey] = obs
	}

	cnyNormal := byKey["cny_normal"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, cnyNormal.PrimitiveKind)
	assert.Equal(t, int64(0), cnyNormal.AmountLimitMicros)
	require.NotNil(t, cnyNormal.AmountRemainingMicros)
	assert.Equal(t, int64(100_000_000), *cnyNormal.AmountRemainingMicros)
	assert.Equal(t, "CNY", cnyNormal.AmountCurrency)
	assert.Nil(t, cnyNormal.Utilization, "prepaid wallet must not fabricate utilization %")
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, cnyNormal.Status)

	cnyBonus := byKey["cny_bonus"]
	assert.Equal(t, int64(0), cnyBonus.AmountLimitMicros)
	require.NotNil(t, cnyBonus.AmountRemainingMicros)
	assert.Equal(t, int64(25_500_000), *cnyBonus.AmountRemainingMicros)
	assert.Equal(t, "CNY", cnyBonus.AmountCurrency)

	usdNormal := byKey["usd_normal"]
	assert.Equal(t, int64(0), usdNormal.AmountLimitMicros)
	require.NotNil(t, usdNormal.AmountRemainingMicros)
	assert.Equal(t, int64(10_250_000), *usdNormal.AmountRemainingMicros)
	assert.Equal(t, "USD", usdNormal.AmountCurrency)

	usdBonus := byKey["usd_bonus"]
	assert.Equal(t, int64(0), usdBonus.AmountLimitMicros)
	require.NotNil(t, usdBonus.AmountRemainingMicros)
	assert.Equal(t, int64(5_000_000), *usdBonus.AmountRemainingMicros)
	assert.Equal(t, "USD", usdBonus.AmountCurrency)

	// Concurrently refresh quota while dispatching frames (verifies -race safety).
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 5 {
			_, _ = a.RefreshUsageQuota(context.Background())
		}
	}()
	go func() {
		defer wg.Done()
		for i := int64(1); i <= 5; i++ {
			frame, _ := json.Marshal(map[string]any{
				"type":     "item",
				"streamId": "root",
				"value": map[string]any{
					"type": "event",
					"event": map[string]any{
						"type": "assistant/message",
						"seq":  i,
						"time": 1700000100000 + i,
						"data": map[string]any{
							"message": map[string]any{"role": "assistant", "content": []any{map[string]string{"type": "text", "text": "ok"}}},
							"usage":   map[string]int64{"inputTokens": 10, "outputTokens": 5},
						},
					},
				},
			})
			_ = a.handleFrame(frame)
		}
	}()
	wg.Wait()

	records := sink.UsageRecords()
	require.Len(t, records, 5)
	assert.Equal(t, "deepseek:acct-dsh-42", records[0].AccountIdentityKey)
}

func TestDeepSeekScanUsageHistoryZstdPlainIncrementalAndSymlinkGuard(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	projDir := projectDirectory("/workspace/dsh")

	// 1) Compressed .zstd session with request/context + multi-block assistant/message.
	zstdDir := filepath.Join(home, "sessions", projDir, "sess-zstd")
	require.NoError(t, os.MkdirAll(zstdDir, 0o700))
	zstdLog := []byte(
		`{"type":"session","version":4,"id":"sess-zstd","cwd":"/workspace/dsh"}` + "\n" +
			`{"type":"request/context","seq":1,"time":1700000001000,"data":{"provider":"deepseek-official","model":"deepseek-reasoner","contextWindow":128000}}` + "\n" +
			`{"type":"assistant/message","seq":2,"time":1700000002000,"data":{"message":{"role":"assistant","content":[{"type":"reasoning","text":"R"},{"type":"text","text":"A"}]},"usage":{"inputTokens":1100,"cacheReadTokens":3300,"outputTokens":220,"reasoningTokens":440}}}` + "\n",
	)
	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	compressed := enc.EncodeAll(zstdLog, nil)
	require.NoError(t, enc.Close())
	zstdPath := filepath.Join(zstdDir, "session.v4.jsonl.zstd")
	require.NoError(t, os.WriteFile(zstdPath, compressed, 0o600))

	// 2) Uncompressed subagent session with parentSession + subagent/descriptor.
	plainDir := filepath.Join(home, "sessions", projDir, "sess-sub")
	require.NoError(t, os.MkdirAll(plainDir, 0o700))
	plainPath := filepath.Join(plainDir, "session.v4.jsonl")
	plainLog := `{"type":"session","version":4,"id":"sess-sub","cwd":"/workspace/dsh","parentSession":"sess-zstd","origin":"subagent"}` + "\n" +
		`{"type":"subagent/descriptor","seq":0,"time":1700000003000,"data":{"label":"Reviewer","mode":"one-shot"}}` + "\n" +
		`{"type":"request/context","seq":1,"time":1700000003500,"data":{"provider":"deepseek-official","model":"deepseek-chat"}}` + "\n" +
		`{"type":"assistant/message","seq":2,"time":1700000004000,"data":{"message":{"role":"assistant","content":[{"type":"text","text":"LGTM"}]},"usage":{"inputTokens":200,"outputTokens":50}}}` + "\n"
	require.NoError(t, os.WriteFile(plainPath, []byte(plainLog), 0o600))

	// 3) Foreign symlink must be ignored safely.
	symDir := filepath.Join(home, "sessions", projDir, "sess-sym")
	require.NoError(t, os.MkdirAll(symDir, 0o700))
	foreign := filepath.Join(t.TempDir(), "foreign.jsonl")
	require.NoError(t, os.WriteFile(foreign, []byte(`{"type":"session","version":4,"id":"foreign","cwd":"/workspace/dsh"}`+"\n"+`{"type":"assistant/message","seq":1,"time":1700000005000,"data":{"usage":{"inputTokens":9999,"outputTokens":1}}}`+"\n"), 0o600))
	require.NoError(t, os.Symlink(foreign, filepath.Join(symDir, "session.v4.jsonl")))

	query := agent.UsageScanQuery{
		Env:     map[string]string{"DSH_HOME": home},
		Cursors: map[string]agent.UsageScanCursor{},
	}

	var emitted []agent.UsageRecord
	res, err := (deepseekHarnessProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 2, "must emit root zstd + child plain, ignoring foreign symlink")
	require.Len(t, res.UpdatedCursors, 2)

	byDedup := map[string]agent.UsageRecord{}
	for _, r := range emitted {
		byDedup[r.DedupKey] = r
	}
	zRec, ok := byDedup["sess-zstd:2"]
	require.True(t, ok)
	assert.Equal(t, "deepseek-reasoner", zRec.ModelID)
	assert.Equal(t, "deepseek-official/deepseek-reasoner", zRec.ServingModelID)
	assert.Equal(t, "/workspace/dsh", zRec.WorkingDir)
	assert.Equal(t, int64(1100), zRec.UncachedInputTokens)
	assert.Equal(t, int64(3300), zRec.CacheReadTokens)
	assert.Equal(t, int64(220), zRec.NonReasoningOutputTokens)
	assert.Equal(t, int64(440), zRec.ReasoningTokens)

	sRec, ok := byDedup["sess-sub:2"]
	require.True(t, ok)
	assert.Equal(t, "sess-zstd", sRec.ParentSessionID)
	assert.Equal(t, "Reviewer", sRec.SubagentRole)
	assert.Equal(t, "deepseek-chat", sRec.ModelID)

	// Re-scan with saved cursors -> fast-skip, nothing emitted.
	for _, c := range res.UpdatedCursors {
		query.Cursors[c.SourcePath] = c
	}
	emitted = nil
	res2, err := (deepseekHarnessProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, emitted)
	assert.Empty(t, res2.UpdatedCursors)

	// Append seq 3 to plain session -> emits ONLY seq 3, preserving active model from seq 1 request/context.
	f, err := os.OpenFile(plainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"assistant/message","seq":3,"time":1700000009000,"data":{"message":{"role":"assistant","content":[{"type":"text","text":"Follow-up"}]},"usage":{"inputTokens":90,"outputTokens":30}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	_, err = (deepseekHarnessProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-sub:3", emitted[0].DedupKey)
	assert.Equal(t, "deepseek-chat", emitted[0].ModelID)
	assert.Equal(t, "deepseek-official/deepseek-chat", emitted[0].ServingModelID)
	assert.Equal(t, int64(90), emitted[0].UncachedInputTokens)
}
