package ohmypi

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOhMyPiLiveRootAndChildUsageIsolatesSessionInfo(t *testing.T) {
	t.Parallel()

	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	rootSessionID := r.agent.sessionID
	r.agent.workingDir = "/workspace/omp"
	r.agent.Mu.Unlock()

	// Root assistant message_end with reasoning-inclusive output, reported cost, and entry.id.
	r.emit(`{
		"type":"message_end",
		"entry":{"id":"omp-entry-root-1"},
		"message":{
			"role":"assistant",
			"provider":"anthropic",
			"api":"anthropic-messages",
			"model":"claude-opus-4-6",
			"durationMs":1100,
			"timestamp":1790856100000,
			"content":[{"type":"text","text":"root answer"}],
			"usage":{
				"input":2000,
				"output":600,
				"reasoning":250,
				"cacheRead":4000,
				"cacheWrite":300,
				"cost":{"total":0.065}
			},
			"stopReason":"stop"
		}
	}`)

	rootInfoCount := r.sink.SessionInfoCount()
	require.GreaterOrEqual(t, rootInfoCount, 1)

	rootRecords := r.sink.UsageRecords()
	require.Len(t, rootRecords, 1)
	rr := rootRecords[0]
	assert.Equal(t, "omp-entry-root-1", rr.DedupKey)
	assert.Equal(t, rootSessionID, rr.AgentSessionID)
	assert.Empty(t, rr.ParentSessionID)
	assert.Equal(t, "anthropic/claude-opus-4-6", rr.ModelID)
	assert.Equal(t, "anthropic-messages/claude-opus-4-6", rr.ServingModelID)
	assert.Equal(t, int64(2000), rr.UncachedInputTokens)
	assert.Equal(t, int64(4000), rr.CacheReadTokens)
	assert.Equal(t, int64(300), rr.CacheWriteTokens)
	assert.Equal(t, int64(350), rr.NonReasoningOutputTokens)
	assert.Equal(t, int64(250), rr.ReasoningTokens)
	assert.Equal(t, int64(65000), rr.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rr.CostSource)
	assert.Equal(t, int64(1100), rr.LatencyMS)

	// Child subagent message_end must record durable usage on the child sink
	// without mutating root SessionInfo or attaching session metadata to the child row.
	r.emit(frameTaskStart, frameStarted,
		subagentEvent("Probe", `{
			"type":"message_end",
			"entryId":"omp-entry-child-1",
			"message":{
				"role":"assistant",
				"provider":"openai-codex",
				"api":"openai-responses",
				"model":"gpt-5",
				"timestamp":1790856105000,
				"content":[{"type":"text","text":"probe reply"}],
				"usage":{
					"input":900,
					"output":300,
					"reasoning":120,
					"cacheRead":500,
					"cacheWrite":50,
					"cost":{"total":0.019}
				},
				"stopReason":"stop"
			}
		}`),
	)

	assert.Equal(t, rootInfoCount, r.sink.SessionInfoCount(), "child usage must not broadcast root SessionInfo")
	childSink := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	require.Len(t, childSink.Messages(), 1)
	assert.Empty(t, childSink.Messages()[0].Metadata, "child message metadata must remain empty")

	childRecords := childSink.UsageRecords()
	require.Len(t, childRecords, 1)
	cr := childRecords[0]
	assert.Equal(t, "omp-entry-child-1", cr.DedupKey)
	assert.Equal(t, rootSessionID, cr.ParentSessionID)
	assert.Equal(t, "Probe", cr.SubagentRole)
	assert.Equal(t, "openai-codex/gpt-5", cr.ModelID)
	assert.Equal(t, int64(900), cr.UncachedInputTokens)
	assert.Equal(t, int64(500), cr.CacheReadTokens)
	assert.Equal(t, int64(50), cr.CacheWriteTokens)
	assert.Equal(t, int64(180), cr.NonReasoningOutputTokens)
	assert.Equal(t, int64(120), cr.ReasoningTokens)
	assert.Equal(t, int64(19000), cr.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, cr.CostSource)
}

func TestOhMyPiAdvisorCostChangedEmitsUsage(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	r.agent.Mu.Lock()
	rootSessionID := r.agent.sessionID
	r.agent.Mu.Unlock()

	// Bare advisor_cost_changed without cost/usage is a no-op.
	r.emit(`{"type":"advisor_cost_changed"}`)
	assert.Empty(t, r.sink.UsageRecords())
	assert.Empty(t, r.sink.Messages())
	assert.Zero(t, r.sink.NotificationCount())

	// Explicit delta + token usage on root.
	r.emit(`{
		"type":"advisor_cost_changed",
		"entryId":"adv-1",
		"provider":"anthropic",
		"model":"claude-opus-4-6",
		"deltaCost":0.025,
		"usage":{"input":500,"output":200,"reasoning":80,"cacheRead":100,"cacheWrite":0,"cost":{"total":0.025}}
	}`)

	// Cumulative totalCost updates emit monotonic deltas (0.05 -> +0.05, 0.12 -> +0.07, 0.12 -> no-op).
	r.emit(
		`{"type":"advisor_cost_changed","id":"adv-tot-1","provider":"anthropic","model":"claude-sonnet-4-6","totalCost":0.05}`,
		`{"type":"advisor_cost_changed","id":"adv-tot-2","provider":"anthropic","model":"claude-sonnet-4-6","totalCost":0.12}`,
		`{"type":"advisor_cost_changed","id":"adv-tot-3","provider":"anthropic","model":"claude-sonnet-4-6","totalCost":0.12}`,
	)

	rootRecords := r.sink.UsageRecords()
	require.Len(t, rootRecords, 3)
	assert.Equal(t, "adv-1", rootRecords[0].DedupKey)
	assert.Equal(t, "advisor", rootRecords[0].SubagentRole)
	assert.Equal(t, rootSessionID, rootRecords[0].AgentSessionID)
	assert.Equal(t, int64(500), rootRecords[0].UncachedInputTokens)
	assert.Equal(t, int64(120), rootRecords[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(80), rootRecords[0].ReasoningTokens)
	assert.Equal(t, int64(25000), rootRecords[0].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rootRecords[0].CostSource)

	assert.Equal(t, int64(50000), rootRecords[1].CostUSDMicros)
	assert.Equal(t, int64(70000), rootRecords[2].CostUSDMicros)
	assert.Empty(t, r.sink.Messages(), "advisor_cost_changed must not persist transcript rows")
	assert.Zero(t, r.sink.SessionInfoCount(), "advisor_cost_changed must not broadcast root SessionInfo")

	// Child advisor_cost_changed attributes to child sink without touching root SessionInfo.
	r.emit(frameTaskStart, frameStarted,
		subagentEvent("Probe", `{"type":"advisor_cost_changed","id":"adv-child-1","provider":"anthropic","model":"claude-haiku-4-5","cost":0.004}`),
	)
	assert.Zero(t, r.sink.SessionInfoCount())
	childRecords := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID).UsageRecords()
	require.Len(t, childRecords, 1)
	assert.Equal(t, "adv-child-1", childRecords[0].DedupKey)
	assert.Equal(t, rootSessionID, childRecords[0].ParentSessionID)
	assert.Equal(t, "advisor", childRecords[0].SubagentRole)
	assert.Equal(t, int64(4000), childRecords[0].CostUSDMicros)
}

func seedTestAgentDB(t *testing.T, dbPath string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))
	db, err := sqlitedb.Open(dbPath, sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.Exec(`
		CREATE TABLE auth_credentials (
			id INTEGER PRIMARY KEY,
			provider TEXT NOT NULL,
			credential_type TEXT NOT NULL,
			data TEXT NOT NULL,
			disabled INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE auth_credential_blocks (
			id INTEGER PRIMARY KEY,
			credential_id INTEGER NOT NULL,
			provider TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			blocked_until TEXT NOT NULL
		);
		CREATE TABLE usage_history (
			id INTEGER PRIMARY KEY,
			credential_id INTEGER NOT NULL,
			provider TEXT NOT NULL,
			window_id TEXT NOT NULL,
			label TEXT NOT NULL,
			used_percent REAL NOT NULL,
			status TEXT NOT NULL,
			resets_at TEXT NOT NULL,
			window_seconds INTEGER NOT NULL,
			observed_at TEXT NOT NULL
		);
		CREATE TABLE client_usage (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			entry_id TEXT NOT NULL,
			session_id TEXT NOT NULL,
			provider TEXT NOT NULL,
			api TEXT NOT NULL,
			model TEXT NOT NULL,
			credential_id INTEGER NOT NULL,
			cwd TEXT NOT NULL,
			input_tokens INTEGER NOT NULL,
			output_tokens INTEGER NOT NULL,
			reasoning_tokens INTEGER NOT NULL,
			cache_read_tokens INTEGER NOT NULL,
			cache_write_tokens INTEGER NOT NULL,
			cost_usd REAL NOT NULL,
			duration_ms INTEGER NOT NULL,
			occurred_at TEXT NOT NULL
		);
	`)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO auth_credentials (id, provider, credential_type, data, disabled) VALUES (?, ?, ?, ?, 0)`,
		1, "anthropic", "oauth",
		`{"type":"oauth","email":"Alice@Example.com","accountId":"acct-42","orgId":"org-7","orgName":"Acme","plan":"max","access":"sk-secret-token-do-not-leak","refresh":"ref-secret-do-not-leak"}`,
	)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO auth_credentials (id, provider, credential_type, data, disabled) VALUES (?, ?, ?, ?, 0)`,
		2, "openai-codex", "oauth",
		`{"type":"oauth","email":"bob@example.com","plan":"pro"}`,
	)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO usage_history (id, credential_id, provider, window_id, label, used_percent, status, resets_at, window_seconds, observed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, 1, "anthropic", "five_hour", "Anthropic 5h", 44.0, "allowed", "2026-10-05T15:00:00Z", 18000, "2026-10-05T11:00:00Z",
	)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO auth_credential_blocks (id, credential_id, provider, model, reason, blocked_until) VALUES (?, ?, ?, ?, ?, ?)`,
		1, 2, "openai-codex", "gpt-5", "rate_limit", "2026-10-05T14:30:00Z",
	)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO client_usage (entry_id, session_id, provider, api, model, credential_id, cwd, input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, cache_write_tokens, cost_usd, duration_ms, occurred_at) VALUES
		 (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?),
		 (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"omp-shared-1", "sess-root", "anthropic", "anthropic-messages", "claude-opus-4-6", 1, "/workspace/omp", 1000, 400, 100, 2000, 50, 0.03, 800, "2026-10-05T10:00:00Z",
		"omp-client-only-1", "sess-aux", "openai-codex", "openai-responses", "gpt-5", 2, "/workspace/omp", 600, 250, 50, 100, 0, 0.015, 500, "2026-10-05T10:05:00Z",
	)
	require.NoError(t, err)
}

func TestOhMyPiPollUsageQuotaFromAgentDBAndCLI(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dbPath := filepath.Join(home, ".omp", "agent", "agent.db")
	seedTestAgentDB(t, dbPath)

	missingLocator := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		return shellwrap.Spec{}, launch.Missing
	})

	// 1. CLI missing: gracefully skips CLI and reads agent.db (auth_credentials, usage_history, auth_credential_blocks).
	res, err := (ompProvider{}).PollUsageQuota(context.Background(), agent.StoredSessionQuery{
		HomeDir:        home,
		Getenv:         agenttest.FixtureEnv(nil),
		RuntimeLocator: &missingLocator,
	})
	require.NoError(t, err)
	require.NotNil(t, res.Account)
	assert.Equal(t, "omp:anthropic:org-7:acct-42", res.Account.IdentityKey)
	assert.Equal(t, "A***@example.com", res.Account.EmailRedacted)
	assert.Equal(t, "max", res.Account.PlanTier)
	assert.Equal(t, "oauth", res.Account.AuthMode)
	assert.Equal(t, "Acme", res.Account.OrgName)
	assert.NotContains(t, res.Account.DisplayLabel, "Alice@Example.com", "raw email must never appear in display label")
	assert.NotContains(t, res.Account.DisplayLabel, "sk-secret", "secrets must never leak")

	byBucket := make(map[string]agent.UsageQuotaObservation, len(res.Snapshots))
	for _, s := range res.Snapshots {
		byBucket[s.BucketKey] = s
	}
	require.Contains(t, byBucket, "anthropic:five_hour")
	fiveH := byBucket["anthropic:five_hour"]
	require.NotNil(t, fiveH.Utilization)
	assert.InDelta(t, 0.44, *fiveH.Utilization, 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE, fiveH.SourceProvenance)
	assert.Equal(t, int64(18000), fiveH.WindowDurationSecs)
	require.NotNil(t, fiveH.ResetsAt)
	assert.Equal(t, time.Date(2026, 10, 5, 15, 0, 0, 0, time.UTC), *fiveH.ResetsAt)

	require.Contains(t, byBucket, "openai-codex:credential_block:gpt-5")
	block := byBucket["openai-codex:credential_block:gpt-5"]
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, block.Status)
	require.NotNil(t, block.Utilization)
	assert.InDelta(t, 1.0, *block.Utilization, 1e-9)
	require.NotNil(t, block.ResetsAt)
	assert.Equal(t, time.Date(2026, 10, 5, 14, 30, 0, 0, time.UTC), *block.ResetsAt)

	// 2. Fake `omp` executable returning `omp usage --json` via providerkit.RunCLI overrides
	// cached `anthropic:five_hour` with live ACTIVE_HTTP data while retaining DB blocks.
	if runtime.GOOS != "windows" {
		scriptDir := t.TempDir()
		scriptPath := filepath.Join(scriptDir, "omp")
		testutil.WriteExecutable(t, scriptPath, `#!/bin/sh
if [ "$1" = "usage" ] && [ "$2" = "--json" ]; then
  printf '%s\n' '{"reports":[{"provider":"anthropic","credentialId":1,"windows":[{"id":"five_hour","label":"Anthropic 5h Live","usedPercent":72,"windowSeconds":18000,"resetsAt":"2026-10-05T16:00:00Z"},{"id":"weekly","label":"Anthropic Weekly","utilization":0.35,"windowSeconds":604800}]}]}'
  exit 0
fi
exit 1
`)
		cliLocator := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{Program: scriptPath}, launch.Found
		})
		resCLI, cliErr := (ompProvider{}).PollUsageQuota(context.Background(), agent.StoredSessionQuery{
			HomeDir:        home,
			EnvEntries:     []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")},
			RuntimeLocator: &cliLocator,
		})
		require.NoError(t, cliErr)
		cliBuckets := make(map[string]agent.UsageQuotaObservation, len(resCLI.Snapshots))
		for _, s := range resCLI.Snapshots {
			cliBuckets[s.BucketKey] = s
		}
		require.Contains(t, cliBuckets, "anthropic:five_hour")
		require.NotNil(t, cliBuckets["anthropic:five_hour"].Utilization)
		assert.InDelta(t, 0.72, *cliBuckets["anthropic:five_hour"].Utilization, 1e-9, "live CLI reading must win over older DB cache")
		assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP, cliBuckets["anthropic:five_hour"].SourceProvenance)
		require.Contains(t, cliBuckets, "anthropic:weekly")
		require.NotNil(t, cliBuckets["anthropic:weekly"].Utilization)
		assert.InDelta(t, 0.35, *cliBuckets["anthropic:weekly"].Utilization, 1e-9)
		require.Contains(t, cliBuckets, "openai-codex:credential_block:gpt-5", "agent.db blocks remain merged with CLI output")
	}
}

func TestOhMyPiScanUsageHistoryJSONLAndClientUsage(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	cwd := existingDir(t, filepath.Join(home, "project"))
	bucket := filepath.Join(home, ".omp", "agent", "sessions", "-project")
	dbPath := filepath.Join(home, ".omp", "agent", "agent.db")
	seedTestAgentDB(t, dbPath)

	base := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)

	// Root titled session.
	rootPath := writeSession(t, bucket, "sess-root", base,
		sessionHeader("sess-root", cwd),
		`{"type":"message","id":"omp-shared-1","timestamp":"2026-10-05T10:00:00.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-opus-4-6","durationMs":800,"usage":{"input":1000,"output":400,"reasoning":100,"cacheRead":2000,"cacheWrite":50,"cost":{"total":0.03}}}}`,
		`{"type":"message","id":"omp-root-2","timestamp":"2026-10-05T10:01:00.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-opus-4-6","usage":{"input":500,"output":150,"reasoning":50,"cacheRead":1000,"cacheWrite":0,"cost":{"total":0.012}}}}`,
	)

	// Forked session sharing omp-shared-1 (must be deduped) + new entry omp-fork-1.
	forkPath := filepath.Join(bucket, "2026-10-05T10-02-00-000Z_sess-fork.jsonl")
	agenttest.WriteFixtureFile(t, forkPath,
		`{"type":"title","v":1,"title":"Forked","pad":""}`+"\n"+
			`{"type":"session","version":3,"id":"sess-fork","timestamp":"2026-10-05T10:02:00.000Z","cwd":`+agenttest.JSONString(cwd)+`,"parentSession":`+agenttest.JSONString(rootPath)+`}`+"\n"+
			`{"type":"message","id":"omp-shared-1","timestamp":"2026-10-05T10:00:00.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-opus-4-6","usage":{"input":1000,"output":400,"reasoning":100,"cacheRead":2000,"cacheWrite":50,"cost":{"total":0.03}}}}`+"\n"+
			`{"type":"message","id":"omp-fork-1","timestamp":"2026-10-05T10:02:10.000Z","message":{"role":"assistant","provider":"openai-codex","api":"openai-responses","model":"gpt-5","usage":{"input":700,"output":200,"reasoning":40,"cacheRead":200,"cacheWrite":0,"cost":{"total":0.009}}}}`+"\n",
	)
	agenttest.TouchFixture(t, forkPath, base.Add(2*time.Minute))

	// Child subagent transcript beside root session file.
	rootStem := filepath.Base(rootPath[:len(rootPath)-len(".jsonl")])
	childPath := filepath.Join(bucket, rootStem, "0-Scout.jsonl")
	agenttest.WriteFixtureFile(t, childPath,
		sessionHeader("sess-child-scout", cwd)+"\n"+
			`{"type":"message","id":"omp-child-1","timestamp":"2026-10-05T10:01:30.000Z","message":{"role":"assistant","provider":"anthropic","api":"anthropic-messages","model":"claude-haiku-4-5","usage":{"input":300,"output":100,"reasoning":20,"cacheRead":400,"cacheWrite":10,"cost":{"total":0.003}}}}`+"\n",
	)
	agenttest.TouchFixture(t, childPath, base.Add(90*time.Second))

	cursors := make(map[string]agent.UsageScanCursor)
	var records []agent.UsageRecord
	var accounts []agent.UsageAccountInfo

	res1, err := (ompProvider{}).ScanUsageHistory(
		context.Background(),
		agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors},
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
	for _, c := range res1.UpdatedCursors {
		cursors[c.SourcePath] = c
	}

	// Verify deduplication across root JSONL + fork JSONL + client_usage DB.
	byKey := make(map[string]agent.UsageRecord, len(records))
	for _, r := range records {
		_, dup := byKey[r.DedupKey]
		require.False(t, dup, "duplicate dedup key %q emitted", r.DedupKey)
		byKey[r.DedupKey] = r
	}
	require.Len(t, byKey, 5, "expected omp-shared-1, omp-root-2, omp-fork-1, omp-child-1, and omp-client-only-1")

	shared := byKey["omp-shared-1"]
	assert.Equal(t, "sess-root", shared.AgentSessionID)
	assert.Empty(t, shared.ParentSessionID)
	assert.Equal(t, "omp:anthropic:org-7:acct-42", shared.AccountIdentityKey)
	assert.Equal(t, int64(300), shared.NonReasoningOutputTokens)
	assert.Equal(t, int64(100), shared.ReasoningTokens)
	assert.Equal(t, int64(30000), shared.CostUSDMicros)

	child := byKey["omp-child-1"]
	assert.Equal(t, "sess-child-scout", child.AgentSessionID)
	assert.Equal(t, "sess-root", child.ParentSessionID)
	assert.Equal(t, "Scout", child.SubagentRole)
	assert.Equal(t, int64(80), child.NonReasoningOutputTokens)
	assert.Equal(t, int64(20), child.ReasoningTokens)
	assert.Equal(t, int64(3000), child.CostUSDMicros)

	clientOnly := byKey["omp-client-only-1"]
	assert.Equal(t, "sess-aux", clientOnly.AgentSessionID)
	assert.Equal(t, "omp:openai-codex:email:"+providerkit.HashEmailForIdentity("bob@example.com"), clientOnly.AccountIdentityKey)
	assert.Equal(t, int64(600), clientOnly.UncachedInputTokens)
	assert.Equal(t, int64(200), clientOnly.NonReasoningOutputTokens)
	assert.Equal(t, int64(50), clientOnly.ReasoningTokens)
	assert.Equal(t, int64(15000), clientOnly.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, clientOnly.CostSource)

	// Verify emitted accounts contain canonical OAuth keys and zero raw PII.
	acctByKey := make(map[string]agent.UsageAccountInfo, len(accounts))
	for _, a := range accounts {
		acctByKey[a.IdentityKey] = a
		assert.NotContains(t, a.DisplayLabel, "Alice@Example.com")
		assert.NotContains(t, a.DisplayLabel, "bob@example.com")
	}
	require.Contains(t, acctByKey, "omp:anthropic:org-7:acct-42")
	require.Contains(t, acctByKey, "omp:openai-codex:email:"+providerkit.HashEmailForIdentity("bob@example.com"))

	// Incremental pass 2: append one JSONL entry and insert one new client_usage row.
	f, err := os.OpenFile(rootPath, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"message","id":"omp-root-3","timestamp":"2026-10-05T10:10:00.000Z","message":{"role":"assistant","provider":"anthropic","model":"claude-opus-4-6","usage":{"input":111,"output":22,"cost":{"total":0.004}}}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	db, err := sqlitedb.Open(dbPath, sqlitedb.Config{})
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO client_usage (entry_id, session_id, provider, api, model, credential_id, cwd, input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, cache_write_tokens, cost_usd, duration_ms, occurred_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"omp-client-only-2", "sess-aux", "anthropic", "anthropic-messages", "claude-sonnet-4-6", 1, cwd, 400, 100, 25, 0, 0, 0.006, 300, "2026-10-05T10:12:00Z",
	)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	var records2 []agent.UsageRecord
	res2, err := (ompProvider{}).ScanUsageHistory(
		context.Background(),
		agent.UsageScanQuery{HomeDir: home, Env: map[string]string{}, Cursors: cursors},
		func(r agent.UsageRecord) error {
			records2 = append(records2, r)
			return nil
		},
		nil,
	)
	require.NoError(t, err)
	for _, c := range res2.UpdatedCursors {
		cursors[c.SourcePath] = c
	}

	keys2 := make([]string, 0, len(records2))
	for _, r := range records2 {
		keys2 = append(keys2, r.DedupKey)
	}
	assert.ElementsMatch(t, []string{"omp-root-3", "omp-client-only-2"}, keys2)
}

// A read that stops early must report nothing, as a query that fails does. A part of the
// rows looks complete, and it hides a rate limit or an account.
func TestOMPReadersReportNothingAfterAReadThatStopsEarly(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	// Each view keeps the row order of its table, so SQLite returns one row and then fails.
	open := func(t *testing.T, views string) *sql.DB {
		return agenttest.NewFixtureDB(t, filepath.Join(t.TempDir(), "agent.db"), `
			CREATE TABLE raw (id INTEGER PRIMARY KEY, provider TEXT NOT NULL);
			INSERT INTO raw VALUES (1, 'anthropic'), (2, 'openai-codex'), (3, 'google');
		`+views)
	}
	const provider = `CASE WHEN id = %d THEN json('{') ELSE provider END AS provider`

	for _, test := range []struct {
		name   string
		broken int
	}{{"complete", 0}, {"stops early", 2}} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			db := open(t, fmt.Sprintf(`
				CREATE VIEW auth_credentials AS SELECT id AS rowid, id, `+provider+` FROM raw;
				CREATE VIEW auth_credential_blocks AS SELECT id AS rowid, id AS credential_id, `+provider+` FROM raw;
				CREATE VIEW usage_history AS SELECT id AS rowid, id AS credential_id, 'five_hour' AS window_id, 44.0 AS used_percent, `+provider+` FROM raw;
			`, test.broken, test.broken, test.broken))
			want := 3
			if test.broken != 0 {
				want = 0
			}
			byID, byProvider, accounts := readOMPCredentials(t.Context(), db)
			assert.Len(t, byID, want)
			assert.Len(t, byProvider, want)
			assert.Len(t, accounts, want)
			assert.Len(t, readOMPCredentialBlocks(t.Context(), db, nil, now), want)
			assert.Len(t, readOMPUsageHistory(t.Context(), db, nil, nil, now), want)
		})
	}
}
