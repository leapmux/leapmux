package devin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const devinUsageStoreDDL = `
CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  working_directory TEXT NOT NULL,
  backend_type TEXT NOT NULL,
  model TEXT NOT NULL,
  agent_mode TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_activity_at INTEGER NOT NULL,
  title TEXT,
  hidden INTEGER NOT NULL DEFAULT 0,
  total_acu_cost REAL NOT NULL DEFAULT 0,
  subagent_heads TEXT,
  head_node_id INTEGER
);
CREATE TABLE message_nodes (
  row_id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL,
  node_id INTEGER NOT NULL,
  parent_node_id INTEGER,
  chat_message TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  metadata TEXT,
  UNIQUE(session_id, node_id)
);`

func newDevinUsageStore(t *testing.T, home string) *sql.DB {
	t.Helper()
	path := devinStorePath(agent.StoredSessionQuery{HomeDir: home, Getenv: agenttest.FixtureEnv(nil)})
	return agenttest.NewFixtureDB(t, path, devinUsageStoreDDL)
}

// clearDevinDataDirEnv clears each variable that devinDataDir reads. A test agent has no
// environment observation, so it resolves sessions.db from the process environment. With
// both variables empty, it resolves the same path under the home directory of the test as
// newDevinUsageStore. Otherwise a runner's APPDATA points it at another directory on Windows.
func clearDevinDataDirEnv(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("APPDATA", "")
}

func insertDevinUsageNode(t *testing.T, db *sql.DB, sessionID string, nodeID int64, parentNodeID any, chatMessage string, createdAt int64, metadata string) {
	t.Helper()
	_, err := db.Exec(
		`INSERT INTO message_nodes (session_id, node_id, parent_node_id, chat_message, created_at, metadata) VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, nodeID, parentNodeID, chatMessage, createdAt, metadata,
	)
	require.NoError(t, err)
}

// Verifies async sessions.db live capture:
//   - resumed session seeds lastUsageNodeID so historical turns are never replayed as LEAPMUX_LIVE
//   - turn emitting turn_stats + agent_stopped + session/prompt (including SendPreparedPrompt
//     with empty inputID) produces exactly 1 UsageRecord with ACU credits and canonical dedup_key
//     matching ScanUsageHistory
//   - AfterWaitCleanup drains usageWork cleanly via CloseAndWait
func TestDevinLiveSessionsDBCaptureResumeWatermarkAndParity(t *testing.T) {
	clearDevinDataDirEnv(t)
	home := t.TempDir()
	db := newDevinUsageStore(t, home)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	_, err := db.Exec(
		`INSERT INTO sessions (id, working_directory, backend_type, model, agent_mode, created_at, last_activity_at, title, hidden, total_acu_cost, head_node_id)
		 VALUES (?, '/workspace/devin', 'windsurf', 'claude-sonnet-4-6', 'accept-edits', ?, ?, 'Resumed', 0, 0, 2)`,
		devinTestSession, now.Unix(), now.Unix(),
	)
	require.NoError(t, err)
	// Pre-existing historical nodes before resume.
	insertDevinUsageNode(t, db, devinTestSession, 1, nil, `{"role":"user","content":"hi"}`, now.Add(-2*time.Minute).Unix(), `{}`)
	insertDevinUsageNode(t, db, devinTestSession, 2, 1, `{"role":"assistant","content":"old"}`, now.Add(-time.Minute).Unix(),
		`{"metrics":{"input_tokens":500,"output_tokens":100,"acu_cost":0.02}}`)

	p := newDevinPeerWithHome(t, home, nil)
	p.agent.SetWorkingDirForTest("/workspace/devin")
	// Simulate finishStartup on opts.Session.IsResume().
	p.agent.seedUsageWatermark(devinTestSession)

	// SendPreparedPrompt sends a prompt with empty inputID (still triggers PromptPrepared and gets non-empty RequestID).
	require.NoError(t, p.agent.SendPreparedPrompt("do work", nil, nil))
	req := p.await(acp.MethodSessionPrompt)

	// Devin commits the new assistant node (node_id=3) to sessions.db.
	insertDevinUsageNode(t, db, devinTestSession, 3, 2, `{"role":"assistant","content":"done"}`, now.Unix(),
		`{"model":"claude-sonnet-4-6","metrics":{"input_tokens":1200,"cache_read_input_tokens":800,"cache_creation_input_tokens":100,"output_tokens":350,"reasoning_tokens":75,"acu_cost":0.05,"latency_ms":1400,"ttft_ms":220}}`)

	// Emit turn_stats (must be ignored), agent_stopped, and session/prompt reply with usage.
	p.notify("_cognition.ai/turn_stats", map[string]any{
		"sessionId": devinTestSession,
		"stats":     map[string]any{"inputTokens": 1200, "outputTokens": 350, "acuCost": 0.05},
	})
	p.notify(contracts.DevinMethodAgentStopped, map[string]any{
		"sessionId": devinTestSession,
		"cause":     "complete",
		"stats":     map[string]any{"inputTokens": 1200, "outputTokens": 350, "acuCost": 0.05},
	})
	p.reply(req, `{"stopReason":"end_turn","usage":{"inputTokens":1200,"outputTokens":350,"acuCost":0.05}}`)
	p.idle()

	// Drain async sessions.db reader via AfterWaitCleanup -> CloseAndWait.
	hooks := p.agent.HooksForTest()
	require.NotNil(t, hooks.AfterWaitCleanup)
	hooks.AfterWaitCleanup()

	records := p.sink.UsageRecords()
	require.Len(t, records, 1, "historical resumed nodes must not be replayed, and turn_stats + agent_stopped + session/prompt must produce 1 record")
	live := records[0]
	assert.Equal(t, devinTestSession+":3", live.DedupKey)
	assert.Equal(t, devinTestSession, live.AgentSessionID)
	assert.Equal(t, "claude-sonnet-4-6", live.ModelID)
	assert.Equal(t, "/workspace/devin", live.WorkingDir)
	assert.Equal(t, int64(1200), live.UncachedInputTokens)
	assert.Equal(t, int64(800), live.CacheReadTokens)
	assert.Equal(t, int64(100), live.CacheWriteTokens)
	assert.Equal(t, int64(350), live.NonReasoningOutputTokens)
	assert.Equal(t, int64(75), live.ReasoningTokens)
	assert.Equal(t, int64(50000), live.CreditsAmountMicros)
	assert.Equal(t, devinCreditsUnitACU, live.CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, live.CostSource)
	assert.Equal(t, int64(1400), live.LatencyMS)
	assert.Equal(t, int64(220), live.TTFTMS)

	// Verify exact dedup_key parity with ScanUsageHistory.
	var scanned []agent.UsageRecord
	_, err = devinProvider{}.ScanUsageHistory(context.Background(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
	}, func(r agent.UsageRecord) error {
		scanned = append(scanned, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, scanned, 2)
	assert.Equal(t, devinTestSession+":2", scanned[0].DedupKey)
	assert.Equal(t, live.DedupKey, scanned[1].DedupKey, "live and scanned records must share identical session_id:node_id dedup_key")
	assert.Equal(t, live.CreditsAmountMicros, scanned[1].CreditsAmountMicros)
	assert.Equal(t, live.UncachedInputTokens, scanned[1].UncachedInputTokens)
}

// Verifies multi-turn fallback when sessions.db is absent:
// autonomous -> failed prompt -> prompted (SendPreparedPrompt with empty inputID)
// -> prompted with both agent_stopped stats and session/prompt usage (no double-count).
func TestDevinFallbackMultiTurnWithoutSessionsDB(t *testing.T) {
	clearDevinDataDirEnv(t)
	p := newDevinPeer(t, nil)
	p.agent.SetModelForTest("claude-sonnet-4-6")

	// Turn 1: Autonomous turn (turnID != "", independent of promptFallbackRecorded).
	p.working()
	p.notify(contracts.DevinMethodAgentStopped, map[string]any{
		"sessionId": devinTestSession,
		"cause":     "complete",
		"stats":     map[string]any{"inputTokens": 400, "outputTokens": 80, "acuCost": 0.01},
	})
	p.eventually(func() bool { return len(p.sink.UsageRecords()) == 1 }, "autonomous turn recorded")

	// Turn 2: Failed prompt where agent_stopped carries stats and session/prompt returns RPC error.
	failedReq := p.prompt("will fail")
	p.notify(contracts.DevinMethodAgentStopped, map[string]any{
		"sessionId": devinTestSession,
		"cause":     "error",
		"stats":     map[string]any{"inputTokens": 600, "outputTokens": 20, "acuCost": 0.015},
	})
	p.refuse(failedReq, -32010, "model unavailable")
	p.idle()
	p.eventually(func() bool { return len(p.sink.UsageRecords()) == 2 }, "failed prompted turn recorded")

	// Turn 3: SendPreparedPrompt (empty inputID) where agent_stopped has no token stats,
	// so PromptEnded falls back to result.usage with guaranteed non-empty RequestID.
	require.NoError(t, p.agent.SendPreparedPrompt("prepared turn", nil, nil))
	prepReq := p.await(acp.MethodSessionPrompt)
	p.stopped("complete", "")
	p.reply(prepReq, `{"stopReason":"end_turn","usage":{"inputTokens":900,"cachedReadTokens":300,"outputTokens":200,"thoughtTokens":50,"acuCost":0.03}}`)
	p.idle()
	p.eventually(func() bool { return len(p.sink.UsageRecords()) == 3 }, "prepared prompted turn recorded")

	// Turn 4: Prompted turn where BOTH agent_stopped and session/prompt carry stats.
	// PromptPrepared resets promptFallbackRecorded; only 1 record is emitted.
	bothReq := p.prompt("both stats")
	p.notify(contracts.DevinMethodAgentStopped, map[string]any{
		"sessionId": devinTestSession,
		"cause":     "complete",
		"stats":     map[string]any{"inputTokens": 1100, "outputTokens": 150, "acuCost": 0.04},
	})
	p.reply(bothReq, `{"stopReason":"end_turn","usage":{"inputTokens":1100,"outputTokens":150,"acuCost":0.04}}`)
	p.idle()

	// Drain via AfterWaitCleanup so no late duplicate can sneak in.
	p.agent.HooksForTest().AfterWaitCleanup()

	records := p.sink.UsageRecords()
	require.Len(t, records, 4)

	seenKeys := make(map[string]bool, len(records))
	for _, r := range records {
		require.NotEmpty(t, r.DedupKey)
		assert.False(t, seenKeys[r.DedupKey], "each turn must have a unique dedup key")
		seenKeys[r.DedupKey] = true
		assert.Equal(t, devinCreditsUnitACU, r.CreditsUnit)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, r.CostSource)
	}
	assert.Equal(t, int64(400), records[0].UncachedInputTokens)
	assert.Equal(t, int64(10000), records[0].CreditsAmountMicros)
	assert.Equal(t, int64(600), records[1].UncachedInputTokens)
	assert.Equal(t, int64(15000), records[1].CreditsAmountMicros)
	assert.Equal(t, int64(900), records[2].UncachedInputTokens)
	assert.Equal(t, int64(300), records[2].CacheReadTokens)
	assert.Equal(t, int64(200), records[2].NonReasoningOutputTokens)
	assert.Equal(t, int64(50), records[2].ReasoningTokens)
	assert.Equal(t, int64(30000), records[2].CreditsAmountMicros)
	assert.Equal(t, int64(1100), records[3].UncachedInputTokens)
	assert.Equal(t, int64(40000), records[3].CreditsAmountMicros)
}

func TestDevinClearProviderStateResetsUsageStateWithoutOverwritingUsageWork(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.agent.stateMu.Lock()
	p.agent.lastUsageNodeID = 42
	p.agent.promptFallbackRecorded = true
	p.agent.stateMu.Unlock()

	p.agent.clearProviderState()

	p.agent.stateMu.Lock()
	assert.Zero(t, p.agent.lastUsageNodeID)
	assert.False(t, p.agent.promptFallbackRecorded)
	p.agent.stateMu.Unlock()

	// usageWork remains usable after clearProviderState.
	done := make(chan struct{})
	require.True(t, p.agent.usageWork.Run("session-2", func() { close(done) }))
	<-done
	p.agent.usageWork.CloseAndWait()
}

func TestDevinUserStatusDecodesDevinPlanInfoDiskCacheWithoutPII(t *testing.T) {
	var logBuf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	t.Setenv("XDG_CACHE_HOME", "")
	home := t.TempDir()

	// Build DevinPlanInfo (field 19 on PlanStatus):
	// plan_name="Team", org_id="org-99", team_id="team-7",
	// acu_used=12.5, acu_limit=50.0, usd_used=25.0, usd_limit=100.0, overage=true, cycle_reset=1798000000
	var devinPlan []byte
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanName, protowire.BytesType)
	devinPlan = protowire.AppendString(devinPlan, "Team")
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanOrgID, protowire.BytesType)
	devinPlan = protowire.AppendString(devinPlan, "org-99")
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanTeamID, protowire.BytesType)
	devinPlan = protowire.AppendString(devinPlan, "team-7")
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanACUUsed, protowire.Fixed64Type)
	devinPlan = protowire.AppendFixed64(devinPlan, math.Float64bits(12.5))
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanACULimit, protowire.Fixed64Type)
	devinPlan = protowire.AppendFixed64(devinPlan, math.Float64bits(50.0))
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanUSDUsed, protowire.Fixed64Type)
	devinPlan = protowire.AppendFixed64(devinPlan, math.Float64bits(25.0))
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanUSDLimit, protowire.Fixed64Type)
	devinPlan = protowire.AppendFixed64(devinPlan, math.Float64bits(100.0))
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanOverage, protowire.VarintType)
	devinPlan = protowire.AppendVarint(devinPlan, 1)
	devinPlan = protowire.AppendTag(devinPlan, devinDevinPlanCycleReset, protowire.VarintType)
	devinPlan = protowire.AppendVarint(devinPlan, 1798000000)

	var planStatus []byte
	planStatus = protowire.AppendTag(planStatus, devinPlanDailyRemaining, protowire.VarintType)
	planStatus = protowire.AppendVarint(planStatus, 60)
	planStatus = protowire.AppendTag(planStatus, devinPlanWeeklyRemaining, protowire.VarintType)
	planStatus = protowire.AppendVarint(planStatus, 20)
	planStatus = protowire.AppendTag(planStatus, devinPlanDailyResetUnix, protowire.VarintType)
	planStatus = protowire.AppendVarint(planStatus, 1797500000)
	planStatus = protowire.AppendTag(planStatus, devinPlanWeeklyResetUnix, protowire.VarintType)
	planStatus = protowire.AppendVarint(planStatus, 1797900000)
	planStatus = protowire.AppendTag(planStatus, devinPlanDevinPlanInfoField, protowire.BytesType)
	planStatus = protowire.AppendBytes(planStatus, devinPlan)

	const rawEmail = "alice@example.com"
	const rawName = "Alice Example"
	var userStatus []byte
	userStatus = protowire.AppendTag(userStatus, 3, protowire.BytesType)
	userStatus = protowire.AppendString(userStatus, rawName)
	userStatus = protowire.AppendTag(userStatus, devinUserStatusEmail, protowire.BytesType)
	userStatus = protowire.AppendString(userStatus, rawEmail)
	userStatus = protowire.AppendTag(userStatus, devinUserStatusPlanStatus, protowire.BytesType)
	userStatus = protowire.AppendBytes(userStatus, planStatus)

	encoded := agenttest.MustJSON(t, map[string]any{
		"version":         1,
		"identity_digest": "digest-abc",
		"fetched_at_secs": int64(1797454541),
		"payload":         base64.StdEncoding.EncodeToString(userStatus),
	})
	agenttest.WriteFixtureFile(t, filepath.Join(home, ".cache", "devin", "cli", "user_status.abc.bin"), string(encoded))

	p := newDevinPeerWithHome(t, home, nil)
	p.agent.reportQuota()

	accounts := p.sink.UsageAccounts()
	require.Len(t, accounts, 1)
	acct := accounts[0]
	assert.Equal(t, "devin:org:org-99:team:team-7", acct.IdentityKey)
	assert.Equal(t, "a***@example.com", acct.EmailRedacted)
	assert.Equal(t, "Team", acct.PlanTier)
	assert.Equal(t, "org-99", acct.OrgName)

	// Zero raw email or name in stored UsageAccountInfo, quota observations, or logs.
	acctJSON := string(agenttest.MustJSON(t, acct))
	quotas := p.sink.UsageQuotas()
	require.Len(t, quotas, 1)
	quotasJSON := string(agenttest.MustJSON(t, quotas))
	for _, text := range []string{acctJSON, quotasJSON, logBuf.String()} {
		assert.NotContains(t, text, rawEmail)
		assert.NotContains(t, text, rawName)
	}

	// Every observation from user_status.<hash>.bin must carry DISK_CACHE provenance.
	byBucket := make(map[string]agent.UsageQuotaObservation, len(quotas[0].Observations))
	for _, obs := range quotas[0].Observations {
		assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE, obs.SourceProvenance)
		assert.Equal(t, int64(1797454541), obs.ObservedAt.Unix())
		assert.True(t, obs.IsUsingOverage)
		byBucket[obs.BucketKey] = obs
	}
	require.Contains(t, byBucket, devinQuotaDaily)
	require.Contains(t, byBucket, contracts.RateLimitTypeSevenDay)
	require.Contains(t, byBucket, "acu")
	require.Contains(t, byBucket, "usd_credits")

	assert.Equal(t, int64(12500000), byBucket["acu"].AmountUsedMicros)
	assert.Equal(t, int64(50000000), byBucket["acu"].AmountLimitMicros)
	assert.Equal(t, devinCreditsUnitACU, byBucket["acu"].AmountCurrency)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, byBucket["acu"].PrimitiveKind)

	assert.Equal(t, int64(25000000), byBucket["usd_credits"].AmountUsedMicros)
	assert.Equal(t, int64(100000000), byBucket["usd_credits"].AmountLimitMicros)
	assert.Equal(t, "USD", byBucket["usd_credits"].AmountCurrency)

	// PollUsageQuota returns the same DISK_CACHE snapshot when no live session runs.
	polled, err := devinProvider{}.PollUsageQuota(context.Background(), agent.StoredSessionQuery{
		HomeDir: home,
		Getenv:  agenttest.FixtureEnv(nil),
	})
	require.NoError(t, err)
	require.NotNil(t, polled.Account)
	assert.Equal(t, acct.IdentityKey, polled.Account.IdentityKey)
	assert.Len(t, polled.Snapshots, len(quotas[0].Observations))
}

func TestDevinLiveQuotaRefresherCallsBillingInformation(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, func(req peerRequest) (agenttest.RPCReply, bool) {
		if req.Method == devinBillingInfoMethod {
			return agenttest.RPCReply{
				Result: agenttest.MustJSON(t, map[string]any{
					"orgId":          "org-live",
					"email":          "bob@example.com",
					"planTier":       "Enterprise",
					"acuUsed":        30.0,
					"acuLimit":       100.0,
					"isUsingOverage": false,
					"cycleResetAt":   "2027-01-01T00:00:00Z",
				}),
			}, true
		}
		return agenttest.RPCReply{}, false
	})

	res, err := p.agent.RefreshUsageQuota(context.Background())
	require.NoError(t, err)
	require.NotNil(t, res.Account)
	assert.Equal(t, "devin:org:org-live", res.Account.IdentityKey)
	assert.Equal(t, "b***@example.com", res.Account.EmailRedacted)
	assert.NotContains(t, res.Account.DisplayLabel, "bob@example.com")
	assert.Equal(t, "Enterprise", res.Account.PlanTier)
	require.Len(t, res.Snapshots, 1)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, res.Snapshots[0].SourceProvenance)
	assert.Equal(t, int64(30000000), res.Snapshots[0].AmountUsedMicros)
	assert.Equal(t, int64(100000000), res.Snapshots[0].AmountLimitMicros)
	assert.Equal(t, devinCreditsUnitACU, res.Snapshots[0].AmountCurrency)
}

func TestDevinScanUsageHistorySubagentHeadsTotalACUAndIncrementalCursor(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	db := newDevinUsageStore(t, home)
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)

	// Session 1: root spine (1 -> 2 -> 5) plus subagent branch (3 -> 4 forked off 2),
	// with subagent_heads mapping "sub-explore" -> node 4 and session total_acu_cost.
	_, err := db.Exec(
		`INSERT INTO sessions (id, working_directory, backend_type, model, agent_mode, created_at, last_activity_at, title, hidden, total_acu_cost, subagent_heads, head_node_id)
		 VALUES (?, '/repo/one', 'windsurf', 'claude-sonnet-4-6', 'accept-edits', ?, ?, 'Main', 0, 0.25, ?, 5)`,
		"sess-1", now.Unix(), now.Unix(), `{"sub-explore":{"head_node_id":4,"role":"explore"}}`,
	)
	require.NoError(t, err)
	insertDevinUsageNode(t, db, "sess-1", 1, nil, `{"role":"user"}`, now.Unix(), `{}`)
	insertDevinUsageNode(t, db, "sess-1", 2, 1, `{"role":"assistant"}`, now.Unix(),
		`{"metrics":{"input_tokens":1000,"output_tokens":200}}`)
	insertDevinUsageNode(t, db, "sess-1", 3, 2, `{"role":"user"}`, now.Unix(), `{}`)
	insertDevinUsageNode(t, db, "sess-1", 4, 3, `{"role":"assistant"}`, now.Unix(),
		`{"metrics":{"input_tokens":500,"output_tokens":100}}`)
	insertDevinUsageNode(t, db, "sess-1", 5, 2, `{"role":"assistant"}`, now.Unix(),
		`{"metrics":{"input_tokens":800,"output_tokens":150}}`)

	// Session 2: total_acu_cost only, no metric-bearing message_nodes.
	_, err = db.Exec(
		`INSERT INTO sessions (id, working_directory, backend_type, model, agent_mode, created_at, last_activity_at, title, hidden, total_acu_cost)
		 VALUES (?, '/repo/two', 'windsurf', 'claude-opus-4-6', 'accept-edits', ?, ?, 'ACU Only', 0, 0.75)`,
		"sess-2", now.Unix(), now.Unix(),
	)
	require.NoError(t, err)

	var emitted []agent.UsageRecord
	emit := func(r agent.UsageRecord) error {
		emitted = append(emitted, r)
		return nil
	}

	res1, err := devinProvider{}.ScanUsageHistory(context.Background(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
	}, emit, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 5)

	byDedup := make(map[string]agent.UsageRecord, len(emitted))
	for _, r := range emitted {
		byDedup[r.DedupKey] = r
	}

	rootNode2 := byDedup["sess-1:2"]
	assert.Equal(t, "sess-1", rootNode2.AgentSessionID)
	assert.Empty(t, rootNode2.ParentSessionID)
	assert.Equal(t, int64(1000), rootNode2.UncachedInputTokens)

	subNode4 := byDedup["sess-1:4"]
	assert.Equal(t, "sess-1:sub-explore", subNode4.AgentSessionID)
	assert.Equal(t, "sess-1", subNode4.ParentSessionID)
	assert.Equal(t, "explore", subNode4.SubagentRole)
	assert.Equal(t, int64(500), subNode4.UncachedInputTokens)

	rootNode5 := byDedup["sess-1:5"]
	assert.Equal(t, "sess-1", rootNode5.AgentSessionID)
	assert.Empty(t, rootNode5.ParentSessionID)
	assert.Zero(t, rootNode5.CreditsAmountMicros)

	// Session 1's cumulative total_acu_cost (0.25) is emitted as a stable monotonic
	// session_acu record so incremental batches do not double-count it.
	sess1ACU := byDedup["sess-1:session_acu"]
	assert.Equal(t, "sess-1", sess1ACU.AgentSessionID)
	assert.Empty(t, sess1ACU.ParentSessionID)
	assert.Equal(t, int64(250000), sess1ACU.CreditsAmountMicros)
	assert.Equal(t, devinCreditsUnitACU, sess1ACU.CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, sess1ACU.CostSource)
	assert.True(t, sess1ACU.UpdateIfHigher)

	// Session 2's total_acu_cost (0.75) is emitted cleanly.
	sess2ACU := byDedup["sess-2:session_acu"]
	assert.Equal(t, "sess-2", sess2ACU.AgentSessionID)
	assert.Equal(t, int64(750000), sess2ACU.CreditsAmountMicros)
	assert.Equal(t, devinCreditsUnitACU, sess2ACU.CreditsUnit)

	// Incremental cursor: second scan emits nothing.
	require.Len(t, res1.UpdatedCursors, 1)
	cursors := map[string]agent.UsageScanCursor{res1.UpdatedCursors[0].SourcePath: res1.UpdatedCursors[0]}
	emitted = nil
	res2, err := devinProvider{}.ScanUsageHistory(context.Background(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, emit, nil)
	require.NoError(t, err)
	assert.Empty(t, emitted)
	assert.Empty(t, res2.UpdatedCursors)

	// Inserting a new message_node emits only the new row.
	insertDevinUsageNode(t, db, "sess-1", 6, 5, `{"role":"assistant"}`, now.Add(time.Minute).Unix(),
		`{"metrics":{"input_tokens":300,"output_tokens":50,"acu_cost":0.08}}`)
	res3, err := devinProvider{}.ScanUsageHistory(context.Background(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
		Cursors: cursors,
	}, emit, nil)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Equal(t, "sess-1:6", emitted[0].DedupKey)
	assert.Equal(t, int64(80000), emitted[0].CreditsAmountMicros)
	require.Len(t, res3.UpdatedCursors, 1)

	// Absent sessions.db returns empty result without error.
	emptyRes, err := devinProvider{}.ScanUsageHistory(context.Background(), agent.UsageScanQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{},
	}, emit, nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.UpdatedCursors)
}

func TestDevinLiveUsageFallbackIdentityKeyAndEmailRedaction(t *testing.T) {
	t.Parallel()
	// Confirm fallback identity key hashes email when identity_digest/org_id are absent.
	var status []byte
	status = protowire.AppendTag(status, devinUserStatusEmail, protowire.BytesType)
	status = protowire.AppendString(status, "carol@example.com")
	raw := agenttest.MustJSON(t, map[string]any{
		"fetched_at_secs": int64(1797454541),
		"payload":         base64.StdEncoding.EncodeToString(status),
	})
	q, err := decodeDevinQuota(raw)
	require.NoError(t, err)
	acct := q.accountInfo()
	require.NotNil(t, acct)
	assert.Equal(t, "devin:"+providerkit.HashEmailForIdentity("carol@example.com"), acct.IdentityKey)
	assert.Equal(t, "c***@example.com", acct.EmailRedacted)
	assert.NotContains(t, acct.DisplayLabel, "carol@example.com")
	assert.NotContains(t, acct.IdentityKey, "carol@example.com")
}

// The parent links decide which subagent owns a node. A scan that reads only a part of
// them would record the usage under the wrong owner and never read the node again.
func TestDevinScanUsageHistoryReportsParentLinksThatStopEarly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := devinStorePath(agent.StoredSessionQuery{HomeDir: home, Getenv: agenttest.FixtureEnv(nil)})
	// The parent of node 3 is a value that SQLite cannot calculate.
	db := agenttest.NewFixtureDB(t, path, strings.Replace(devinUsageStoreDDL, "TABLE message_nodes", "TABLE stored_nodes", 1)+`
CREATE VIEW message_nodes AS SELECT row_id, session_id, node_id,
  CASE WHEN node_id = 3 THEN json('{') ELSE parent_node_id END AS parent_node_id,
  chat_message, created_at, metadata FROM stored_nodes;`)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	_, err := db.Exec(
		`INSERT INTO sessions (id, working_directory, backend_type, model, agent_mode, created_at, last_activity_at, subagent_heads, head_node_id)
		 VALUES (?, '/workspace/devin', 'windsurf', 'claude-sonnet-4-6', 'accept-edits', ?, ?, '{"child":3}', 1)`,
		devinTestSession, now.Unix(), now.Unix())
	require.NoError(t, err)
	for node := 1; node <= 3; node++ {
		_, err = db.Exec(`INSERT INTO stored_nodes (session_id, node_id, parent_node_id, chat_message, created_at, metadata) VALUES (?, ?, ?, '{"role":"assistant","content":"x"}', ?, '{"metrics":{"input_tokens":5,"output_tokens":1,"acu_cost":0.01}}')`,
			devinTestSession, node, node-1, now.Unix())
		require.NoError(t, err)
	}

	var emitted []agent.UsageRecord
	result, err := devinProvider{}.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		HomeDir: home,
		Env:     map[string]string{},
	}, func(record agent.UsageRecord) error {
		emitted = append(emitted, record)
		return nil
	}, nil)
	require.ErrorContains(t, err, "malformed JSON")
	assert.Empty(t, emitted, "a record with an unknown owner")
	assert.Empty(t, result.UpdatedCursors, "the next scan must read the nodes again")
}
