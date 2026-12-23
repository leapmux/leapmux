package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexTokenUsageUpdatedReadsModelUnderLock(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model = "gpt-5.4"
	a.availableModels = codexDefaultModels

	altModels := []*agentapi.ModelInfo{
		{Id: "gpt-5.4", ContextWindow: 1_050_000},
		{Id: "gpt-5.4-mini", ContextWindow: 400_000},
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			a.Mu.Lock()
			if i%2 == 0 {
				a.model = "gpt-5.4"
				a.availableModels = codexDefaultModels
			} else {
				a.model = "gpt-5.4-mini"
				a.availableModels = altModels
			}
			a.Mu.Unlock()
		}
	}()

	line := `{"method":"thread/tokenUsage/updated","params":{"threadId":"main-thread","turnId":"turn-1","tokenUsage":{"last":{"totalTokens":23,"inputTokens":10,"cachedInputTokens":5,"outputTokens":7,"reasoningOutputTokens":1},"modelContextWindow":null}}}`
	for i := 0; i < 200; i++ {
		handleCodexOutput(a, providerkit.ParseLine([]byte(line)))
	}
	close(stop)
	wg.Wait()

	info := sink.LastSessionInfo()
	usage, ok := info["context_usage"].(map[string]interface{})
	require.True(t, ok, "expected context_usage map, got %#v", info["context_usage"])
	cw, ok := usage["context_window"].(int64)
	require.True(t, ok, "expected context_window int64, got %#v", usage["context_window"])
	assert.Contains(t, []int64{400_000, 1_050_000}, cw)
}

func TestCodexRateLimitsUpdatedPreservesMultipleLimitIDs(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	primaryLine := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"primary","primary":{"usedPercent":30,"windowDurationMins":300,"resetsAt":1893456000,"bankedResets":2},"secondary":{"usedPercent":10,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	sparkLine := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex_spark","primary":{"usedPercent":55,"windowDurationMins":300,"resetsAt":1893457000}}}}`

	handleCodexOutput(a, providerkit.ParseLine([]byte(primaryLine)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(sparkLine)))

	info := sink.LastSessionInfo()
	rateLimits, ok := info["rate_limits"].(map[string]interface{})
	require.True(t, ok, "expected rate_limits map, got %#v", info)
	values, ok := rateLimits["values"].(map[string]interface{})
	require.True(t, ok, "expected rate_limits values map, got %#v", rateLimits)

	primaryFiveHour, ok := values["five_hour"].(map[string]interface{})
	require.True(t, ok, "primary five_hour bucket must survive second limitId update, got %#v", values)
	assert.InDelta(t, 0.30, primaryFiveHour["utilization"], 1e-9)

	primarySevenDay, ok := values["seven_day"].(map[string]interface{})
	require.True(t, ok, "primary seven_day bucket must survive second limitId update, got %#v", values)
	assert.InDelta(t, 0.10, primarySevenDay["utilization"], 1e-9)

	sparkFiveHour, ok := values["codex_spark:five_hour"].(map[string]interface{})
	require.True(t, ok, "non-primary limitId must be keyed as <limitId>:<windowType>, got %#v", values)
	assert.InDelta(t, 0.55, sparkFiveHour["utilization"], 1e-9)

	quotas := sink.UsageQuotas()
	require.GreaterOrEqual(t, len(quotas), 2, "expected RecordUsageQuota calls for both rate-limit notifications")
	obsByKey := make(map[string]agentapi.UsageQuotaObservation)
	for _, q := range quotas {
		for _, obs := range q.Observations {
			obsByKey[obs.BucketKey] = obs
		}
	}
	require.Contains(t, obsByKey, "primary:five_hour")
	require.NotNil(t, obsByKey["primary:five_hour"].Utilization)
	assert.InDelta(t, 0.30, *obsByKey["primary:five_hour"].Utilization, 1e-9)
	assert.Equal(t, int32(2), obsByKey["primary:five_hour"].BankedResets)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, obsByKey["primary:five_hour"].SourceProvenance)

	require.Contains(t, obsByKey, "primary:seven_day")
	require.NotNil(t, obsByKey["primary:seven_day"].Utilization)
	assert.InDelta(t, 0.10, *obsByKey["primary:seven_day"].Utilization, 1e-9)

	require.Contains(t, obsByKey, "codex_spark:five_hour")
	require.NotNil(t, obsByKey["codex_spark:five_hour"].Utilization)
	assert.InDelta(t, 0.55, *obsByKey["codex_spark:five_hour"].Utilization, 1e-9)
}

func TestCodexRawResponseCompletedRecordsFiveDisjointBuckets(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model = "gpt-5.4"
	a.workingDir = testutil.NativeAbsPath("/repo/app")

	// Register account identity first via account/updated (must not persist transcript rows).
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"account/updated","params":{"account":{"type":"chatgpt","id":"acct-99","email":"trustin@company.com","planType":"pro","workspaceName":"LeapMux"}}}`)))
	require.Zero(t, sink.MessageCount())
	require.Zero(t, sink.NotificationCount())
	require.Zero(t, sink.SessionInfoCount())

	accounts := sink.UsageAccounts()
	require.Len(t, accounts, 1)
	assert.Equal(t, "codex:acct:acct-99", accounts[0].IdentityKey)
	assert.Equal(t, "t***@company.com", accounts[0].EmailRedacted)
	assert.Equal(t, "pro", accounts[0].PlanTier)
	assert.Equal(t, "LeapMux", accounts[0].OrgName)
	assert.Equal(t, "chatgpt", accounts[0].AuthMode)

	// Root rawResponse/completed with cache-inclusive input and reasoning-inclusive output.
	rootFrame := `{"method":"rawResponse/completed","params":{"threadId":"main-thread","turnId":"turn-1","responseId":"resp_root_1","model":"gpt-5.4-codex","response":{"id":"resp_root_1","created_at":1797836400,"usage":{"input_tokens":1000,"input_tokens_details":{"cached_tokens":600,"cache_write_tokens":120},"output_tokens":250,"output_tokens_details":{"reasoning_tokens":100}}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(rootFrame)))

	// Register a collab child thread and send rawResponse/completed for it.
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-thread-1","agentPath":"/root/sql_auditor"}}}`)))
	childFrame := `{"method":"rawResponse/completed","params":{"threadId":"child-thread-1","turnId":"child-turn-1","response_id":"resp_child_1","model":"gpt-5.4-mini","usage":{"inputTokens":500,"cachedInputTokens":600,"cacheWriteInputTokens":50,"outputTokens":80,"reasoningOutputTokens":95}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(childFrame)))

	// Neither rawResponse/completed nor account/updated persists transcript rows or broadcasts root SessionInfo.
	assert.Zero(t, sink.MessageCount(), "rawResponse/completed and account/updated must not fall through to transcript")
	assert.Zero(t, sink.NotificationCount())
	assert.Zero(t, sink.SessionInfoCount(), "child and root rawResponse/completed must not broadcast SessionInfo")

	records := sink.UsageRecords()
	require.Len(t, records, 2)

	rootRec := records[0]
	assert.Equal(t, "resp_root_1", rootRec.DedupKey)
	assert.Equal(t, "main-thread", rootRec.AgentSessionID)
	assert.Empty(t, rootRec.ParentSessionID)
	assert.Equal(t, "codex:acct:acct-99", rootRec.AccountIdentityKey)
	assert.Equal(t, "gpt-5.4-codex", rootRec.ModelID)
	assert.Equal(t, a.workingDir, rootRec.WorkingDir)
	assert.Equal(t, time.Unix(1797836400, 0).UTC(), rootRec.OccurredAt)
	assert.Equal(t, int64(400), rootRec.UncachedInputTokens, "uncached_input = max(1000 - 600, 0)")
	assert.Equal(t, int64(600), rootRec.CacheReadTokens)
	assert.Equal(t, int64(120), rootRec.CacheWriteTokens)
	assert.Equal(t, int64(150), rootRec.NonReasoningOutputTokens, "non_reasoning_output = max(250 - 100, 0)")
	assert.Equal(t, int64(100), rootRec.ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rootRec.CostSource)

	childRec := records[1]
	assert.Equal(t, "resp_child_1", childRec.DedupKey)
	assert.Equal(t, "child-thread-1", childRec.AgentSessionID)
	assert.Equal(t, "main-thread", childRec.ParentSessionID)
	assert.Equal(t, "sql_auditor", childRec.SubagentRole)
	assert.Equal(t, "codex:acct:acct-99", childRec.AccountIdentityKey)
	assert.Equal(t, "gpt-5.4-mini", childRec.ModelID)
	assert.Equal(t, int64(0), childRec.UncachedInputTokens, "clamped at 0 when cached > input")
	assert.Equal(t, int64(600), childRec.CacheReadTokens)
	assert.Equal(t, int64(50), childRec.CacheWriteTokens)
	assert.Equal(t, int64(0), childRec.NonReasoningOutputTokens, "clamped at 0 when reasoning > output")
	assert.Equal(t, int64(95), childRec.ReasoningTokens)
}

func TestCodexValidateAccountRecordsUsageAccount(t *testing.T) {
	t.Parallel()

	t.Run("valid chatgpt account records canonical identity and redacted email", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
			if request.Method == codexMethodAccountRead {
				return agenttest.RPCReply{Result: json.RawMessage(
					`{"account":{"type":"chatgpt","id":"acct-42","email":"Alice@Example.COM","planType":"plus","workspaceName":"Acme Team"},"requiresOpenaiAuth":true}`,
				)}
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.threadID = "main-thread"

		require.NoError(t, a.PrepareInputProcess())

		accounts := sink.UsageAccounts()
		require.Len(t, accounts, 1)
		assert.Equal(t, "codex:acct:acct-42", accounts[0].IdentityKey)
		assert.Equal(t, "A***@example.com", accounts[0].EmailRedacted)
		assert.Equal(t, "plus", accounts[0].PlanTier)
		assert.Equal(t, "Acme Team", accounts[0].OrgName)
		assert.Equal(t, "chatgpt", accounts[0].AuthMode)
		assert.Equal(t, "codex:acct:acct-42", a.currentAccountIdentityKey())
	})

	t.Run("invalid account does not emit RecordUsageAccount", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
			if request.Method == codexMethodAccountRead {
				return agenttest.RPCReply{Result: json.RawMessage(
					`{"account":{"type":"chatgpt","id":"acct-bad","email":"bad@example.com"},"requiresOpenaiAuth":true}`,
				)}
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.threadID = "main-thread"

		require.Error(t, a.PrepareInputProcess())
		assert.Empty(t, sink.UsageAccounts())
	})
}

func TestCodexRefreshUsageQuotaCallsRateLimitsAndUsageRead(t *testing.T) {
	t.Parallel()

	t.Run("combines account/rateLimits/read and account/usage/read", func(t *testing.T) {
		t.Parallel()
		a, sink, requests := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
			switch request.Method {
			case codexMethodAccountRateLimitsRead:
				return agenttest.RPCReply{Result: json.RawMessage(`{
					"rateLimitsByLimitId": {
						"primary": {
							"limitId": "primary",
							"primary": {"usedPercent": 24, "windowDurationMins": 300, "resetsAt": 1893456000, "bankedResets": 3},
							"secondary": {"usedPercent": 42, "windowDurationMins": 10080, "resetsAt": 1894000000}
						},
						"codex_spark": {
							"limitId": "codex_spark",
							"primary": {"usedPercent": 11, "windowDurationMins": 300, "resetsAt": 1893458000}
						}
					}
				}`)}
			case codexMethodAccountUsageRead:
				return agenttest.RPCReply{Result: json.RawMessage(`{
					"account": {"type": "chatgpt", "id": "acct-live", "email": "dev@leapmux.dev", "planType": "pro", "workspaceName": "Core"},
					"credits": {"hasCredits": true, "unlimited": false, "balance": "18.50"}
				}`)}
			default:
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			}
		})

		res, err := a.RefreshUsageQuota(context.Background())
		require.NoError(t, err)

		require.NotNil(t, res.Account)
		assert.Equal(t, "codex:acct:acct-live", res.Account.IdentityKey)
		assert.Equal(t, "d***@leapmux.dev", res.Account.EmailRedacted)
		assert.Equal(t, "pro", res.Account.PlanTier)

		byKey := make(map[string]agentapi.UsageQuotaObservation, len(res.Snapshots))
		for _, snap := range res.Snapshots {
			byKey[snap.BucketKey] = snap
		}
		require.Contains(t, byKey, "primary:five_hour")
		assert.InDelta(t, 0.24, *byKey["primary:five_hour"].Utilization, 1e-9)
		assert.Equal(t, int32(3), byKey["primary:five_hour"].BankedResets)
		assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, byKey["primary:five_hour"].SourceProvenance)

		require.Contains(t, byKey, "primary:seven_day")
		assert.InDelta(t, 0.42, *byKey["primary:seven_day"].Utilization, 1e-9)

		require.Contains(t, byKey, "codex_spark:five_hour")
		assert.InDelta(t, 0.11, *byKey["codex_spark:five_hour"].Utilization, 1e-9)

		require.Contains(t, byKey, "primary:credits")
		assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, byKey["primary:credits"].PrimitiveKind)
		assert.Equal(t, int64(0), byKey["primary:credits"].AmountLimitMicros)
		require.NotNil(t, byKey["primary:credits"].AmountRemainingMicros)
		assert.Equal(t, int64(18_500_000), *byKey["primary:credits"].AmountRemainingMicros)

		methods := make([]string, 0, len(requests()))
		for _, req := range requests() {
			methods = append(methods, req.Method)
		}
		assert.ElementsMatch(t, []string{codexMethodAccountRateLimitsRead, codexMethodAccountUsageRead}, methods)

		// Live session info also reflects merged multi-limitId buckets.
		values := sink.LastSessionInfo()["rate_limits"].(map[string]interface{})["values"].(map[string]interface{})
		assert.Contains(t, values, "five_hour")
		assert.Contains(t, values, "seven_day")
		assert.Contains(t, values, "codex_spark:five_hour")
	})

	t.Run("ignores unsupported account/usage/read (-32601)", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
			switch request.Method {
			case codexMethodAccountRateLimitsRead:
				return agenttest.RPCReply{Result: json.RawMessage(`{
					"rateLimits": {
						"limitId": "codex",
						"primary": {"usedPercent": 50, "windowDurationMins": 300, "resetsAt": 1893456000}
					}
				}`)}
			case codexMethodAccountUsageRead:
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)}
			default:
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			}
		})

		res, err := a.RefreshUsageQuota(context.Background())
		require.NoError(t, err)
		require.Len(t, res.Snapshots, 1)
		assert.Equal(t, "codex:five_hour", res.Snapshots[0].BucketKey)
		assert.InDelta(t, 0.50, *res.Snapshots[0].Utilization, 1e-9)
	})
}

func TestTheTurnEndPublishesTheThreadCost(t *testing.T) {
	t.Parallel()
	reply := func(threadUsage string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"summary":{},"dailyUsageBuckets":null,"threadUsage":` + threadUsage + `}`)}
	}
	usage := func(native, estimated string) string {
		return `{"threadId":"main","estimatedUsageCreditsMicros":915000,"groups":[],"nativeUsageUsdMicros":` + native + `,"estimatedUsageUsdMicros":` + estimated + `}`
	}
	unsupported := agenttest.RPCReply{Error: json.RawMessage(`{"code":-32600,"message":"chatgpt authentication required to read token usage"}`)}
	for _, tc := range []struct {
		name    string
		replies []agenttest.RPCReply
		want    []any
	}{
		{"the billed cost wins over the estimate", []agenttest.RPCReply{reply(usage("50000", "36600"))}, []any{0.05}},
		{"the estimate stands in for an unknown billed cost", []agenttest.RPCReply{reply(usage("null", "36600"))}, []any{0.0366}},
		{"credits alone are no cost", []agenttest.RPCReply{reply(usage("null", "null"))}, nil},
		{"a cost of zero is no cost", []agenttest.RPCReply{reply(usage("0", "0"))}, nil},
		{"the account has no usage of threads", []agenttest.RPCReply{reply("null")}, nil},
		{"an API key has no account usage", []agenttest.RPCReply{unsupported}, nil},
		{"another thread", []agenttest.RPCReply{reply(strings.Replace(usage("50000", "null"), "main", "other", 1))}, nil},
		{"an unchanged cost is published once", []agenttest.RPCReply{reply(usage("50000", "null")), reply(usage("50000", "null")), unsupported, reply(usage("70000", "null"))}, []any{0.05, 0.07}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var asked atomic.Int32
			a, sink, requests := newCodexAgentForEachRPCRequest(t, func(_ codexRecordedRequest, reply func(agenttest.RPCReply)) {
				reply(tc.replies[asked.Add(1)-1])
			})
			a.threadID = "main"
			for turn := range tc.replies {
				a.handleTurnCompleted(json.RawMessage(fmt.Sprintf(`{"threadId":"main","turn":{"id":"t%d","status":"completed"}}`, turn)))
				testutil.RequireEventually(t, a.costWork.Idle, "the request of the cost did not end")
			}
			assert.Equal(t, tc.want, sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd))
			want := codexRecordedRequest{Method: codexMethodAccountUsageRead, Params: map[string]any{"threadId": "main"}}
			assert.Equal(t, slices.Repeat([]codexRecordedRequest{want}, len(tc.replies)), requests())
		})
	}
}

func TestAReplyForAThreadThatTheAgentLeftPublishesNoCost(t *testing.T) {
	t.Parallel()
	asked := make(chan func(agenttest.RPCReply), 1)
	a, sink, _ := newCodexAgentForEachRPCRequest(t, func(_ codexRecordedRequest, reply func(agenttest.RPCReply)) { asked <- reply })
	a.threadID = "old"
	a.refreshThreadCost()
	reply := <-asked
	a.Mu.Lock()
	a.threadID = "new"
	a.Mu.Unlock()
	reply(agenttest.RPCReply{Result: json.RawMessage(`{"summary":{},"threadUsage":{"threadId":"old","estimatedUsageCreditsMicros":1,"groups":[],"nativeUsageUsdMicros":50000}}`)})
	testutil.RequireEventually(t, a.costWork.Idle, "the request of the cost did not end")
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd))
}

func writeZstdFile(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	defer func() { _ = enc.Close() }()
	compressed := enc.EncodeAll(data, make([]byte, 0, len(data)))
	require.NoError(t, os.WriteFile(path, compressed, 0o600))
}

func TestCodexScanUsageHistory_JSONLAndZstdWithStateDB(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	sessionsDir := filepath.Join(codexDir, "sessions", "2026", "12", "21")
	require.NoError(t, os.MkdirAll(sessionsDir, 0o755))

	repoDir := testutil.NativeAbsPath("/Users/dev/leapmux")
	rootPath := filepath.Join(sessionsDir, "rollout-2026-12-21T07-00-00-thread-root.jsonl")
	forkPath := filepath.Join(sessionsDir, "rollout-2026-12-21T07-05-00-thread-fork.jsonl")
	childZstPath := filepath.Join(sessionsDir, "rollout-2026-12-21T07-10-00-thread-child.jsonl.zst")

	// Seed read-only state_5.sqlite with rollout_path and cwd metadata.
	db := agenttest.NewFixtureDB(t, filepath.Join(codexDir, "state_5.sqlite"), codexThreadsDDL)
	_, err := db.Exec(
		`INSERT INTO threads (id, rollout_path, cwd, title, archived, updated_at_ms) VALUES (?, ?, ?, ?, 0, ?)`,
		"thread-root", rootPath, repoDir, "Root Session", 1797836400000,
	)
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO threads (id, rollout_path, cwd, title, archived, updated_at_ms) VALUES (?, ?, ?, ?, 0, ?)`,
		"thread-child", childZstPath, repoDir, "Child Session", 1797837000000,
	)
	require.NoError(t, err)

	// Root plain .jsonl rollout (cwd omitted in session_meta so state_5.sqlite supplies it).
	rootContent := "" +
		`{"timestamp":"2026-12-21T07:00:00Z","type":"session_meta","payload":{"id":"thread-root"}}` + "\n" +
		`{"timestamp":"2026-12-21T07:00:01Z","type":"turn_context","payload":{"model":"gpt-5.4"}}` + "\n" +
		`{"timestamp":"2026-12-21T07:00:05Z","type":"raw_response","payload":{"response_id":"resp_shared_1","usage":{"input_tokens":1000,"input_tokens_details":{"cached_tokens":400,"cache_write_tokens":80},"output_tokens":200,"output_tokens_details":{"reasoning_tokens":70}}}}` + "\n"
	require.NoError(t, os.WriteFile(rootPath, []byte(rootContent), 0o600))

	// Forked rollout sharing resp_shared_1 plus one unique response resp_fork_2.
	forkContent := "" +
		`{"timestamp":"2026-12-21T07:05:00Z","type":"session_meta","payload":{"id":"thread-fork","cwd":"/Users/dev/leapmux"}}` + "\n" +
		`{"timestamp":"2026-12-21T07:05:01Z","type":"turn_context","payload":{"model":"gpt-5.4"}}` + "\n" +
		`{"timestamp":"2026-12-21T07:00:05Z","type":"raw_response","payload":{"response_id":"resp_shared_1","usage":{"input_tokens":1000,"input_tokens_details":{"cached_tokens":400,"cache_write_tokens":80},"output_tokens":200,"output_tokens_details":{"reasoning_tokens":70}}}}` + "\n" +
		`{"timestamp":"2026-12-21T07:05:10Z","type":"raw_response","payload":{"response_id":"resp_fork_2","usage":{"input_tokens":300,"cached_input_tokens":100,"output_tokens":90,"reasoning_output_tokens":30}}}` + "\n"
	require.NoError(t, os.WriteFile(forkPath, []byte(forkContent), 0o600))

	// Compressed .jsonl.zst collab subagent rollout.
	childContent := "" +
		`{"timestamp":"2026-12-21T07:10:00Z","type":"session_meta","payload":{"id":"thread-child","source":{"subagent":{"thread_spawn":{"parent_thread_id":"thread-root","agent_role":"reviewer"}}}}}` + "\n" +
		`{"timestamp":"2026-12-21T07:10:02Z","type":"turn_context","payload":{"model":"gpt-5.4-mini"}}` + "\n" +
		`{"timestamp":"2026-12-21T07:10:08Z","type":"event_msg","payload":{"type":"token_count","response_id":"resp_zst_1","info":{"last_token_usage":{"input_tokens":800,"cached_input_tokens":500,"cache_write_input_tokens":40,"output_tokens":120,"reasoning_output_tokens":20}}}}` + "\n"
	writeZstdFile(t, childZstPath, []byte(childContent))

	// Pass 1: full scan.
	var firstPass []agentapi.UsageRecord
	res1, err := (codexProvider{}).ScanUsageHistory(
		context.Background(),
		agentapi.UsageScanQuery{HomeDir: home, Env: map[string]string{}},
		func(r agentapi.UsageRecord) error {
			firstPass = append(firstPass, r)
			return nil
		},
		nil,
	)
	require.NoError(t, err)
	require.Len(t, firstPass, 3, "resp_shared_1 must be deduped across root + fork rollouts")
	require.Len(t, res1.UpdatedCursors, 3)

	byDedup := make(map[string]agentapi.UsageRecord, len(firstPass))
	for _, r := range firstPass {
		byDedup[r.DedupKey] = r
	}

	r1 := byDedup["resp_shared_1"]
	assert.Equal(t, "thread-root", r1.AgentSessionID)
	assert.Equal(t, repoDir, r1.WorkingDir, "cwd filled from state_5.sqlite")
	assert.Equal(t, "gpt-5.4", r1.ModelID)
	assert.Equal(t, int64(600), r1.UncachedInputTokens)
	assert.Equal(t, int64(400), r1.CacheReadTokens)
	assert.Equal(t, int64(80), r1.CacheWriteTokens)
	assert.Equal(t, int64(130), r1.NonReasoningOutputTokens)
	assert.Equal(t, int64(70), r1.ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, r1.CostSource)

	r2 := byDedup["resp_fork_2"]
	assert.Equal(t, "thread-fork", r2.AgentSessionID)
	assert.Equal(t, int64(200), r2.UncachedInputTokens)
	assert.Equal(t, int64(100), r2.CacheReadTokens)
	assert.Equal(t, int64(60), r2.NonReasoningOutputTokens)
	assert.Equal(t, int64(30), r2.ReasoningTokens)

	r3 := byDedup["resp_zst_1"]
	assert.Equal(t, "thread-child", r3.AgentSessionID)
	assert.Equal(t, "thread-root", r3.ParentSessionID)
	assert.Equal(t, "reviewer", r3.SubagentRole)
	assert.Equal(t, repoDir, r3.WorkingDir, "cwd filled from state_5.sqlite for .zst child")
	assert.Equal(t, "gpt-5.4-mini", r3.ModelID)
	assert.Equal(t, int64(300), r3.UncachedInputTokens)
	assert.Equal(t, int64(500), r3.CacheReadTokens)
	assert.Equal(t, int64(40), r3.CacheWriteTokens)
	assert.Equal(t, int64(100), r3.NonReasoningOutputTokens)
	assert.Equal(t, int64(20), r3.ReasoningTokens)

	cursors := make(map[string]agentapi.UsageScanCursor, len(res1.UpdatedCursors))
	for _, c := range res1.UpdatedCursors {
		cursors[c.SourcePath] = c
	}
	zstCursor := cursors[childZstPath]
	assert.Equal(t, int64(3), zstCursor.LastRowID, "tracks uncompressed line count in LastRowID")
	assert.NotEmpty(t, zstCursor.GuardHash)
	assert.NotZero(t, zstCursor.FileMtimeNS)

	// Pass 2: unchanged files (including .zst) must be skipped cleanly.
	var secondPass []agentapi.UsageRecord
	res2, err := (codexProvider{}).ScanUsageHistory(
		context.Background(),
		agentapi.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors},
		func(r agentapi.UsageRecord) error {
			secondPass = append(secondPass, r)
			return nil
		},
		nil,
	)
	require.NoError(t, err)
	assert.Empty(t, secondPass, "unchanged .jsonl and .zst files must emit zero records")
	assert.Empty(t, res2.UpdatedCursors, "unchanged files must return zero cursor updates")

	// Pass 3: append a new response to plain .jsonl and verify incremental resume.
	appended := `{"timestamp":"2026-12-21T07:15:00Z","type":"raw_response","payload":{"response_id":"resp_root_appended","model":"gpt-5.4","usage":{"input_tokens":500,"cached_input_tokens":200,"output_tokens":60,"reasoning_output_tokens":10}}}` + "\n"
	f, err := os.OpenFile(rootPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(appended)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var thirdPass []agentapi.UsageRecord
	res3, err := (codexProvider{}).ScanUsageHistory(
		context.Background(),
		agentapi.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors},
		func(r agentapi.UsageRecord) error {
			thirdPass = append(thirdPass, r)
			return nil
		},
		nil,
	)
	require.NoError(t, err)
	require.Len(t, thirdPass, 1)
	assert.Equal(t, "resp_root_appended", thirdPass[0].DedupKey)
	assert.Equal(t, "thread-root", thirdPass[0].AgentSessionID)
	assert.Equal(t, repoDir, thirdPass[0].WorkingDir)
	assert.Equal(t, int64(300), thirdPass[0].UncachedInputTokens)
	assert.Equal(t, int64(50), thirdPass[0].NonReasoningOutputTokens)
	require.Len(t, res3.UpdatedCursors, 1)
	assert.Equal(t, rootPath, res3.UpdatedCursors[0].SourcePath)
	assert.Equal(t, int64(4), res3.UpdatedCursors[0].LastRowID)

	// Pass 4: update .zst file with a new line and confirm LastRowID & GuardHash advance.
	cursors[rootPath] = res3.UpdatedCursors[0]
	updatedZstContent := childContent +
		`{"timestamp":"2026-12-21T07:16:00Z","type":"raw_response","payload":{"response_id":"resp_zst_2","model":"gpt-5.4-mini","usage":{"input_tokens":100,"cached_input_tokens":20,"output_tokens":30,"reasoning_output_tokens":5}}}` + "\n"
	writeZstdFile(t, childZstPath, []byte(updatedZstContent))
	futureTime := time.Now().Add(2 * time.Second)
	require.NoError(t, os.Chtimes(childZstPath, futureTime, futureTime))

	var fourthPass []agentapi.UsageRecord
	res4, err := (codexProvider{}).ScanUsageHistory(
		context.Background(),
		agentapi.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors},
		func(r agentapi.UsageRecord) error {
			fourthPass = append(fourthPass, r)
			return nil
		},
		nil,
	)
	require.NoError(t, err)
	require.Len(t, res4.UpdatedCursors, 1)
	assert.Equal(t, childZstPath, res4.UpdatedCursors[0].SourcePath)
	assert.Equal(t, int64(4), res4.UpdatedCursors[0].LastRowID)
	assert.NotEqual(t, zstCursor.GuardHash, res4.UpdatedCursors[0].GuardHash)
	foundZst2 := false
	for _, r := range fourthPass {
		if r.DedupKey == "resp_zst_2" {
			foundZst2 = true
			assert.Equal(t, int64(80), r.UncachedInputTokens)
			assert.Equal(t, int64(25), r.NonReasoningOutputTokens)
			assert.Equal(t, int64(5), r.ReasoningTokens)
		}
	}
	assert.True(t, foundZst2, "expected rewritten .zst file to emit resp_zst_2")
}

func TestCodexScanUsageHistory_AbsentSessionsDirIsEmpty(t *testing.T) {
	t.Parallel()

	var records []agentapi.UsageRecord
	res, err := (codexProvider{}).ScanUsageHistory(
		context.Background(),
		agentapi.UsageScanQuery{HomeDir: t.TempDir(), Env: map[string]string{}},
		func(r agentapi.UsageRecord) error {
			records = append(records, r)
			return nil
		},
		nil,
	)
	require.NoError(t, err)
	assert.Empty(t, records)
	assert.Empty(t, res.UpdatedCursors)
}

func TestCodexPassiveRateLimitsMarksCompleteSnapshot(t *testing.T) {
	t.Parallel()

	a, sink, _ := newCodexAgentForRPCRequests(t, func(codexRecordedRequest) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	payload := []byte(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":45,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":22,"windowDurationMins":10080,"resetsAt":1894000000}}}}`)
	a.HandleOutput(payload)

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	require.Len(t, quotas[0].Observations, 2)
	for _, obs := range quotas[0].Observations {
		assert.True(t, obs.CompleteSnapshot, "passive Codex rate-limit envelope must refresh QuotaCollector TTL")
	}
}
