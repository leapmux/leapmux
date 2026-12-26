package commandcode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestCommandCodeLiveModelRequestEndAndRunEndUsage(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.Mu.Lock()
	a.sessionID = "cc-sess-1"
	a.model = "claude-sonnet-4-6"
	a.workingDir = "/repo/cc"
	a.Mu.Unlock()
	a.startTurn("turn-1")

	feedEvent(t, a, map[string]any{
		"type":       contracts.CommandCodeEventModelRequestEnd,
		"entryId":    "entry-101",
		"durationMs": 920,
		"usage": map[string]any{
			"inputTokens":      1500,
			"cacheReadTokens":  4000,
			"cacheWriteTokens": 600,
			"outputTokens":     350,
			"reasoningTokens":  220,
			"model":            "claude-opus-4-7",
			"effort":           "high",
		},
	})

	// Unkeyed run_end after model_request_end in the same turn must not double-count.
	feedEvent(t, a, map[string]any{
		"type": contracts.CommandCodeEventRunEnd,
		"result": map[string]any{
			"usage": map[string]any{
				"inputTokens":  1500,
				"outputTokens": 350,
			},
		},
	})

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, "cc-sess-1:entry-101", rec.DedupKey)
	assert.Equal(t, "cc-sess-1", rec.AgentSessionID)
	assert.Empty(t, rec.ParentSessionID)
	assert.Equal(t, "claude-opus-4-7", rec.ModelID)
	assert.Equal(t, "/repo/cc", rec.WorkingDir)
	assert.Equal(t, int64(1500), rec.UncachedInputTokens, "inputTokens is cache-exclusive")
	assert.Equal(t, int64(4000), rec.CacheReadTokens)
	assert.Equal(t, int64(600), rec.CacheWriteTokens)
	assert.Equal(t, int64(350), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(220), rec.ReasoningTokens)
	assert.Equal(t, int64(920), rec.LatencyMS)

	// Standalone run_end on a new turn (without prior model_request_end) records usage.
	a.startTurn("turn-2")
	feedEvent(t, a, map[string]any{
		"type": contracts.CommandCodeEventRunEnd,
		"result": map[string]any{
			"entryId": "run-entry-2",
			"model":   "gpt-5.4",
			"usage": map[string]any{
				"inputTokens":     800,
				"outputTokens":    120,
				"reasoningTokens": 80,
			},
		},
	})
	records = sink.UsageRecords()
	require.Len(t, records, 2)
	assert.Equal(t, "cc-sess-1:run-entry-2", records[1].DedupKey)
	assert.Equal(t, "gpt-5.4", records[1].ModelID)
	assert.Equal(t, int64(800), records[1].UncachedInputTokens)
	assert.Equal(t, int64(120), records[1].NonReasoningOutputTokens)
	assert.Equal(t, int64(80), records[1].ReasoningTokens)
}

func TestCommandCodeSubagentStopRecordsChildUsage(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.Mu.Lock()
	a.sessionID = "cc-root-1"
	a.model = "claude-sonnet-4-6"
	a.workingDir = "/repo/cc"
	a.Mu.Unlock()

	// Foreground subagent with structured usage.
	feedEvent(t, a, map[string]any{
		"type":       contracts.CommandCodeEventToolQueued,
		"toolCallId": "spawn-fg",
		"toolName":   contracts.CommandCodeToolAgent,
		"input":      map[string]any{"prompt": "Audit SQL", "description": "SQL Audit"},
	})
	feedEvent(t, a, map[string]any{
		"type":         contracts.CommandCodeEventSubagentStart,
		"toolCallId":   "spawn-fg",
		"subagentType": "research",
		"background":   false,
	})
	feedEvent(t, a, map[string]any{
		"type":       contracts.CommandCodeEventSubagentStop,
		"toolCallId": "spawn-fg",
		"status":     "completed",
		"usage": map[string]any{
			"inputTokens":      400,
			"cacheReadTokens":  1200,
			"cacheWriteTokens": 100,
			"outputTokens":     90,
			"reasoningTokens":  50,
			"model":            "claude-haiku-4-5-20251001",
		},
	})

	// Subagent stop with scalar tokensUsed and no prior child state.
	feedEvent(t, a, map[string]any{
		"type":         contracts.CommandCodeEventSubagentStop,
		"toolCallId":   "spawn-scalar",
		"subagentType": "explorer",
		"tokensUsed":   3200,
	})

	records := sink.UsageRecords()
	require.Len(t, records, 2)

	fg := records[0]
	assert.Equal(t, "cc-root-1:spawn-fg", fg.DedupKey)
	assert.Equal(t, "cc-root-1", fg.ParentSessionID)
	assert.Equal(t, "research", fg.SubagentRole)
	assert.Equal(t, "claude-haiku-4-5-20251001", fg.ModelID)
	assert.Equal(t, int64(400), fg.UncachedInputTokens)
	assert.Equal(t, int64(1200), fg.CacheReadTokens)
	assert.Equal(t, int64(100), fg.CacheWriteTokens)
	assert.Equal(t, int64(90), fg.NonReasoningOutputTokens)
	assert.Equal(t, int64(50), fg.ReasoningTokens)

	sc := records[1]
	assert.Equal(t, "cc-root-1:spawn-scalar", sc.DedupKey)
	assert.Equal(t, "cc-root-1", sc.ParentSessionID)
	assert.Equal(t, "explorer", sc.SubagentRole)
	assert.Equal(t, int64(3200), sc.TotalTokens())
}

func TestCommandCodePollUsageQuotaHTTPAndBYOK(t *testing.T) {
	t.Parallel()

	// PollUsageQuota sends its two requests at the same time, and the server
	// handles each one in a goroutine of its own.
	var mu sync.Mutex
	var authHeaders []string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		paths = append(paths, r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/whoami":
			assert.Equal(t, "1", r.URL.Query().Get("limits"))
			_, _ = w.Write([]byte(`{
				"userId":"u-99",
				"userName":"devuser",
				"email":"dev@company.com",
				"planTier":"pro",
				"windowLimits":{
					"5h":{"utilization":0.62,"resetsAt":"2026-12-21T12:00:00Z"},
					"weekly":{"percent":45,"resetsAt":"2026-12-26T00:00:00Z"},
					"daily":{"used":80,"limit":100}
				}
			}`))
		case "/v1/billing/credits":
			_, _ = w.Write([]byte(`{
				"currency":"USD",
				"pools":[
					{"id":"included","name":"Included Credits","used":12.5,"limit":50.0,"currency":"USD"},
					{"id":"topup","name":"Top-Up Credits","balance":25.0,"currency":"USD"}
				],
				"moatSavingsUsd":18.75
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".commandcode"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{
		"userId":"u-99",
		"userName":"devuser",
		"accessToken":"secret-bearer-token"
	}`), 0o600))

	q := agent.StoredSessionQuery{
		HomeDir: home,
		Getenv: func(key string) string {
			if key == "COMMANDCODE_API_BASE_URL" {
				return srv.URL
			}
			return ""
		},
	}

	res, err := (commandcodeProvider{}).PollUsageQuota(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, []string{"Bearer secret-bearer-token", "Bearer secret-bearer-token"}, authHeaders)
	assert.ElementsMatch(t, []string{"/v1/whoami?limits=1", "/v1/billing/credits"}, paths)

	require.NotNil(t, res.Account)
	assert.Equal(t, "commandcode:u-99", res.Account.IdentityKey)
	assert.Equal(t, "devuser", res.Account.DisplayLabel)
	assert.Equal(t, "d***@company.com", res.Account.EmailRedacted)
	assert.Equal(t, "pro", res.Account.PlanTier)
	assert.NotContains(t, res.Account.DisplayLabel, "secret-bearer-token")

	byKey := map[string]agent.UsageQuotaObservation{}
	for _, obs := range res.Snapshots {
		byKey[obs.BucketKey] = obs
	}
	require.Contains(t, byKey, "5h")
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, byKey["5h"].PrimitiveKind)
	require.NotNil(t, byKey["5h"].Utilization)
	assert.InDelta(t, 0.62, *byKey["5h"].Utilization, 1e-9)
	assert.Equal(t, int64(5*3600), byKey["5h"].WindowDurationSecs)
	require.NotNil(t, byKey["5h"].ResetsAt)

	require.Contains(t, byKey, "weekly")
	require.NotNil(t, byKey["weekly"].Utilization)
	assert.InDelta(t, 0.45, *byKey["weekly"].Utilization, 1e-9)
	assert.Equal(t, int64(7*24*3600), byKey["weekly"].WindowDurationSecs)

	require.Contains(t, byKey, "daily")
	require.NotNil(t, byKey["daily"].Utilization)
	assert.InDelta(t, 0.80, *byKey["daily"].Utilization, 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, byKey["daily"].Status)

	require.Contains(t, byKey, "credit_pool:included")
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, byKey["credit_pool:included"].PrimitiveKind)
	assert.Equal(t, int64(12_500_000), byKey["credit_pool:included"].AmountUsedMicros)
	assert.Equal(t, int64(50_000_000), byKey["credit_pool:included"].AmountLimitMicros)

	require.Contains(t, byKey, "credit_pool:topup")
	assert.Equal(t, int64(0), byKey["credit_pool:topup"].AmountLimitMicros)
	require.NotNil(t, byKey["credit_pool:topup"].AmountRemainingMicros)
	assert.Equal(t, int64(25_000_000), *byKey["credit_pool:topup"].AmountRemainingMicros)

	require.Contains(t, byKey, "moat_savings")
	assert.Equal(t, int64(0), byKey["moat_savings"].AmountLimitMicros)
	require.NotNil(t, byKey["moat_savings"].AmountRemainingMicros)
	assert.Equal(t, int64(18_750_000), *byKey["moat_savings"].AmountRemainingMicros)
	assert.Equal(t, "USD", byKey["moat_savings"].AmountCurrency)

	// BYOK without hosted token returns BYOK account without calling HTTP.
	byokHome := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(byokHome, ".commandcode"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(byokHome, ".commandcode", "auth.json"), []byte(`{
		"userId":"u-byok",
		"userName":"localdev",
		"byok":true
	}`), 0o600))
	byokRes, err := (commandcodeProvider{}).PollUsageQuota(context.Background(), agent.StoredSessionQuery{
		HomeDir: byokHome,
		Getenv:  func(string) string { return "http://127.0.0.1:1" },
	})
	require.NoError(t, err)
	require.NotNil(t, byokRes.Account)
	assert.Equal(t, "byok", byokRes.Account.AuthMode)
	assert.Empty(t, byokRes.Snapshots)
}

func TestCommandCodePollUsageQuotaHonorsRetryAfter(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".commandcode"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"userId":"u1","accessToken":"tok"}`), 0o600))

	before := time.Now().UTC()
	res, err := (commandcodeProvider{}).PollUsageQuota(context.Background(), agent.StoredSessionQuery{
		HomeDir: home,
		Getenv: func(key string) string {
			if key == "COMMANDCODE_API_BASE_URL" {
				return srv.URL
			}
			return ""
		},
	})
	require.Error(t, err)
	assert.True(t, res.RetryAfter.After(before.Add(100*time.Second)))
}

func TestCommandCodeScanUsageHistorySkipsCheckpointsAndIsIncremental(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".commandcode"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"userId":"u-scan","userName":"scanner"}`), 0o600))

	projectDir := filepath.Join(home, ".commandcode", "projects", "proj-1")
	require.NoError(t, os.MkdirAll(projectDir, 0o700))

	sessionFile := filepath.Join(projectDir, "sess-1.jsonl")
	checkpointFile := filepath.Join(projectDir, "sess-1.checkpoints.jsonl")

	sessionContent := `{"type":"session","version":3,"id":"sess-1","cwd":"/work/app"}` + "\n" +
		`{"type":"message","id":"e1","timestamp":"2026-12-20T09:00:00Z","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"inputTokens":1000,"cacheReadTokens":3000,"cacheWriteTokens":200,"outputTokens":400,"reasoningTokens":100}}}` + "\n" +
		`{"type":"subagent_stop","toolCallId":"sub-1","subagentType":"code-review","timestamp":"2026-12-20T09:01:00Z","usage":{"inputTokens":250,"outputTokens":80,"model":"claude-haiku-4-5-20251001"}}` + "\n"
	require.NoError(t, os.WriteFile(sessionFile, []byte(sessionContent), 0o600))

	// Checkpoint file MUST be completely skipped even if it looks like assistant usage!
	checkpointContent := `{"type":"session","version":3,"id":"sess-1","cwd":"/work/app"}` + "\n" +
		`{"type":"message","id":"cp-1","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"inputTokens":999999,"outputTokens":999999}}}` + "\n"
	require.NoError(t, os.WriteFile(checkpointFile, []byte(checkpointContent), 0o600))

	query := agent.UsageScanQuery{
		HomeDir: home,
		Cursors: map[string]agent.UsageScanCursor{},
	}

	var emitted []agent.UsageRecord
	var accounts []agent.UsageAccountInfo
	res, err := (commandcodeProvider{}).ScanUsageHistory(
		context.Background(),
		query,
		func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		},
		func(acct agent.UsageAccountInfo) error {
			accounts = append(accounts, acct)
			return nil
		},
	)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	assert.Equal(t, "commandcode:u-scan", accounts[0].IdentityKey)
	require.Len(t, emitted, 2, "checkpoint file must be skipped")
	require.Len(t, res.UpdatedCursors, 1)
	assert.Equal(t, sessionFile, res.UpdatedCursors[0].SourcePath)

	assert.Equal(t, "sess-1:e1", emitted[0].DedupKey)
	assert.Equal(t, "commandcode:u-scan", emitted[0].AccountIdentityKey)
	assert.Equal(t, "/work/app", emitted[0].WorkingDir)
	assert.Equal(t, int64(1000), emitted[0].UncachedInputTokens)
	assert.Equal(t, int64(3000), emitted[0].CacheReadTokens)
	assert.Equal(t, int64(200), emitted[0].CacheWriteTokens)
	assert.Equal(t, int64(400), emitted[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(100), emitted[0].ReasoningTokens)

	assert.Equal(t, "sess-1:sub-1", emitted[1].DedupKey)
	assert.Equal(t, "sess-1", emitted[1].ParentSessionID)
	assert.Equal(t, "code-review", emitted[1].SubagentRole)

	// Re-scan with saved cursor -> nothing emitted.
	query.Cursors[sessionFile] = res.UpdatedCursors[0]
	emitted = nil
	res2, err := (commandcodeProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, emitted)
	assert.Empty(t, res2.UpdatedCursors)

	// Append a new message -> only appended message emitted with header sessionID and cwd intact.
	f, err := os.OpenFile(sessionFile, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"message","id":"e2","timestamp":"2026-12-20T09:05:00Z","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"inputTokens":50,"outputTokens":25}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	_, err = (commandcodeProvider{}).ScanUsageHistory(context.Background(), query, func(rec agent.UsageRecord) error {
		emitted = append(emitted, rec)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-1:e2", emitted[0].DedupKey)
	assert.Equal(t, "/work/app", emitted[0].WorkingDir)
	assert.Equal(t, int64(50), emitted[0].UncachedInputTokens)
}
