package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newClaudeUsageTestAgent(t *testing.T, sessionID, workingDir string) (*Agent, *agenttest.Sink) {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	clock.Set(time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))
	sink := &agenttest.Sink{}
	sink.UpdateSessionID(sessionID)
	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			Clock: clock,
			Stdin: agenttest.NopStdin(&bytes.Buffer{}),
		}),
		model:      "claude-opus-4-6",
		sessionID:  sessionID,
		workingDir: workingDir,
		sink:       agent.NewProviderServices(sink),
	}
	return a, sink
}

func TestClaudeLiveUsage_DedupMultiBlockThinkingAndResultIsolation(t *testing.T) {
	t.Parallel()

	a, sink := newClaudeUsageTestAgent(t, "sess-live-1", "/repo/app")
	a.recordInitializeAccount(&claudeCodeAccountInfo{
		OrgID:            "org_42",
		AccountID:        "acct_99",
		Email:            "trustin@company.com",
		OrganizationName: "Acme Corp",
		PlanTier:         "max",
		AuthMethod:       "claude.ai",
	})

	accts := sink.UsageAccounts()
	require.Len(t, accts, 1)
	assert.Equal(t, "claude:org:org_42:acct:acct_99", accts[0].IdentityKey)
	assert.Equal(t, "t***@company.com", accts[0].EmailRedacted)
	assert.Equal(t, "Acme Corp", accts[0].DisplayLabel)
	assert.Equal(t, "max", accts[0].PlanTier)
	assert.Equal(t, "claude.ai", accts[0].AuthMode)
	assert.Equal(t, "Acme Corp", accts[0].OrgName)

	// 3 parallel content blocks sharing (msg_1, req_1) with identical usage + thinking_tokens.
	for i, block := range []string{
		`{"type":"thinking","thinking":"plan step"}`,
		`{"type":"text","text":"working on it"}`,
		`{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"a.go"}}`,
	} {
		frame := `{"type":"assistant","session_id":"sess-live-1","uuid":"u-` + string(rune('1'+i)) + `","requestId":"req_1","timestamp":"2026-12-21T10:01:00Z","message":{"id":"msg_1","model":"claude-opus-4-6","role":"assistant","content":[` + block + `],"usage":{"input_tokens":1200,"cache_read_input_tokens":5000,"cache_creation_input_tokens":800,"output_tokens":250,"output_tokens_details":{"thinking_tokens":180}}}}`
		a.HandleOutput([]byte(frame))
	}

	// Synthetic 0-token assistant frame must not emit a synthetic 0-token UsageRecord.
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-live-1","uuid":"u-zero","requestId":"req_zero","message":{"id":"msg_zero","model":"claude-opus-4-6","role":"assistant","content":[{"type":"text","text":"empty"}],"usage":{"input_tokens":0,"output_tokens":0}}}`))

	// Result frame carries total_cost_usd and modelUsage: must broadcast ephemeral
	// total_cost_usd in SessionInfo WITHOUT emitting or double-counting a UsageRecord.
	a.HandleOutput([]byte(`{"type":"result","subtype":"success","session_id":"sess-live-1","uuid":"u-res","total_cost_usd":0.1234,"modelUsage":{"claude-opus-4-6":{"inputTokens":1200,"outputTokens":250,"contextWindow":1000000}}}`))

	records := sink.UsageRecords()
	require.Len(t, records, 1, "3 blocks sharing (msg_1, req_1) must deduplicate to 1 record and result must not double-count")
	rec := records[0]
	assert.Equal(t, "msg_1:req_1", rec.DedupKey)
	assert.Equal(t, "sess-live-1", rec.AgentSessionID)
	assert.Empty(t, rec.ParentSessionID)
	assert.Empty(t, rec.SubagentRole)
	assert.Equal(t, "claude:org:org_42:acct:acct_99", rec.AccountIdentityKey)
	assert.Equal(t, "claude-opus-4-6", rec.ModelID)
	assert.Equal(t, "/repo/app", rec.WorkingDir)
	assert.Equal(t, time.Date(2026, 12, 21, 10, 1, 0, 0, time.UTC), rec.OccurredAt)
	assert.Equal(t, int64(1200), rec.UncachedInputTokens)
	assert.Equal(t, int64(5000), rec.CacheReadTokens)
	assert.Equal(t, int64(800), rec.CacheWriteTokens)
	assert.Equal(t, int64(70), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(180), rec.ReasoningTokens)
	assert.Equal(t, int64(0), rec.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rec.CostSource)

	lastInfo := sink.LastSessionInfo()
	assert.InDelta(t, 0.1234, lastInfo["total_cost_usd"], 1e-9, "result total_cost_usd must stay in ephemeral SessionInfo")
}

func TestClaudeLiveUsage_ThinkingExceedsOutputClampsNonReasoningAtZero(t *testing.T) {
	t.Parallel()

	a, sink := newClaudeUsageTestAgent(t, "sess-clamp", "/repo/app")
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-clamp","uuid":"u-1","requestId":"req_clamp","message":{"id":"msg_clamp","model":"claude-sonnet-4-6","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":100,"output_tokens":50,"output_tokens_details":{"thinking_tokens":80}}}}`))

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	assert.Equal(t, int64(0), records[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(80), records[0].ReasoningTokens)
}

func TestClaudeLiveUsage_SubagentAttributesParentAndRole(t *testing.T) {
	t.Parallel()

	a, sink := newClaudeUsageTestAgent(t, "sess-parent-1", "/repo/app")

	// Parent spawns an Explore subagent via Agent tool_use.
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-parent-1","uuid":"u-parent-1","requestId":"req-p1","message":{"id":"msg-p1","model":"claude-opus-4-6","role":"assistant","content":[{"type":"tool_use","id":"toolu_spawn_1","name":"Agent","input":{"subagent_type":"Explore","description":"inspect auth","prompt":"check auth"}}],"usage":{"input_tokens":500,"output_tokens":40}}}`))

	// Task started links tool_use_id -> task_id.
	a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","session_id":"sess-parent-1","task_id":"task_sub_1","tool_use_id":"toolu_spawn_1","task_type":"local_agent","description":"inspect auth"}`))

	// Child emits 2 parallel assistant blocks sharing (msg-c1, req-c1).
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-parent-1","parent_tool_use_id":"toolu_spawn_1","uuid":"u-c1","requestId":"req-c1","message":{"id":"msg-c1","model":"claude-haiku-4-5","role":"assistant","content":[{"type":"thinking","thinking":"looking"}],"usage":{"input_tokens":300,"cache_read_input_tokens":200,"output_tokens":90,"output_tokens_details":{"thinking_tokens":30}}}}`))
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-parent-1","parent_tool_use_id":"toolu_spawn_1","uuid":"u-c2","requestId":"req-c1","message":{"id":"msg-c1","model":"claude-haiku-4-5","role":"assistant","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":300,"cache_read_input_tokens":200,"output_tokens":90,"output_tokens_details":{"thinking_tokens":30}}}}`))

	// Parent recorded only its own assistant message.
	rootRecs := sink.UsageRecords()
	require.Len(t, rootRecs, 1)
	assert.Equal(t, "msg-p1:req-p1", rootRecs[0].DedupKey)
	assert.Empty(t, rootRecs[0].ParentSessionID)

	// Child sink recorded exactly 1 deduplicated subagent usage record with parent attribution.
	childRecs := sink.Child("child-of-toolu_spawn_1").UsageRecords()
	require.Len(t, childRecs, 1)
	assert.Equal(t, "msg-c1:req-c1", childRecs[0].DedupKey)
	assert.Equal(t, "task_sub_1", childRecs[0].AgentSessionID)
	assert.Equal(t, "sess-parent-1", childRecs[0].ParentSessionID)
	assert.Equal(t, "Explore", childRecs[0].SubagentRole)
	assert.Equal(t, "claude-haiku-4-5", childRecs[0].ModelID)
	assert.Equal(t, int64(300), childRecs[0].UncachedInputTokens)
	assert.Equal(t, int64(200), childRecs[0].CacheReadTokens)
	assert.Equal(t, int64(60), childRecs[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(30), childRecs[0].ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, childRecs[0].CostSource)
}

func TestParseClaudeControlResult_InitializeAccount(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{
		"type":"control_response",
		"response":{
			"subtype":"success",
			"request_id":"init-1",
			"response":{
				"output_style":"concise",
				"account":{
					"email":"alice@example.com",
					"organizationName":"Research Lab",
					"orgId":"org_abc",
					"accountId":"acct_def",
					"planTier":"max_20x",
					"authMethod":"claudeai"
				}
			}
		}
	}`)

	res := parseClaudeControlResult(raw)
	require.True(t, res.Success)
	require.NotNil(t, res.Account)

	info, ok := claudeUsageAccountFromInfo(res.Account)
	require.True(t, ok)
	assert.Equal(t, "claude:org:org_abc:acct:acct_def", info.IdentityKey)
	assert.Equal(t, "a***@example.com", info.EmailRedacted)
	assert.Equal(t, "Research Lab", info.DisplayLabel)
	assert.Equal(t, "max_20x", info.PlanTier)
	assert.Equal(t, "claudeai", info.AuthMode)
	assert.Equal(t, "Research Lab", info.OrgName)
	assert.NotContains(t, info.DisplayLabel, "alice@example.com")
}

func TestClaudeRateLimitEvent_RecordsUsageQuota(t *testing.T) {
	t.Parallel()

	a, sink := newClaudeUsageTestAgent(t, "sess-rl-1", "/repo/app")
	a.recordInitializeAccount(&claudeCodeAccountInfo{
		OrgID:     "org_rl",
		AccountID: "acct_rl",
		Email:     "bob@example.com",
	})

	a.HandleOutput([]byte(`{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"five_hour","status":"allowed_warning","utilization":0.85,"resetsAt":1893456000,"isUsingOverage":false}}`))
	a.HandleOutput([]byte(`{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"seven_day","status":"rejected","utilization":1.0,"resetsAt":1894060800,"isUsingOverage":true,"overageStatus":"allowed"}}`))

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 2)

	assert.Equal(t, "claude:org:org_rl:acct:acct_rl", quotas[0].AccountIdentityKey)
	require.Len(t, quotas[0].Observations, 1)
	obs0 := quotas[0].Observations[0]
	assert.Equal(t, "five_hour", obs0.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, obs0.PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, obs0.SourceProvenance)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, obs0.Status)
	require.NotNil(t, obs0.Utilization)
	assert.InDelta(t, 0.85, *obs0.Utilization, 1e-9)
	require.NotNil(t, obs0.ResetsAt)
	assert.Equal(t, time.Unix(1893456000, 0).UTC(), *obs0.ResetsAt)
	assert.False(t, obs0.IsUsingOverage)
	assert.Equal(t, int64(5*3600), obs0.WindowDurationSecs)

	require.Len(t, quotas[1].Observations, 1)
	obs1 := quotas[1].Observations[0]
	assert.Equal(t, "seven_day", obs1.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, obs1.Status)
	assert.True(t, obs1.IsUsingOverage)
	assert.Equal(t, int64(7*24*3600), obs1.WindowDurationSecs)

	// Assistant turn while overage is active is stamped IsOverage=true.
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-rl-1","uuid":"u-ov-1","requestId":"req_ov_1","timestamp":"2026-12-21T10:02:00Z","message":{"id":"msg_ov_1","model":"claude-opus-4-6","role":"assistant","content":[{"type":"text","text":"overage turn"}],"usage":{"input_tokens":500,"output_tokens":100}}}`))
	records := sink.UsageRecords()
	require.Len(t, records, 1)
	assert.True(t, records[0].IsOverage)

	// Once seven_day clears overage, subsequent assistant turns stamp IsOverage=false.
	a.HandleOutput([]byte(`{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"seven_day","status":"allowed","utilization":0.10,"resetsAt":1894665600,"isUsingOverage":false}}`))
	a.HandleOutput([]byte(`{"type":"assistant","session_id":"sess-rl-1","uuid":"u-ov-2","requestId":"req_ov_2","timestamp":"2026-12-21T10:03:00Z","message":{"id":"msg_ov_2","model":"claude-opus-4-6","role":"assistant","content":[{"type":"text","text":"regular turn"}],"usage":{"input_tokens":400,"output_tokens":80}}}`))
	records = sink.UsageRecords()
	require.Len(t, records, 2)
	assert.False(t, records[1].IsOverage)
}

func TestClaudeRefreshUsageQuota_GetUsageRPC(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	clock.Set(now)

	sink := &agenttest.Sink{}
	var a *Agent
	stdin := agenttest.NopStdin(agenttest.WriterFunc(func(line []byte) (int, error) {
		var req struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if json.Unmarshal(line, &req) != nil || req.Request.Subtype != "get_usage" {
			return len(line), nil
		}
		reply := `{
			"type":"control_response",
			"response":{
				"subtype":"success",
				"request_id":"` + req.RequestID + `",
				"response":{
					"schema_version":"get_usage_detached_v1",
					"five_hour":{"utilization":74.0,"resets_at":"2026-12-21T14:00:00Z"},
					"seven_day":{"utilization":38.5,"resets_at":"2026-12-28T00:00:00Z"},
					"seven_day_sonnet":{"utilization":88.0,"resets_at":"2026-12-28T00:00:00Z"},
					"extra_usage":{"is_enabled":true,"monthly_limit":5000,"used_credits":1250,"utilization":25.0,"currency":"USD"},
					"spend_cap":{"used_usd":12.50,"monthly_limit_usd":100.0,"currency":"USD","resets_on":"2027-01-01"}
				}
			}
		}`
		go a.controlReplies.Deliver(req.RequestID, json.RawMessage(reply))
		return len(line), nil
	}))

	done := make(chan struct{})
	var closeDone sync.Once
	a = &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			Ctx:         t.Context(),
			Cancel:      func() { closeDone.Do(func() { close(done) }) },
			Clock:       clock,
			Stdin:       stdin,
			ProcessDone: done,
		}),
		sink: agent.NewProviderServices(sink),
	}
	a.setUsageAccount(agent.UsageAccountInfo{
		IdentityKey:  "claude:org:org_1:acct:acct_1",
		DisplayLabel: "Work",
		PlanTier:     "max",
	})

	res, err := a.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.NotNil(t, res.Account)
	assert.Equal(t, "claude:org:org_1:acct:acct_1", res.Account.IdentityKey)

	byBucket := make(map[string]agent.UsageQuotaObservation, len(res.Snapshots))
	for _, snap := range res.Snapshots {
		byBucket[snap.BucketKey] = snap
	}
	require.Len(t, byBucket, 5)

	fh := byBucket["five_hour"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, fh.PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, fh.SourceProvenance)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, fh.Status)
	require.NotNil(t, fh.Utilization)
	assert.InDelta(t, 0.74, *fh.Utilization, 1e-9)
	require.NotNil(t, fh.ResetsAt)
	assert.Equal(t, time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC), *fh.ResetsAt)

	sd := byBucket["seven_day"]
	require.NotNil(t, sd.Utilization)
	assert.InDelta(t, 0.385, *sd.Utilization, 1e-9)

	sds := byBucket["seven_day_sonnet"]
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, sds.Status)
	require.NotNil(t, sds.Utilization)
	assert.InDelta(t, 0.88, *sds.Utilization, 1e-9)

	eu := byBucket["extra_usage"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, eu.PrimitiveKind)
	assert.Equal(t, int64(12_500_000), eu.AmountUsedMicros)
	assert.Equal(t, int64(50_000_000), eu.AmountLimitMicros)
	assert.Equal(t, "USD", eu.AmountCurrency)
	require.NotNil(t, eu.Utilization)
	assert.InDelta(t, 0.25, *eu.Utilization, 1e-9)

	sc := byBucket["spend_cap"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, sc.PrimitiveKind)
	assert.Equal(t, int64(12_500_000), sc.AmountUsedMicros)
	assert.Equal(t, int64(100_000_000), sc.AmountLimitMicros)
	assert.Equal(t, "2027-01-01", sc.ResetsOn)
	require.NotNil(t, sc.Utilization)
	assert.InDelta(t, 0.125, *sc.Utilization, 1e-9)

	// Stopped agent refuses RPC cleanly.
	closeDone.Do(func() { close(done) })
	a.Stop()
	_, err = a.RefreshUsageQuota(t.Context())
	require.Error(t, err)
}

func TestClaudePollUsageQuota_AuthStatusCLI(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}

	writeFakeClaude := func(t *testing.T, body string) launch.Locator {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fake-claude")
		testutil.WriteExecutable(t, path, "#!/bin/sh\n"+body+"\n")
		return launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{Program: path}, launch.Found
		})
	}

	t.Run("authenticated parses canonical account without raw email", func(t *testing.T) {
		t.Parallel()
		loc := writeFakeClaude(t, `printf '%s\n' '{"loggedIn":true,"authMethod":"claude.ai","email":"dev@acme.io","orgId":"org_7","orgName":"Acme","accountId":"acct_8","subscriptionType":"pro"}'`)
		res, err := (claudeProvider{}).PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			RuntimeLocator: &loc,
			Shell:          "/bin/sh",
		})
		require.NoError(t, err)
		require.NotNil(t, res.Account)
		assert.Equal(t, "claude:org:org_7:acct:acct_8", res.Account.IdentityKey)
		assert.Equal(t, "d***@acme.io", res.Account.EmailRedacted)
		assert.Equal(t, "Acme", res.Account.DisplayLabel)
		assert.Equal(t, "pro", res.Account.PlanTier)
		assert.Equal(t, "claude.ai", res.Account.AuthMode)
	})

	t.Run("unauthenticated skips cleanly", func(t *testing.T) {
		t.Parallel()
		loc := writeFakeClaude(t, `printf '%s\n' '{"loggedIn":false,"authMethod":"none"}'`)
		res, err := (claudeProvider{}).PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			RuntimeLocator: &loc,
			Shell:          "/bin/sh",
		})
		require.NoError(t, err)
		assert.Nil(t, res.Account)
		assert.Empty(t, res.Snapshots)
	})

	t.Run("missing binary skips cleanly", func(t *testing.T) {
		t.Parallel()
		loc := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{}, launch.Missing
		})
		res, err := (claudeProvider{}).PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			RuntimeLocator: &loc,
			Shell:          "/bin/sh",
		})
		require.NoError(t, err)
		assert.Nil(t, res.Account)
		assert.Empty(t, res.Snapshots)
	})

	t.Run("nonzero cli exit skips cleanly", func(t *testing.T) {
		t.Parallel()
		loc := writeFakeClaude(t, `exit 1`)
		res, err := (claudeProvider{}).PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			RuntimeLocator: &loc,
			Shell:          "/bin/sh",
		})
		require.NoError(t, err)
		assert.Nil(t, res.Account)
		assert.Empty(t, res.Snapshots)
	})
}

func TestClaudeScanUsageHistory_DedupSubagentOwnerAndIncrementalCursor(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock.Set(now)

	home := t.TempDir()
	workDir := testutil.NativeAbsPath("/Users/dev/project")
	projectDir := filepath.Join(home, ".claude", "projects", mangleClaudePath(workDir))
	rootPath := filepath.Join(projectDir, "sess-root.jsonl")
	subPath := filepath.Join(projectDir, "sess-root", "subagents", "agent-sub1.jsonl")

	rootLines := []string{
		`{"type":"session-owner","sessionId":"sess-root","orgId":"org_scan","accountId":"acct_scan","email":"scanner@company.com","orgName":"Scan Org","planTier":"max"}`,
		`{"type":"user","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","timestamp":"2026-12-21T11:00:00Z","message":{"role":"user","content":"audit code"}}`,
		// 3 content blocks sharing (msg_1, req_1) -> must emit exactly once.
		`{"type":"assistant","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","uuid":"u1","requestId":"req_1","timestamp":"2026-12-21T11:00:05Z","message":{"id":"msg_1","model":"claude-opus-4-6","role":"assistant","content":[{"type":"thinking","thinking":"..."}],"usage":{"input_tokens":1000,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500,"output_tokens":300,"output_tokens_details":{"thinking_tokens":120}}}}`,
		`{"type":"assistant","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","uuid":"u2","requestId":"req_1","timestamp":"2026-12-21T11:00:05Z","message":{"id":"msg_1","model":"claude-opus-4-6","role":"assistant","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":1000,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500,"output_tokens":300,"output_tokens_details":{"thinking_tokens":120}}}}`,
		`{"type":"assistant","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","uuid":"u3","requestId":"req_1","timestamp":"2026-12-21T11:00:05Z","message":{"id":"msg_1","model":"claude-opus-4-6","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}],"usage":{"input_tokens":1000,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500,"output_tokens":300,"output_tokens_details":{"thinking_tokens":120}}}}`,
		// Synthetic 0-token row and result row must be ignored.
		`{"type":"assistant","sessionId":"sess-root","uuid":"u-syn","isSynthetic":true,"message":{"id":"msg_syn","model":"claude-opus-4-6","usage":{"input_tokens":10,"output_tokens":5}}}`,
		`{"type":"result","sessionId":"sess-root","total_cost_usd":0.42,"modelUsage":{"claude-opus-4-6":{"inputTokens":1000,"outputTokens":300}}}`,
	}
	subLines := []string{
		`{"type":"assistant","isSidechain":true,"cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","agentId":"agent-sub1","agentType":"Explore","uuid":"su1","requestId":"sreq_1","timestamp":"2026-12-21T11:01:00Z","message":{"id":"smsg_1","model":"claude-haiku-4-5","role":"assistant","content":[{"type":"thinking","thinking":"..."}],"usage":{"input_tokens":400,"cache_read_input_tokens":100,"output_tokens":150,"output_tokens_details":{"thinking_tokens":50}}}}`,
		`{"type":"assistant","isSidechain":true,"cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","agentId":"agent-sub1","agentType":"Explore","uuid":"su2","requestId":"sreq_1","timestamp":"2026-12-21T11:01:00Z","message":{"id":"smsg_1","model":"claude-haiku-4-5","role":"assistant","content":[{"type":"text","text":"found"}],"usage":{"input_tokens":400,"cache_read_input_tokens":100,"output_tokens":150,"output_tokens_details":{"thinking_tokens":50}}}}`,
	}

	agenttest.WriteFixtureFile(t, rootPath, strings.Join(rootLines, "\n")+"\n")
	agenttest.WriteFixtureFile(t, subPath, strings.Join(subLines, "\n")+"\n")

	runScan := func(cursors map[string]agent.UsageScanCursor) ([]agent.UsageRecord, []agent.UsageAccountInfo, agent.UsageScanResult) {
		var recs []agent.UsageRecord
		var accts []agent.UsageAccountInfo
		res, err := (claudeProvider{}).ScanUsageHistory(
			context.Background(),
			agent.UsageScanQuery{
				HomeDir: home,
				Env:     map[string]string{},
				Cursors: cursors,
				Clock:   clock,
			},
			func(r agent.UsageRecord) error {
				recs = append(recs, r)
				return nil
			},
			func(a agent.UsageAccountInfo) error {
				accts = append(accts, a)
				return nil
			},
		)
		require.NoError(t, err)
		return recs, accts, res
	}

	// Pass 1: initial full scan.
	recs1, accts1, res1 := runScan(nil)
	require.Len(t, accts1, 1)
	assert.Equal(t, "claude:org:org_scan:acct:acct_scan", accts1[0].IdentityKey)
	assert.Equal(t, "s***@company.com", accts1[0].EmailRedacted)
	assert.Equal(t, "Scan Org", accts1[0].DisplayLabel)

	require.Len(t, recs1, 2)
	assert.Equal(t, "msg_1:req_1", recs1[0].DedupKey)
	assert.Equal(t, "sess-root", recs1[0].AgentSessionID)
	assert.Empty(t, recs1[0].ParentSessionID)
	assert.Equal(t, "claude:org:org_scan:acct:acct_scan", recs1[0].AccountIdentityKey)
	assert.Equal(t, workDir, recs1[0].WorkingDir)
	assert.Equal(t, int64(1000), recs1[0].UncachedInputTokens)
	assert.Equal(t, int64(4000), recs1[0].CacheReadTokens)
	assert.Equal(t, int64(500), recs1[0].CacheWriteTokens)
	assert.Equal(t, int64(180), recs1[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(120), recs1[0].ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, recs1[0].CostSource)

	assert.Equal(t, "smsg_1:sreq_1", recs1[1].DedupKey)
	assert.Equal(t, "agent-sub1", recs1[1].AgentSessionID)
	assert.Equal(t, "sess-root", recs1[1].ParentSessionID)
	assert.Equal(t, "Explore", recs1[1].SubagentRole)
	assert.Equal(t, "claude:org:org_scan:acct:acct_scan", recs1[1].AccountIdentityKey)
	assert.Equal(t, int64(400), recs1[1].UncachedInputTokens)
	assert.Equal(t, int64(100), recs1[1].CacheReadTokens)
	assert.Equal(t, int64(100), recs1[1].NonReasoningOutputTokens)
	assert.Equal(t, int64(50), recs1[1].ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, recs1[1].CostSource)

	cursors := make(map[string]agent.UsageScanCursor, len(res1.UpdatedCursors))
	for _, c := range res1.UpdatedCursors {
		cursors[c.SourcePath] = c
	}
	require.Contains(t, cursors, rootPath)
	require.Contains(t, cursors, subPath)
	assert.NotEmpty(t, cursors[rootPath].GuardHash)
	assert.Positive(t, cursors[rootPath].ByteOffset)

	// Pass 2: unchanged files -> zero records emitted and zero cursor updates.
	recs2, _, res2 := runScan(cursors)
	assert.Empty(t, recs2)
	assert.Empty(t, res2.UpdatedCursors)

	// Pass 3: append one new assistant line to rootPath -> incremental resume reads ONLY new line
	// and preserves session-owner AccountIdentityKey from file head.
	f, err := os.OpenFile(rootPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"assistant","sessionId":"sess-root","uuid":"u4","requestId":"req_2","timestamp":"2026-12-21T11:05:00Z","message":{"id":"msg_2","model":"claude-sonnet-4-6","role":"assistant","content":[{"type":"text","text":"next"}],"usage":{"input_tokens":200,"output_tokens":60}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	recs3, _, res3 := runScan(cursors)
	require.Len(t, recs3, 1, "incremental append must emit only the newly appended message")
	assert.Equal(t, "msg_2:req_2", recs3[0].DedupKey)
	assert.Equal(t, "claude:org:org_scan:acct:acct_scan", recs3[0].AccountIdentityKey)
	assert.Equal(t, workDir, recs3[0].WorkingDir)
	assert.Equal(t, int64(200), recs3[0].UncachedInputTokens)
	assert.Equal(t, int64(60), recs3[0].NonReasoningOutputTokens)
	for _, c := range res3.UpdatedCursors {
		cursors[c.SourcePath] = c
	}

	// Pass 3b: append a new assistant line (without cwd) to subPath while rootPath is unchanged ->
	// subagent incremental scan must still inherit parent's session-owner account and workingDir.
	sf, err := os.OpenFile(subPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = sf.WriteString(`{"type":"assistant","isSidechain":true,"sessionId":"sess-root","agentId":"agent-sub1","uuid":"su3","requestId":"sreq_2","timestamp":"2026-12-21T11:06:00Z","message":{"id":"smsg_2","model":"claude-haiku-4-5","role":"assistant","content":[{"type":"text","text":"follow-up"}],"usage":{"input_tokens":150,"output_tokens":45}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, sf.Close())

	recs3b, accts3b, res3b := runScan(cursors)
	require.Len(t, recs3b, 1, "incremental subagent append must emit only the newly appended subagent message")
	assert.Equal(t, "smsg_2:sreq_2", recs3b[0].DedupKey)
	assert.Equal(t, "agent-sub1", recs3b[0].AgentSessionID)
	assert.Equal(t, "sess-root", recs3b[0].ParentSessionID)
	assert.Equal(t, "claude:org:org_scan:acct:acct_scan", recs3b[0].AccountIdentityKey)
	assert.Equal(t, workDir, recs3b[0].WorkingDir)
	require.Len(t, accts3b, 1)
	assert.Equal(t, "claude:org:org_scan:acct:acct_scan", accts3b[0].IdentityKey)
	for _, c := range res3b.UpdatedCursors {
		cursors[c.SourcePath] = c
	}

	// Pass 4: truncate and rewrite rootPath -> guard hash / size mismatch resets offset to 0.
	rewritten := `{"type":"assistant","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-root","uuid":"u-rew","requestId":"req_3","timestamp":"2026-12-21T11:10:00Z","message":{"id":"msg_3","model":"claude-opus-4-6","role":"assistant","content":[{"type":"text","text":"fresh"}],"usage":{"input_tokens":77,"output_tokens":33}}}` + "\n"
	require.NoError(t, os.WriteFile(rootPath, []byte(rewritten), 0o600))

	recs4, _, res4 := runScan(cursors)
	require.Len(t, recs4, 1, "truncation/rewrite must reset cursor to 0 and ingest rewritten file")
	assert.Equal(t, "msg_3:req_3", recs4[0].DedupKey)
	assert.Equal(t, int64(77), recs4[0].UncachedInputTokens)
	assert.Equal(t, int64(33), recs4[0].NonReasoningOutputTokens)
	require.Len(t, res4.UpdatedCursors, 1)
	assert.Equal(t, int64(len(rewritten)), res4.UpdatedCursors[0].ByteOffset)
}

func TestClaudeUsageDedupKey_Fallbacks(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "msg_1:req_1", claudeUsageDedupKey("sess-1", "msg_1", "req_1", "uuid-1"))
	assert.Equal(t, "sess-1:msg_1", claudeUsageDedupKey("sess-1", "msg_1", "", "uuid-1"))
	assert.Equal(t, "uuid-1", claudeUsageDedupKey("sess-1", "", "", "uuid-1"))
	assert.Equal(t, "msg_1", claudeUsageDedupKey("", "msg_1", "", ""))
	assert.Empty(t, claudeUsageDedupKey("sess-1", "", "", ""))
}

func TestClaudeScanUsageHistory_MonotonicMultiBlockUpdateIfHigher(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	workDir := filepath.Join(home, "proj")
	require.NoError(t, os.MkdirAll(workDir, 0o755))
	projDir := filepath.Join(home, ".claude", "projects", "proj-stream")
	require.NoError(t, os.MkdirAll(projDir, 0o755))

	// Two streaming assistant blocks for the same (message.id, requestId) where the second
	// carries the final higher output_tokens.
	lines := strings.Join([]string{
		`{"type":"assistant","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-stream","uuid":"u1","requestId":"req-stream","timestamp":"2026-12-21T10:00:00Z","message":{"id":"msg-stream","model":"claude-opus-4-6","role":"assistant","content":[{"type":"thinking","thinking":"..."}],"usage":{"input_tokens":100,"output_tokens":12}}}`,
		`{"type":"assistant","cwd":` + agenttest.JSONString(workDir) + `,"sessionId":"sess-stream","uuid":"u2","requestId":"req-stream","timestamp":"2026-12-21T10:00:01Z","message":{"id":"msg-stream","model":"claude-opus-4-6","role":"assistant","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":100,"output_tokens":340}}}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "sess-stream.jsonl"), []byte(lines), 0o600))

	var recs []agent.UsageRecord
	_, err := (claudeProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Clock:   testutil.NewQuartzMock(t),
	}, func(r agent.UsageRecord) error {
		recs = append(recs, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, recs, 2)
	assert.Equal(t, "msg-stream:req-stream", recs[0].DedupKey)
	assert.Equal(t, int64(12), recs[0].NonReasoningOutputTokens)
	assert.True(t, recs[0].UpdateIfHigher)
	assert.Equal(t, "msg-stream:req-stream", recs[1].DedupKey)
	assert.Equal(t, int64(340), recs[1].NonReasoningOutputTokens)
	assert.True(t, recs[1].UpdateIfHigher)
}
