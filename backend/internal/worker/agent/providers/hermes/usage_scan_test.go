package hermes

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

const sessionModelUsageDDL = `
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	source TEXT NOT NULL,
	chat_id TEXT,
	parent_session_id TEXT,
	started_at REAL NOT NULL,
	message_count INTEGER DEFAULT 0,
	cwd TEXT,
	title TEXT,
	last_activity_at REAL,
	archived INTEGER NOT NULL DEFAULT 0,
	hidden INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE session_model_usage (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL,
	provider TEXT,
	model TEXT,
	input_tokens INTEGER DEFAULT 0,
	output_tokens INTEGER DEFAULT 0,
	cache_read_tokens INTEGER DEFAULT 0,
	cache_write_tokens INTEGER DEFAULT 0,
	reasoning_tokens INTEGER DEFAULT 0,
	cost_usd REAL,
	timestamp REAL,
	latency_ms INTEGER DEFAULT 0
);
CREATE TABLE messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL,
	role TEXT NOT NULL,
	model TEXT,
	input_tokens INTEGER DEFAULT 0,
	output_tokens INTEGER DEFAULT 0,
	cache_read_tokens INTEGER DEFAULT 0,
	cache_write_tokens INTEGER DEFAULT 0,
	reasoning_tokens INTEGER DEFAULT 0,
	cost_usd REAL,
	timestamp REAL
);`

func startRigWithProfile(t *testing.T, gateway *fakeGateway, profileDir string, opts agent.Options) *rig {
	t.Helper()
	if opts.AgentID == "" {
		opts.AgentID = "agent-1"
	}
	if opts.WorkingDir == "" {
		opts.WorkingDir = t.TempDir()
	}
	r := &rig{t: t, gateway: gateway, sink: &agenttest.ControlSink{}, clock: testutil.NewQuartzMock(t)}
	r.sink.Plugin = hermesProvider{}
	r.agent = newAgent(opts, agent.NewProviderServices(r.sink), hermesCLI{}, r.clock)
	dial := func(ctx context.Context) (*websocket.Conn, attachment, error) {
		conn, verdict, err := gateway.dial(ctx)
		if err != nil {
			return nil, attachment{}, err
		}
		verdict.Endpoint.ProfileID = profileDir
		return conn, verdict, nil
	}
	r.agent.gateway = newGatewayClient(opts.AgentID, dial, gatewayHooks{
		event: r.agent.handleEvent, request: r.agent.handleRequest, resumed: r.agent.resumeConnection, failed: r.agent.failConnection,
	}, r.clock, 0)
	ctx := testutil.WallClockContext(t)
	require.NoError(t, r.agent.gateway.start(r.agent.ctx, ctx))
	t.Cleanup(r.agent.Stop)
	require.NoError(t, r.agent.begin(ctx, opts, nil))
	r.settle()
	return r
}

func insertModelUsageRow(t *testing.T, db *sql.DB, sessionID, provider, model string, inTok, outTok, cacheRead, cacheWrite, reasoning int64, costUSD any, ts float64, latencyMS int64) int64 {
	t.Helper()
	res, err := db.Exec(`
INSERT INTO session_model_usage (
	session_id, provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, cost_usd, timestamp, latency_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, provider, model, inTok, outTok, cacheRead, cacheWrite, reasoning, costUSD, ts, latencyMS,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func TestHermesBug3PublishContextBroadcastsCostUSD(t *testing.T) {
	t.Parallel()
	r := newRig(t)

	// 1. Initial usage with both context and cost_usd.
	r.emit("session.usage", "a1", object{
		"usage": object{
			"context_used": 1000,
			"context_max":  128000,
			"cost_usd":     0.12,
			"input":        5000,
			"output":       1200,
		},
	})
	ctxVal, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	ctxMap := ctxVal.(map[string]any)
	assert.EqualValues(t, 1000, ctxMap[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 128000, ctxMap[contracts.ContextUsageFieldContextWindow])
	assert.EqualValues(t, 0, ctxMap[contracts.ContextUsageFieldInputTokens], "cumulative session input must not be stuffed into per-context bars")

	costVal, hasCost := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, hasCost, "publishContext must broadcast total_cost_usd when cost_usd is present")
	assert.InDelta(t, 0.12, costVal, 1e-9)

	// 2. Context unchanged, cost_usd changed.
	ctxCountBefore := len(r.sink.SessionInfoValues(contracts.SessionInfoKeyContextUsage))
	r.emit("session.usage", "a1", object{
		"usage": object{
			"context_used": 1000,
			"context_max":  128000,
			"cost_usd":     0.25,
		},
	})
	assert.Equal(t, ctxCountBefore, len(r.sink.SessionInfoValues(contracts.SessionInfoKeyContextUsage)), "unchanged context should not rebroadcast context_usage")
	costVal, hasCost = r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, hasCost)
	assert.InDelta(t, 0.25, costVal, 1e-9, "cost_usd update must broadcast even when context_used is unchanged")

	// 3. Context absent (nil), cost_usd changed.
	r.emit("session.usage", "a1", object{
		"usage": object{
			"cost_usd": 0.37,
		},
	})
	costVal, hasCost = r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, hasCost)
	assert.InDelta(t, 0.37, costVal, 1e-9, "cost_usd update must broadcast even when context_used is absent")

	// 4. Equal or negative cost_usd does not emit a duplicate or overwrite valid cost.
	costCountBefore := len(r.sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd))
	r.emit("session.usage", "a1", object{"usage": object{"cost_usd": 0.37}})
	r.emit("session.usage", "a1", object{"usage": object{"cost_usd": -0.5}})
	assert.Equal(t, costCountBefore, len(r.sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd)))
}

func TestHermesResumedSessionWatermarkAndLiveScanDedupParity(t *testing.T) {
	t.Parallel()
	profileDir := t.TempDir()
	workDir := filepath.Join(t.TempDir(), "repo")
	dbPath := filepath.Join(profileDir, "state.db")
	db := agenttest.NewFixtureDB(t, dbPath, sessionModelUsageDDL)

	_, err := db.Exec(`INSERT INTO sessions (id, source, chat_id, cwd, started_at, message_count) VALUES (?, 'local', ?, ?, 1000, 4)`, testSession, testSession, workDir)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO sessions (id, source, parent_session_id, cwd, started_at, message_count) VALUES ('child-1', 'subagent', ?, ?, 1050, 2)`, testSession, workDir)
	require.NoError(t, err)

	// Two historical rows committed before resume.
	row1 := insertModelUsageRow(t, db, testSession, "acme", "fast-1", 400, 100, 50, 10, 20, 0.015, 1700000100, 320)
	row2 := insertModelUsageRow(t, db, testSession, "acme", "fast-1", 500, 120, 60, 0, 15, 0.020, 1700000200, 410)
	require.EqualValues(t, 1, row1)
	require.EqualValues(t, 2, row2)

	// Subagent historical row.
	childRow := insertModelUsageRow(t, db, "child-1", "acme", "plain-1", 250, 80, 0, 0, 0, nil, 1700000250, 180)
	require.EqualValues(t, 3, childRow)

	gw := newFakeGateway(t)
	gw.reply(methodSessionResume, snapshotWith(object{
		"info": object{
			"model": "fast-1", "provider": "acme", "reasoning_effort": "medium", "yolo": false,
			"usage": object{"context_used": 900, "context_max": 128000, "cost_usd": 0.035, "input": 900, "output": 220},
		},
	}))

	r := startRigWithProfile(t, gw, profileDir, agent.Options{
		WorkingDir: workDir,
		Session:    agent.SessionInit{Kind: agent.SessionInitResume, SessionID: testSession},
	})

	// Resumed historical rows must NEVER be emitted as LEAPMUX_LIVE.
	assert.Empty(t, r.sink.UsageRecords(), "resumed session must not replay historical state.db rows as LEAPMUX_LIVE")
	costVal, hasCost := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, hasCost)
	assert.InDelta(t, 0.035, costVal, 1e-9)

	// Run 3 live turns, each committing one new row in session_model_usage.
	wantLiveIDs := make([]int64, 0, 3)
	for i := 1; i <= 3; i++ {
		adm := r.prompt("turn")
		rowID := insertModelUsageRow(t, db, testSession, "acme", "fast-1", int64(100*i), int64(30*i), int64(25*i), 5, 10, 0.01*float64(i), float64(1700000300+i*10), 250)
		wantLiveIDs = append(wantLiveIDs, rowID)
		r.finish(adm, "completed", object{
			"usage": object{
				"context_used": 900 + 100*i,
				"context_max":  128000,
				"cost_usd":     0.035 + 0.01*float64(i*(i+1)/2),
				"input":        900 + 100*i*(i+1)/2,
				"output":       220 + 30*i*(i+1)/2,
			},
		})
		r.settle()
	}

	liveRecords := r.sink.UsageRecords()
	require.Len(t, liveRecords, 3, "3 new turns must record exactly 3 new live UsageRecords")
	liveKeys := make(map[string]agent.UsageRecord, len(liveRecords))
	for i, rec := range liveRecords {
		wantKey := formatSessionRowDedupKey(testSession, wantLiveIDs[i])
		assert.Equal(t, wantKey, rec.DedupKey)
		assert.Equal(t, testSession, rec.AgentSessionID)
		assert.Equal(t, "acme/fast-1", rec.ModelID)
		assert.Equal(t, workDir, rec.WorkingDir)
		assert.EqualValues(t, int64(100*(i+1)), rec.UncachedInputTokens)
		assert.EqualValues(t, int64(30*(i+1)), rec.NonReasoningOutputTokens)
		assert.EqualValues(t, int64(25*(i+1)), rec.CacheReadTokens)
		assert.EqualValues(t, 5, rec.CacheWriteTokens)
		assert.EqualValues(t, 10, rec.ReasoningTokens)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rec.CostSource)
		assert.EqualValues(t, int64(10_000*(i+1)), rec.CostUSDMicros)
		liveKeys[rec.DedupKey] = rec
	}

	// Now scan the same state.db with ScanUsageHistory and verify canonical dedup_key parity.
	var scanned []agent.UsageRecord
	scanRes, err := (hermesProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env: map[string]string{"HERMES_HOME": profileDir},
	}, func(rec agent.UsageRecord) error {
		scanned = append(scanned, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, scanned, 6, "2 historical + 1 child + 3 live rows")
	require.Len(t, scanRes.UpdatedCursors, 1)
	assert.Equal(t, wantLiveIDs[2], scanRes.UpdatedCursors[0].LastRowID)

	matchedLive := 0
	var childFound bool
	for _, rec := range scanned {
		if liveRec, ok := liveKeys[rec.DedupKey]; ok {
			matchedLive++
			assert.Equal(t, liveRec.UncachedInputTokens, rec.UncachedInputTokens)
			assert.Equal(t, liveRec.NonReasoningOutputTokens, rec.NonReasoningOutputTokens)
			assert.Equal(t, liveRec.CostUSDMicros, rec.CostUSDMicros)
		}
		if rec.AgentSessionID == "child-1" {
			childFound = true
			assert.Equal(t, testSession, rec.ParentSessionID)
			assert.Equal(t, "subagent", rec.SubagentRole)
			assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rec.CostSource)
		}
	}
	assert.Equal(t, 3, matchedLive, "all 3 live rows must share exact dedup_key with scanner")
	assert.True(t, childFound, "subagent row must carry parent_session_id")

	// Incremental rescan with cursor emits nothing until a new row is appended.
	cursors := map[string]agent.UsageScanCursor{
		scanRes.UpdatedCursors[0].SourcePath: scanRes.UpdatedCursors[0],
	}
	var secondPass []agent.UsageRecord
	scanRes2, err := (hermesProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:     map[string]string{"HERMES_HOME": profileDir},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		secondPass = append(secondPass, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	assert.Empty(t, secondPass)
	assert.Empty(t, scanRes2.UpdatedCursors)

	// Append row 7 and rescan.
	row7 := insertModelUsageRow(t, db, testSession, "acme", "fast-1", 77, 11, 0, 0, 0, 0.002, 1700000500, 90)
	var thirdPass []agent.UsageRecord
	scanRes3, err := (hermesProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:     map[string]string{"HERMES_HOME": profileDir},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		thirdPass = append(thirdPass, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, thirdPass, 1)
	assert.Equal(t, formatSessionRowDedupKey(testSession, row7), thirdPass[0].DedupKey)
	require.Len(t, scanRes3.UpdatedCursors, 1)
	assert.Equal(t, row7, scanRes3.UpdatedCursors[0].LastRowID)
}

func TestHermesFallbackDeltaTrackerWhenStateDBAbsentAndSessionReset(t *testing.T) {
	t.Parallel()
	// Empty profileDir with NO state.db triggers the seeded monotonic delta fallback.
	profileDir := t.TempDir()
	gw := newFakeGateway(t)
	gw.reply(methodSessionResume, snapshotWith(object{
		"info": object{
			"model": "fast-1", "provider": "acme", "reasoning_effort": "medium", "yolo": false,
			"usage": object{
				"context_used": 1000,
				"context_max":  128000,
				"input":        5000,
				"output":       1000,
				"cache_read":   500,
				"cost_usd":     0.25,
			},
		},
	}))

	r := startRigWithProfile(t, gw, profileDir, agent.Options{
		Session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: testSession},
	})

	// Resume must seed fallback baseline without emitting RecordUsage.
	assert.Empty(t, r.sink.UsageRecords(), "adoptActivity must seed cumulative baseline without emitting RecordUsage")

	// Emit 3 cumulative turns; verify monotonic deltas (zero O(N^2) overcounting).
	turns := []struct {
		in, out, cacheRead int64
		cost               float64
		wantIn, wantOut    int64
		wantCacheRead      int64
		wantCostMicros     int64
	}{
		{5600, 1200, 700, 0.30, 600, 200, 200, 50_000},
		{6100, 1500, 800, 0.35, 500, 300, 100, 50_000},
		{6400, 1700, 800, 0.38, 300, 200, 0, 30_000},
	}
	for _, tc := range turns {
		adm := r.prompt("step")
		r.finish(adm, "completed", object{
			"usage": object{
				"context_used": 1200,
				"context_max":  128000,
				"input":        tc.in,
				"output":       tc.out,
				"cache_read":   tc.cacheRead,
				"cost_usd":     tc.cost,
			},
		})
		r.settle()
	}

	records := r.sink.UsageRecords()
	require.Len(t, records, 3)
	for i, tc := range turns {
		assert.EqualValues(t, tc.wantIn, records[i].UncachedInputTokens, "turn %d input delta", i+1)
		assert.EqualValues(t, tc.wantOut, records[i].NonReasoningOutputTokens, "turn %d output delta", i+1)
		assert.EqualValues(t, tc.wantCacheRead, records[i].CacheReadTokens, "turn %d cache_read delta", i+1)
		assert.EqualValues(t, tc.wantCostMicros, records[i].CostUSDMicros, "turn %d cost delta", i+1)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, records[i].CostSource)
	}

	// Session reset clears cumulative baseline so new small counters emit cleanly.
	r.emit(contracts.HermesEventSessionUpdated, "", object{"operation": "reset"})
	r.settle()

	adm := r.prompt("after reset")
	r.finish(adm, "completed", object{
		"usage": object{
			"context_used": 200,
			"context_max":  128000,
			"input":        200,
			"output":       50,
			"cost_usd":     0.01,
		},
	})
	r.settle()

	records = r.sink.UsageRecords()
	require.Len(t, records, 4)
	assert.EqualValues(t, 200, records[3].UncachedInputTokens)
	assert.EqualValues(t, 50, records[3].NonReasoningOutputTokens)
	assert.EqualValues(t, 10_000, records[3].CostUSDMicros)
}

func TestHermesScanUsageHistoryMessagesFallback(t *testing.T) {
	t.Parallel()
	profileDir := t.TempDir()
	dbPath := filepath.Join(profileDir, "state.db")
	db := agenttest.NewFixtureDB(t, dbPath, sessionModelUsageDDL)

	_, err := db.Exec(`INSERT INTO sessions (id, source, cwd, started_at, message_count) VALUES ('s-modern', 'local', '/proj/a', 100, 1), ('s-legacy', 'cli', '/proj/b', 200, 1)`)
	require.NoError(t, err)
	insertModelUsageRow(t, db, "s-modern", "acme", "fast-1", 300, 50, 0, 0, 0, 0.01, 1700000100, 100)

	// Both sessions have rows in messages, but only s-legacy should be read from messages.
	_, err = db.Exec(`INSERT INTO messages (session_id, role, model, input_tokens, output_tokens, cost_usd, timestamp) VALUES
		('s-modern', 'assistant', 'acme/fast-1', 300, 50, 0.01, 1700000100),
		('s-legacy', 'user', '', 0, 0, NULL, 1700000190),
		('s-legacy', 'assistant', 'claude-sonnet-4', 800, 200, 0.02, 1700000200)`)
	require.NoError(t, err)

	var records []agent.UsageRecord
	res, err := (hermesProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env: map[string]string{"HERMES_HOME": profileDir},
	}, func(rec agent.UsageRecord) error {
		records = append(records, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	require.Len(t, records, 2, "s-modern from session_model_usage + s-legacy from messages (no double-counting)")
	assert.Equal(t, "s-modern:1", records[0].DedupKey)
	assert.Equal(t, "s-legacy:msg:3", records[1].DedupKey)
	assert.Equal(t, "/proj/b", records[1].WorkingDir)
	assert.EqualValues(t, 800, records[1].UncachedInputTokens)
	assert.EqualValues(t, 200, records[1].NonReasoningOutputTokens)
	assert.EqualValues(t, 20_000, records[1].CostUSDMicros)
	require.Len(t, res.UpdatedCursors, 2)

	// Missing state.db returns empty result without error.
	emptyRes, err := (hermesProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env: map[string]string{"HERMES_HOME": t.TempDir()},
	}, func(agent.UsageRecord) error {
		t.Fatal("unexpected record from missing state.db")
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	assert.Empty(t, emptyRes.UpdatedCursors)
}

func TestHermesPassiveQuotaAndLiveQuotaRefresher(t *testing.T) {
	t.Parallel()
	gw := newFakeGateway(t)
	resetMs := float64(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC).UnixMilli())
	gw.reply(methodBillingState, object{
		"account_id":     "acct-primary",
		"label":          "alice@example.com",
		"email":          "alice@example.com",
		"plan_tier":      "pro",
		"auth_mode":      "oauth",
		"org_name":       "Acme Corp",
		"currency":       "USD",
		"spent_usd":      12.5,
		"limit_usd":      50.0,
		"resets_on":      "2027-01-01",
		"resets_at_ms":   resetMs,
		"credit_balance": 37.5,
		"credit_limit":   50.0,
	})
	gw.reply(methodSubscriptionState, object{
		"plan_tier": "pro",
		"plan_gauge": object{
			"id":           "weekly",
			"label":        "Weekly Plan",
			"used_bp":      6400,
			"resets_at_ms": resetMs,
		},
	})
	gw.reply(methodUsageBars, object{
		"bars": []object{
			{"id": "five_hour", "label": "5h Window", "used_percent": 35.0, "window_duration_secs": 18000, "resets_at_ms": resetMs},
		},
	})
	gw.reply(methodModelOptions, object{
		"model":    "fast-1",
		"provider": "acme",
		"providers": []object{
			{
				"slug":   "acme",
				"name":   "Acme",
				"models": []string{"fast-1"},
				"usage": object{
					"accounts": []object{
						{
							"id": "work", "label": "Work Account", "email": "work@acme.io", "plan_tier": "team", "active": true,
							"bars": []object{{"id": "daily", "label": "Daily", "used_bp": 4200}},
						},
						{
							"id": "personal", "label": "Personal Account", "email": "me@personal.io", "plan_tier": "plus", "active": false,
							"bars": []object{{"id": "daily", "label": "Daily", "used_bp": 8100}},
						},
					},
				},
			},
		},
	})

	r := newRigWith(t, gw, agent.Options{})

	// 1. Passive quota via session.usage forwards both rate_limit and plan_gauge to RecordUsageQuota.
	r.emit("session.usage", "a1", object{
		"rate_limit": object{
			"requests_min": object{"limit": 100, "remaining": 15, "reset_seconds": 30, "captured_at": 1700000000},
		},
		"plan_gauge": object{
			"id":           "weekly",
			"label":        "Weekly",
			"used_bp":      8500,
			"resets_at_ms": resetMs,
		},
	})
	passiveQuotas := r.sink.UsageQuotas()
	require.Len(t, passiveQuotas, 1)
	require.Len(t, passiveQuotas[0].Observations, 2)
	assert.Equal(t, "requests_min", passiveQuotas[0].Observations[0].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, passiveQuotas[0].Observations[0].SourceProvenance)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, passiveQuotas[0].Observations[0].Status)
	assert.InDelta(t, 0.85, *passiveQuotas[0].Observations[0].Utilization, 1e-9)
	assert.Equal(t, "plan:weekly", passiveQuotas[0].Observations[1].BucketKey)
	assert.InDelta(t, 0.85, *passiveQuotas[0].Observations[1].Utilization, 1e-9)

	// 2. Active RefreshUsageQuota queries billing.state, subscription.state, usage.bars, and model.options.
	pollRes, err := r.agent.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.NotNil(t, pollRes.Account)
	assert.Equal(t, "hermes:acct-primary", pollRes.Account.IdentityKey)
	assert.Equal(t, "a***@example.com", pollRes.Account.EmailRedacted)
	assert.NotContains(t, pollRes.Account.DisplayLabel, "alice@example.com", "raw email must never be stored in display label")
	assert.Equal(t, "pro", pollRes.Account.PlanTier)
	assert.Equal(t, "Acme Corp", pollRes.Account.OrgName)

	byBucket := make(map[string]agent.UsageQuotaObservation, len(pollRes.Snapshots))
	for _, s := range pollRes.Snapshots {
		byBucket[s.BucketKey] = s
		assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, s.SourceProvenance)
	}
	require.Contains(t, byBucket, "billing:spend")
	assert.EqualValues(t, 12_500_000, byBucket["billing:spend"].AmountUsedMicros)
	assert.EqualValues(t, 50_000_000, byBucket["billing:spend"].AmountLimitMicros)
	require.Contains(t, byBucket, "billing:credits")
	require.Contains(t, byBucket, "plan:weekly")
	assert.InDelta(t, 0.64, *byBucket["plan:weekly"].Utilization, 1e-9)
	require.Contains(t, byBucket, "five_hour")
	assert.InDelta(t, 0.35, *byBucket["five_hour"].Utilization, 1e-9)
	require.Contains(t, byBucket, "acme:work:daily")
	assert.InDelta(t, 0.42, *byBucket["acme:work:daily"].Utilization, 1e-9)

	// Secondary multi-account entries from model.options providers[].usage are recorded via sink.
	extraAccounts := r.sink.UsageAccounts()
	require.Len(t, extraAccounts, 1)
	assert.Equal(t, "hermes:acme:personal", extraAccounts[0].IdentityKey)
	assert.Equal(t, "Personal Account", extraAccounts[0].DisplayLabel)
	assert.Equal(t, "m***@personal.io", extraAccounts[0].EmailRedacted)

	allQuotas := r.sink.UsageQuotas()
	require.Len(t, allQuotas, 2)
	assert.Equal(t, "hermes:acme:personal", allQuotas[1].AccountIdentityKey)
	require.Len(t, allQuotas[1].Observations, 1)
	assert.Equal(t, "acme:personal:daily", allQuotas[1].Observations[0].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, allQuotas[1].Observations[0].Status)
}

func TestHermesRefreshUsageQuotaToleratesMethodRefusals(t *testing.T) {
	t.Parallel()
	gw := newFakeGateway(t)
	gw.refuse(methodBillingState, "method_not_found")
	gw.refuse(methodSubscriptionState, "method_not_found")
	gw.reply(methodUsageBars, object{
		"bars": []object{{"id": "hourly", "label": "Hourly", "used_percent": 20.0}},
	})

	r := newRigWith(t, gw, agent.Options{})
	pollRes, err := r.agent.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.Len(t, pollRes.Snapshots, 1)
	assert.Equal(t, "hourly", pollRes.Snapshots[0].BucketKey)
	assert.InDelta(t, 0.20, *pollRes.Snapshots[0].Utilization, 1e-9)
}
