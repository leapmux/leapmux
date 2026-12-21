package opencode

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

const openCodeUsageScanTestDDL = `
CREATE TABLE session_v2 (
	id TEXT PRIMARY KEY,
	project_id TEXT,
	parent_id TEXT,
	directory TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	agent TEXT NOT NULL DEFAULT '',
	workspace_id TEXT NOT NULL DEFAULT '',
	time_created INTEGER NOT NULL DEFAULT 0,
	time_updated INTEGER,
	time_archived INTEGER
);
CREATE TABLE session_message (
	id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	type TEXT NOT NULL DEFAULT '',
	time_created INTEGER NOT NULL DEFAULT 0,
	data TEXT NOT NULL
);
CREATE TABLE credential (
	id TEXT PRIMARY KEY,
	provider_id TEXT NOT NULL DEFAULT '',
	type TEXT NOT NULL DEFAULT '',
	label TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	plan_tier TEXT NOT NULL DEFAULT '',
	org_name TEXT NOT NULL DEFAULT '',
	secret TEXT NOT NULL DEFAULT '',
	data TEXT NOT NULL DEFAULT ''
);`

func usageStepEvent(t *testing.T, id, kind string, createdMS float64, data any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": id, "created": createdMS, "type": kind, "data": data})
	require.NoError(t, err)
	return raw
}

func TestOpenCodeLiveUsage_DisjointBucketsForRootAndChildWhileKeepingContextUsageUnchanged(t *testing.T) {
	t.Parallel()

	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/ses_child":
			_, _ = w.Write([]byte(`{"data":{"id":"ses_child","parentID":"ses_1","agent":"explore","title":"Subagent","location":{"directory":"/work"}}}`))
		case "/api/session/ses_1/message":
			_, _ = w.Write([]byte(`{"data":[{"id":"msg_spawn","type":"assistant","content":[{"type":"tool","id":"call_sub","name":"subagent","state":{"input":{},"metadata":{"sessionID":"ses_child"}}}]}],"cursor":{}}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	a, sink := assemblyAgent(t, rpc)
	other := a.root.catalog.models[1]

	// Root step with credentialID, output=40, reasoning=6, cost=0.015.
	require.NoError(t, a.acceptNativeEvent(t.Context(), usageStepEvent(t, "evt_start_1", contracts.OpenCodeNativeEventStepStarted, 1700000001000, map[string]any{
		"sessionID":          "ses_1",
		"assistantMessageID": "msg_1",
		"credentialID":       "cred_anthropic_1",
		"model":              map[string]any{"providerID": other.ProviderID, "id": other.ID},
	})))
	require.NoError(t, a.acceptNativeEvent(t.Context(), usageStepEvent(t, "evt_end_1", contracts.OpenCodeNativeEventStepEnded, 1700000002000, map[string]any{
		"sessionID":          "ses_1",
		"assistantMessageID": "msg_1",
		"cost":               0.015,
		"tokens":             map[string]any{"input": 12000, "output": 40, "reasoning": 6, "cache": map[string]any{"read": 100, "write": 200}},
	})))

	// Ephemeral chat ContextUsage MUST keep output + reasoning = 46 unchanged.
	ctxUsageRaw, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	ctxUsage := ctxUsageRaw.(map[string]any)
	assert.Equal(t, int64(12000), ctxUsage[contracts.ContextUsageFieldInputTokens])
	assert.Equal(t, int64(46), ctxUsage[contracts.ContextUsageFieldOutputTokens])
	assert.Equal(t, int64(100), ctxUsage[contracts.ContextUsageFieldCacheReadInputTokens])
	assert.Equal(t, int64(200), ctxUsage[contracts.ContextUsageFieldCacheCreationInputTokens])

	// Durable RecordUsage MUST keep output=40 and reasoning=6 disjoint.
	rootRecords := sink.UsageRecords()
	require.Len(t, rootRecords, 1)
	rec := rootRecords[0]
	assert.Equal(t, "ses_1:msg_1", rec.DedupKey)
	assert.Equal(t, "ses_1", rec.AgentSessionID)
	assert.Empty(t, rec.ParentSessionID)
	assert.Equal(t, "opencode:cred:cred_anthropic_1", rec.AccountIdentityKey)
	assert.Equal(t, openCodeModelKey(openCodeModelRef{ProviderID: other.ProviderID, ID: other.ID}), rec.ModelID)
	assert.Equal(t, int64(12000), rec.UncachedInputTokens)
	assert.Equal(t, int64(100), rec.CacheReadTokens)
	assert.Equal(t, int64(200), rec.CacheWriteTokens)
	assert.Equal(t, int64(40), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(6), rec.ReasoningTokens)
	assert.Equal(t, int64(15000), rec.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rec.CostSource)

	// Step with workspace.{id,name} and no credentialID records workspace account and identity key.
	require.NoError(t, a.acceptNativeEvent(t.Context(), usageStepEvent(t, "evt_end_2", contracts.OpenCodeNativeEventStepEnded, 1700000003000, map[string]any{
		"sessionID":          "ses_1",
		"assistantMessageID": "msg_2",
		"cost":               0,
		"workspace":          map[string]any{"id": "wrk_team", "name": "Team Workspace"},
		"tokens":             map[string]any{"input": 500, "output": 20, "reasoning": 10, "cache": map[string]any{"read": 0, "write": 0}},
	})))
	rootRecords = sink.UsageRecords()
	require.Len(t, rootRecords, 2)
	assert.Equal(t, "ses_1:msg_2", rootRecords[1].DedupKey)
	assert.Equal(t, "opencode:workspace:wrk_team", rootRecords[1].AccountIdentityKey)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rootRecords[1].CostSource)
	accts := sink.UsageAccounts()
	require.Len(t, accts, 1)
	assert.Equal(t, "opencode:workspace:wrk_team", accts[0].IdentityKey)
	assert.Equal(t, "Team Workspace", accts[0].DisplayLabel)

	// Zero-token, zero-cost step must not emit a synthetic durable UsageRecord.
	require.NoError(t, a.acceptNativeEvent(t.Context(), usageStepEvent(t, "evt_end_zero", contracts.OpenCodeNativeEventStepEnded, 1700000004000, map[string]any{
		"sessionID":          "ses_1",
		"assistantMessageID": "msg_zero",
		"cost":               0,
		"tokens":             map[string]any{"input": 0, "output": 0, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}},
	})))
	assert.Len(t, sink.UsageRecords(), 2)

	// Child subagent step emits durable RecordUsage with ParentSessionID and SubagentRole.
	require.NoError(t, a.acceptNativeEvent(t.Context(), usageStepEvent(t, "evt_end_child", contracts.OpenCodeNativeEventStepEnded, 1700000005000, map[string]any{
		"sessionID":          "ses_child",
		"assistantMessageID": "msg_c1",
		"credentialID":       "cred_sub",
		"cost":               0.005,
		"tokens":             map[string]any{"input": 300, "output": 25, "reasoning": 5, "cache": map[string]any{"read": 50, "write": 0}},
	})))
	a.Mu.Lock()
	childRun := a.runs["ses_child"]
	a.Mu.Unlock()
	require.NotNil(t, childRun)
	childSink := sink.Child(childRun.childAgentID)
	require.NotNil(t, childSink)
	childRecords := childSink.UsageRecords()
	require.Len(t, childRecords, 1)
	assert.Equal(t, "ses_child:msg_c1", childRecords[0].DedupKey)
	assert.Equal(t, "ses_child", childRecords[0].AgentSessionID)
	assert.Equal(t, "ses_1", childRecords[0].ParentSessionID)
	assert.Equal(t, "explore", childRecords[0].SubagentRole)
	assert.Equal(t, "opencode:cred:cred_sub", childRecords[0].AccountIdentityKey)
	assert.Equal(t, int64(25), childRecords[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(5), childRecords[0].ReasoningTokens)
	assert.Equal(t, int64(5000), childRecords[0].CostUSDMicros)
}

func TestOpenCodeRefreshUsage_RecordsGoRollingWindowsBudgetsAndWorkspace(t *testing.T) {
	t.Parallel()

	const combinedUsage = `{"data":{` +
		`"workspace":{"id":"wrk_1","name":"Personal","usageURL":"https://opencode.ai/console/wrk_1/activity/overview"},` +
		`"go":{` +
		`"rolling":{"percent":42,"limited":false,"resetsAt":1797000000000},` +
		`"weekly":{"percent":90,"limited":false,"resetsAt":1797300000000},` +
		`"monthly":{"percent":100,"limited":true,"resetsAt":1798000000000}},` +
		`"budgets":[` +
		`{"id":"rule_all","limit":50,"spent":12.4,"scope":"each","per":"set","coverage":"all","models":[],"vendors":[],"resetsAt":1798000000000},` +
		`{"id":"rule_zero","limit":0,"spent":0,"scope":"each","per":"set","coverage":"all","models":[],"vendors":[],"resetsAt":1798000000000}` +
		`]}}`

	a, sink := usageTestAgent(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, openCodeUsageLimitsRoute, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(combinedUsage))
	})

	a.refreshUsage()

	accounts := sink.UsageAccounts()
	require.Len(t, accounts, 1)
	assert.Equal(t, "opencode:workspace:wrk_1", accounts[0].IdentityKey)
	assert.Equal(t, "Personal", accounts[0].DisplayLabel)
	assert.Equal(t, "Personal", accounts[0].OrgName)
	assert.Equal(t, "Go", accounts[0].PlanTier)
	assert.Equal(t, "console", accounts[0].AuthMode)

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	assert.Equal(t, "opencode:workspace:wrk_1", quotas[0].AccountIdentityKey)

	byBucket := map[string]agent.UsageQuotaObservation{}
	for _, obs := range quotas[0].Observations {
		byBucket[obs.BucketKey] = obs
	}
	require.Len(t, byBucket, 5)

	rolling := byBucket["opencode-go/rolling"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, rolling.PrimitiveKind)
	assert.Equal(t, contracts.RateLimitTypeFiveHour, rolling.RateLimitType)
	assert.Equal(t, int64(18000), rolling.WindowDurationSecs)
	require.NotNil(t, rolling.Utilization)
	assert.InDelta(t, 0.42, *rolling.Utilization, 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, rolling.Status)

	weekly := byBucket["opencode-go/weekly"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, weekly.PrimitiveKind)
	assert.Equal(t, contracts.RateLimitTypeSevenDay, weekly.RateLimitType)
	assert.Equal(t, int64(604800), weekly.WindowDurationSecs)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, weekly.Status)

	monthly := byBucket["opencode-go/monthly"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, monthly.PrimitiveKind)
	assert.Equal(t, contracts.RateLimitTypeOneMonth, monthly.RateLimitType)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, monthly.Status)

	budget := byBucket["opencode-budget/rule_all"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, budget.PrimitiveKind)
	assert.Equal(t, "USD", budget.AmountCurrency)
	assert.Equal(t, int64(12_400_000), budget.AmountUsedMicros)
	assert.Equal(t, int64(50_000_000), budget.AmountLimitMicros)
	require.NotNil(t, budget.Utilization)
	assert.InDelta(t, 0.248, *budget.Utilization, 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, budget.Status)

	zeroBudget := byBucket["opencode-budget/rule_zero"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, zeroBudget.PrimitiveKind)
	assert.Nil(t, zeroBudget.Utilization)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, zeroBudget.Status)

	// RefreshUsageQuota implements LiveQuotaRefresher and caches workspace ID for subsequent steps.
	pollRes, err := a.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.NotNil(t, pollRes.Account)
	assert.Equal(t, "opencode:workspace:wrk_1", pollRes.Account.IdentityKey)
	assert.Len(t, pollRes.Snapshots, 5)

	// Step without credentialID or inline workspace inherits cached workspace identity key.
	require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, contracts.OpenCodeNativeEventStepEnded, map[string]any{
		"sessionID":          "ses_1",
		"assistantMessageID": "msg_after_quota",
		"tokens":             map[string]any{"input": 100, "output": 10, "reasoning": 2, "cache": map[string]any{"read": 0, "write": 0}},
	})))
	recs := sink.UsageRecords()
	require.Len(t, recs, 1)
	assert.Equal(t, "opencode:workspace:wrk_1", recs[0].AccountIdentityKey)
}

func TestOpenCodeScanUsageHistory_SkipsForkedPrefixCopiesAndDedupesIncrementally(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := agenttest.NewFixtureDB(t, dbPath, openCodeUsageScanTestDDL)

	// Seed credential (including a secret value that must never surface, and raw email that must be redacted).
	_, err := db.Exec(`
		INSERT INTO credential (id, provider_id, type, label, email, plan_tier, org_name, secret)
		VALUES ('cred_1', 'anthropic', 'oauth', 'Work Anthropic', 'alice@example.com', 'Max', 'Acme', 'sk-ant-secret-do-not-leak')`)
	require.NoError(t, err)

	// Seed root session, child subagent session, and forked session.
	_, err = db.Exec(`
		INSERT INTO session_v2 (id, parent_id, directory, title, agent, workspace_id, time_created) VALUES
		('ses_root', NULL, '/repo/app', 'Root session', 'build', 'wrk_1', 1700000000000),
		('ses_child', 'ses_root', '/repo/app', 'Explore subagent', 'explore', 'wrk_1', 1700000005000),
		('ses_fork', NULL, '/repo/app', 'Forked session', 'build', 'wrk_1', 1700000020000)`)
	require.NoError(t, err)

	insertMsg := func(id, sessionID, msgType string, createdMS int64, body map[string]any) {
		t.Helper()
		raw, marshalErr := json.Marshal(body)
		require.NoError(t, marshalErr)
		_, execErr := db.Exec(`INSERT INTO session_message (id, session_id, type, time_created, data) VALUES (?, ?, ?, ?, ?)`,
			id, sessionID, msgType, createdMS, string(raw))
		require.NoError(t, execErr)
	}

	// Root user message (ignored) + root assistant message (emitted).
	insertMsg("msg_u1", "ses_root", "user", 1700000001000, map[string]any{"type": "user", "text": "hi"})
	insertMsg("msg_a1", "ses_root", "assistant", 1700000002000, map[string]any{
		"type":         "assistant",
		"credentialID": "cred_1",
		"model":        map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"cost":         0.042,
		"tokens":       map[string]any{"input": 4000, "output": 300, "reasoning": 120, "cache": map[string]any{"read": 1500, "write": 250}},
		"time":         map[string]any{"created": 1700000002000, "completed": 1700000004200},
	})

	// Child subagent assistant message (emitted with parent_session_id = ses_root).
	insertMsg("msg_c1", "ses_child", "assistant", 1700000006000, map[string]any{
		"type":   "assistant",
		"model":  map[string]any{"providerID": "anthropic", "id": "claude-sonnet-4-6"},
		"tokens": map[string]any{"input": 900, "output": 100, "reasoning": 25, "cache": map[string]any{"read": 400, "write": 0}},
		"time":   map[string]any{"created": 1700000006000, "completed": 1700000007000},
	})

	// Forked session prefix copies (MUST ALL BE SKIPPED):
	// 1. Verbatim duplicate ID copied from ses_root.
	insertMsg("msg_a1", "ses_fork", "assistant", 1700000021000, map[string]any{
		"type":   "assistant",
		"model":  map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"tokens": map[string]any{"input": 4000, "output": 300, "reasoning": 120, "cache": map[string]any{"read": 1500, "write": 250}},
	})
	// 2. Re-keyed copy before msg_fork_notice_.
	insertMsg("msg_copy_before_notice", "ses_fork", "assistant", 1700000021500, map[string]any{
		"type":   "assistant",
		"model":  map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"tokens": map[string]any{"input": 4000, "output": 300, "reasoning": 120, "cache": map[string]any{"read": 1500, "write": 250}},
	})
	insertMsg("msg_fork_notice_ses_fork", "ses_fork", "synthetic", 1700000021600, map[string]any{"type": "synthetic", "text": "forked"})
	// 3. Message with pre-fork timestamp (< session_v2.time_created).
	insertMsg("msg_prefork_ts", "ses_fork", "assistant", 1700000010000, map[string]any{
		"type":   "assistant",
		"model":  map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"tokens": map[string]any{"input": 1000, "output": 50, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}},
	})

	// Genuine post-fork assistant turn in ses_fork (MUST BE EMITTED).
	insertMsg("msg_post_1", "ses_fork", "assistant", 1700000025000, map[string]any{
		"type":         "assistant",
		"credentialID": "cred_1",
		"model":        map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"cost":         0.018,
		"tokens":       map[string]any{"input": 1200, "output": 180, "reasoning": 40, "cache": map[string]any{"read": 800, "write": 0}},
		"time":         map[string]any{"created": 1700000025000, "completed": 1700000026500},
	})

	var records []agent.UsageRecord
	var accounts []agent.UsageAccountInfo
	res, err := (opencodeProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:   map[string]string{"OPENCODE_DB": dbPath},
		Clock: quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		records = append(records, r)
		return nil
	}, func(acct agent.UsageAccountInfo) error {
		accounts = append(accounts, acct)
		return nil
	})
	require.NoError(t, err)

	require.Len(t, accounts, 1)
	assert.Equal(t, "opencode:cred:cred_1", accounts[0].IdentityKey)
	assert.Equal(t, "Work Anthropic", accounts[0].DisplayLabel)
	assert.Equal(t, "a***@example.com", accounts[0].EmailRedacted)
	assert.Equal(t, "Max", accounts[0].PlanTier)
	assert.Equal(t, "Acme", accounts[0].OrgName)
	assert.Equal(t, "oauth", accounts[0].AuthMode)
	assert.NotContains(t, accounts[0].DisplayLabel, "sk-ant-secret")

	require.Len(t, records, 3, "forked prefix copies must be skipped")
	assert.Equal(t, "ses_root:msg_a1", records[0].DedupKey)
	assert.Equal(t, "opencode:cred:cred_1", records[0].AccountIdentityKey)
	assert.Equal(t, "anthropic/claude-opus-4-6", records[0].ModelID)
	assert.Equal(t, "/repo/app", records[0].WorkingDir)
	assert.Equal(t, int64(4000), records[0].UncachedInputTokens)
	assert.Equal(t, int64(1500), records[0].CacheReadTokens)
	assert.Equal(t, int64(250), records[0].CacheWriteTokens)
	assert.Equal(t, int64(300), records[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(120), records[0].ReasoningTokens)
	assert.Equal(t, int64(42000), records[0].CostUSDMicros)
	assert.Equal(t, int64(2200), records[0].LatencyMS)
	assert.Equal(t, time.UnixMilli(1700000004200).UTC(), records[0].OccurredAt)

	assert.Equal(t, "ses_child:msg_c1", records[1].DedupKey)
	assert.Equal(t, "ses_root", records[1].ParentSessionID)
	assert.Equal(t, "explore", records[1].SubagentRole)
	assert.Equal(t, "opencode:workspace:wrk_1", records[1].AccountIdentityKey)
	assert.Equal(t, int64(100), records[1].NonReasoningOutputTokens)
	assert.Equal(t, int64(25), records[1].ReasoningTokens)

	assert.Equal(t, "ses_fork:msg_post_1", records[2].DedupKey)
	assert.Equal(t, "ses_fork", records[2].AgentSessionID)
	assert.Empty(t, records[2].ParentSessionID)
	assert.Equal(t, int64(180), records[2].NonReasoningOutputTokens)
	assert.Equal(t, int64(40), records[2].ReasoningTokens)
	assert.Equal(t, int64(18000), records[2].CostUSDMicros)

	require.Len(t, res.UpdatedCursors, 1)
	assert.Equal(t, dbPath, res.UpdatedCursors[0].SourcePath)
	assert.Equal(t, int64(8), res.UpdatedCursors[0].LastRowID)

	// Second incremental pass with no new rows emits nothing.
	var secondPass []agent.UsageRecord
	res2, err := (opencodeProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:     map[string]string{"OPENCODE_DB": dbPath},
		Cursors: map[string]agent.UsageScanCursor{dbPath: res.UpdatedCursors[0]},
		Clock:   quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		secondPass = append(secondPass, r)
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, secondPass)
	assert.Empty(t, res2.UpdatedCursors)

	// Append one new turn and verify only the new row is emitted.
	insertMsg("msg_post_2", "ses_fork", "assistant", 1700000030000, map[string]any{
		"type":   "assistant",
		"model":  map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"tokens": map[string]any{"input": 500, "output": 60, "reasoning": 15, "cache": map[string]any{"read": 200, "write": 0}},
	})
	var thirdPass []agent.UsageRecord
	res3, err := (opencodeProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:     map[string]string{"OPENCODE_DB": dbPath},
		Cursors: map[string]agent.UsageScanCursor{dbPath: res.UpdatedCursors[0]},
		Clock:   quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		thirdPass = append(thirdPass, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, thirdPass, 1)
	assert.Equal(t, "ses_fork:msg_post_2", thirdPass[0].DedupKey)
	require.Len(t, res3.UpdatedCursors, 1)
	assert.Equal(t, int64(9), res3.UpdatedCursors[0].LastRowID)
}

func TestOpenCodeScanUsageHistory_MissingDatabaseIsNoOp(t *testing.T) {
	t.Parallel()

	var called int
	res, err := (opencodeProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env: map[string]string{"OPENCODE_DB": filepath.Join(t.TempDir(), "does-not-exist.db")},
	}, func(agent.UsageRecord) error {
		called++
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Zero(t, called)
	assert.Empty(t, res.UpdatedCursors)
}

func TestOpenCodeScanUsageHistory_NonForkedSessionKeepsEarlierMessageTimestamp(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "opencode-nonfork.db")
	db := agenttest.NewFixtureDB(t, dbPath, openCodeUsageScanTestDDL)

	// Non-forked session whose message timestamp precedes session_v2.time_created
	// (e.g. clock drift or imported row) must NOT be dropped as a forked prefix copy.
	_, err := db.Exec(`
		INSERT INTO session_v2 (id, parent_id, directory, title, agent, workspace_id, time_created)
		VALUES ('ses_plain', NULL, '/repo/app', 'Plain', 'build', 'wrk_1', 1700000050000)`)
	require.NoError(t, err)

	body, err := json.Marshal(map[string]any{
		"type":   "assistant",
		"model":  map[string]any{"providerID": "anthropic", "id": "claude-opus-4-6"},
		"tokens": map[string]any{"input": 300, "output": 80, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}},
	})
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO session_message (id, session_id, type, time_created, data) VALUES (?, ?, ?, ?, ?)`,
		"msg_earlier_ts", "ses_plain", "assistant", 1700000040000, string(body))
	require.NoError(t, err)

	var records []agent.UsageRecord
	_, err = (opencodeProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:   map[string]string{"OPENCODE_DB": dbPath},
		Clock: quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		records = append(records, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "ses_plain:msg_earlier_ts", records[0].DedupKey)
}
