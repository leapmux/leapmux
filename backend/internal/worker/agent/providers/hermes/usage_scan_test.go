package hermes

import (
	"context"
	"database/sql"
	"maps"
	"os"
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

// sessionModelUsageDDL is the layout of Hermes 1.0.8. session_model_usage holds
// one row per session, model, and task, and Hermes adds each request to its row.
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
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	model TEXT NOT NULL,
	billing_provider TEXT NOT NULL DEFAULT '',
	billing_base_url TEXT NOT NULL DEFAULT '',
	billing_mode TEXT NOT NULL DEFAULT '',
	task TEXT NOT NULL DEFAULT '',
	api_call_count INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	estimated_cost_usd REAL NOT NULL DEFAULT 0,
	actual_cost_usd REAL NOT NULL DEFAULT 0,
	cost_status TEXT,
	cost_source TEXT,
	first_seen REAL,
	last_seen REAL,
	PRIMARY KEY (session_id, model, billing_provider, billing_base_url, billing_mode, task)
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
	r, opts := connectRigWithProfile(t, gateway, profileDir, opts)
	require.NoError(t, r.agent.begin(testutil.WallClockContext(t), opts, nil))
	r.settle()
	return r
}

// connectRigWithProfile connects an agent of the profile home profileDir and opens
// no session. It returns the options that begin takes.
func connectRigWithProfile(t *testing.T, gateway *fakeGateway, profileDir string, opts agent.Options) (*rig, agent.Options) {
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
	return r, opts
}

// modelUsage is what one request adds to a row of session_model_usage.
type modelUsage struct {
	session, model, task                            string
	input, output, cacheRead, cacheWrite, reasoning int64
	estimatedUSD, actualUSD                         float64
	at                                              float64
}

// addModelUsage writes one request with the statement of Hermes, and returns
// the row ID. A second request of the same model and task keeps the row ID.
func addModelUsage(t *testing.T, db *sql.DB, usage modelUsage) int64 {
	t.Helper()
	_, err := db.Exec(`
INSERT INTO session_model_usage (
	session_id, model, billing_provider, task, api_call_count, input_tokens, output_tokens,
	cache_read_tokens, cache_write_tokens, reasoning_tokens, estimated_cost_usd, actual_cost_usd, first_seen, last_seen
) VALUES (?, ?, 'acme', ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(session_id, model, billing_provider, billing_base_url, billing_mode, task) DO UPDATE SET
	api_call_count = api_call_count + excluded.api_call_count,
	input_tokens = input_tokens + excluded.input_tokens,
	output_tokens = output_tokens + excluded.output_tokens,
	cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
	cache_write_tokens = cache_write_tokens + excluded.cache_write_tokens,
	reasoning_tokens = reasoning_tokens + excluded.reasoning_tokens,
	estimated_cost_usd = estimated_cost_usd + excluded.estimated_cost_usd,
	actual_cost_usd = actual_cost_usd + excluded.actual_cost_usd,
	last_seen = excluded.last_seen`,
		usage.session, usage.model, usage.task, usage.input, usage.output, usage.cacheRead, usage.cacheWrite,
		usage.reasoning, usage.estimatedUSD, usage.actualUSD, usage.at, usage.at,
	)
	require.NoError(t, err)
	var rowID int64
	require.NoError(t, db.QueryRow(`SELECT rowid FROM session_model_usage WHERE session_id = ? AND model = ? AND task = ?`,
		usage.session, usage.model, usage.task).Scan(&rowID))
	return rowID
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
	assert.Len(t, r.sink.SessionInfoValues(contracts.SessionInfoKeyContextUsage), ctxCountBefore, "unchanged context should not rebroadcast context_usage")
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
	assert.Len(t, r.sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd), costCountBefore)
}

// scanHistory reads the usage history of one profile, and returns the records
// and the cursors for the next scan.
func scanHistory(t *testing.T, profileDir string, cursors map[string]agent.UsageScanCursor) ([]agent.UsageRecord, map[string]agent.UsageScanCursor) {
	t.Helper()
	var records []agent.UsageRecord
	result, err := (hermesProvider{}).ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Env:     map[string]string{"HERMES_HOME": profileDir},
		Cursors: cursors,
	}, func(rec agent.UsageRecord) error {
		records = append(records, rec)
		return nil
	}, func(agent.UsageAccountInfo) error { return nil })
	require.NoError(t, err)
	next := maps.Clone(cursors)
	if next == nil {
		next = make(map[string]agent.UsageScanCursor)
	}
	for _, cursor := range result.UpdatedCursors {
		next[cursor.SourcePath] = cursor
	}
	return records, next
}

// newUsageProfile creates a profile whose database holds the test session and
// one subagent of it.
func newUsageProfile(t *testing.T, workDir string) (string, *sql.DB) {
	t.Helper()
	profileDir := t.TempDir()
	db := agenttest.NewFixtureDB(t, filepath.Join(profileDir, "state.db"), sessionModelUsageDDL)
	_, err := db.Exec(`INSERT INTO sessions (id, source, cwd, started_at, message_count) VALUES (?, 'local', ?, 1000, 4)`, testSession, workDir)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO sessions (id, source, parent_session_id, cwd, started_at, message_count) VALUES ('child-1', 'subagent', ?, ?, 1050, 2)`, testSession, workDir)
	require.NoError(t, err)
	return profileDir, db
}

func TestEveryTurnGrowsTheUsageRowOfTheSession(t *testing.T) {
	t.Parallel()
	workDir := filepath.Join(t.TempDir(), "repo")
	profileDir, db := newUsageProfile(t, workDir)
	row := addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 900, output: 220, cacheRead: 110, cacheWrite: 10, reasoning: 35, estimatedUSD: 0.035, at: 1700000100})
	addModelUsage(t, db, modelUsage{session: "child-1", model: "plain-1", input: 250, output: 80, at: 1700000250})

	gateway := newFakeGateway(t)
	r := startRigWithProfile(t, gateway, profileDir, agent.Options{
		WorkingDir: workDir,
		Session:    agent.SessionInit{Kind: agent.SessionInitResume, SessionID: testSession},
	})
	assert.Empty(t, r.sink.UsageRecords(), "a resumed session must not record its history as live usage")

	for turn := int64(1); turn <= 3; turn++ {
		admission := r.prompt("turn")
		require.Equal(t, row, addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 100, output: 30, cacheRead: 25, cacheWrite: 5, reasoning: 10, estimatedUSD: 0.01, at: float64(1700000300 + turn)}))
		r.finish(admission, "completed", object{})
		r.settle()

		records := r.sink.UsageRecords()
		require.Len(t, records, int(turn), "turn %d must record its usage", turn)
		record := records[turn-1]
		assert.Equal(t, formatSessionRowDedupKey(testSession, row), record.DedupKey)
		assert.True(t, record.UpdateIfHigher, "the record holds the total of the row, so it must replace the former total")
		assert.Equal(t, workDir, record.WorkingDir)
		assert.Equal(t, time.Unix(1700000100, 0).UTC(), record.OccurredAt)
		assert.Equal(t, 900+100*turn, record.UncachedInputTokens)
		assert.Equal(t, 220+30*turn, record.NonReasoningOutputTokens)
		assert.Equal(t, 110+25*turn, record.CacheReadTokens)
		assert.Equal(t, 10+5*turn, record.CacheWriteTokens)
		assert.Equal(t, 35+10*turn, record.ReasoningTokens)
		assert.Equal(t, 35_000+10_000*turn, record.CostUSDMicros)
		assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, record.CostSource)
	}

	scanned, _ := scanHistory(t, profileDir, nil)
	require.Len(t, scanned, 2)
	assert.Equal(t, r.sink.UsageRecords()[2], scanned[0], "a scan must give the record of the last turn, so that the ledger counts it once")
	assert.Equal(t, testSession, scanned[1].ParentSessionID)
	assert.Equal(t, "subagent", scanned[1].SubagentRole)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, scanned[1].CostSource)
}

func TestTheHistoryScanReadsARowThatGrew(t *testing.T) {
	t.Parallel()
	profileDir, db := newUsageProfile(t, "/repo")
	// The database file is older than each request, because SQLite writes to the
	// write-ahead log first.
	dbPath := filepath.Join(profileDir, "state.db")
	fileTime := time.Unix(1700000000, 0)
	require.NoError(t, os.Chtimes(dbPath, fileTime, fileTime))
	addModelUsage(t, db, modelUsage{session: "child-1", model: "plain-1", input: 7, at: 1600000000})
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 100, at: 1700000100})
	require.NoError(t, os.Chtimes(dbPath, fileTime, fileTime))
	first, cursors := scanHistory(t, profileDir, nil)
	require.Len(t, first, 2)

	// The second request keeps the row ID. The new task gets a row of its own.
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 40, at: 1700000200})
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", task: "title_generation", input: 3, at: 1700000201})
	second, cursors := scanHistory(t, profileDir, cursors)
	require.Len(t, second, 2, "the old row of the subagent did not change")
	assert.EqualValues(t, 140, second[0].UncachedInputTokens)
	assert.Equal(t, first[1].DedupKey, second[0].DedupKey)
	assert.True(t, second[0].UpdateIfHigher)
	assert.EqualValues(t, 3, second[1].UncachedInputTokens)

	// A checkpoint of the write-ahead log moves the time of the file forward.
	fileTime = time.Unix(1700009000, 0)
	require.NoError(t, os.Chtimes(dbPath, fileTime, fileTime))
	_, cursors = scanHistory(t, profileDir, cursors)
	assert.Equal(t, fileTime.UnixNano(), cursors[dbPath].FileMtimeNS)
	unchanged, _ := scanHistory(t, profileDir, cursors)
	assert.Empty(t, unchanged)
}

func TestTheSessionCostComesFromTheDatabase(t *testing.T) {
	t.Parallel()
	profileDir, db := newUsageProfile(t, "/repo")
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 900, estimatedUSD: 0.03, at: 1700000100})
	addModelUsage(t, db, modelUsage{session: "child-1", model: "plain-1", input: 250, estimatedUSD: 5, at: 1700000101})
	r := startRigWithProfile(t, newFakeGateway(t), profileDir, agent.Options{
		Session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: testSession},
	})
	costs := func() []any { return r.sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd) }
	assert.Equal(t, []any{0.03}, costs(), "a resumed session must show its cost before the first turn")

	admission := r.prompt("turn")
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 100, estimatedUSD: 0.01, at: 1700000300})
	r.finish(admission, "completed", object{})
	r.settle()
	assert.Equal(t, []any{0.03, 0.04}, costs())

	// A turn without a new cost publishes nothing.
	r.finish(r.prompt("free"), "completed", object{})
	r.settle()
	assert.Len(t, costs(), 2)

	// Hermes bills a request of a helper task to a row of its own. The billed cost of a row wins over its estimate.
	admission = r.prompt("title")
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", task: "title_generation", input: 5, estimatedUSD: 0.9, actualUSD: 0.02, at: 1700000400})
	r.finish(admission, "completed", object{})
	r.settle()
	assert.Equal(t, []any{0.03, 0.04, 0.06}, costs())
}

func TestTheSessionCostWaitsForTheWriterOfHermes(t *testing.T) {
	t.Parallel()
	profileDir, db := newUsageProfile(t, "/repo")
	r := startRigWithProfile(t, newFakeGateway(t), profileDir, agent.Options{})
	r.finish(r.prompt("turn"), "completed", object{})
	r.settle()
	_, hasCost := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.False(t, hasCost)

	// Hermes writes the usage on another thread, so the row can follow the end of the turn.
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 100, estimatedUSD: 0.01, at: 1700000300})
	r.advance(usageSettleDelay)
	r.settle()
	cost, hasCost := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	require.True(t, hasCost)
	assert.Equal(t, 0.01, cost)
	assert.Len(t, r.sink.UsageRecords(), 1)
}

func TestAnUnknownPriceGivesNoCost(t *testing.T) {
	t.Parallel()
	profileDir, db := newUsageProfile(t, "/repo")
	r := startRigWithProfile(t, newFakeGateway(t), profileDir, agent.Options{})
	admission := r.prompt("turn")
	addModelUsage(t, db, modelUsage{session: testSession, model: "local", input: 100, at: 1700000300})
	r.finish(admission, "completed", object{})
	r.settle()
	assert.Len(t, r.sink.UsageRecords(), 1)
	_, hasCost := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyTotalCostUsd)
	assert.False(t, hasCost, "Hermes stores zero for a price that it does not know")
}

func TestACostFromTheGatewayWinsOverTheDatabase(t *testing.T) {
	t.Parallel()
	profileDir, db := newUsageProfile(t, "/repo")
	r := startRigWithProfile(t, newFakeGateway(t), profileDir, agent.Options{})
	admission := r.prompt("turn")
	addModelUsage(t, db, modelUsage{session: testSession, model: "fast-1", input: 100, estimatedUSD: 0.01, at: 1700000300})
	r.finish(admission, "completed", object{"usage": object{"cost_usd": 0.5}})
	r.settle()
	assert.Equal(t, []any{0.5}, r.sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd))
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
		assert.Equal(t, tc.wantIn, records[i].UncachedInputTokens, "turn %d input delta", i+1)
		assert.Equal(t, tc.wantOut, records[i].NonReasoningOutputTokens, "turn %d output delta", i+1)
		assert.Equal(t, tc.wantCacheRead, records[i].CacheReadTokens, "turn %d cache_read delta", i+1)
		assert.Equal(t, tc.wantCostMicros, records[i].CostUSDMicros, "turn %d cost delta", i+1)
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
	addModelUsage(t, db, modelUsage{session: "s-modern", model: "fast-1", input: 300, output: 50, estimatedUSD: 0.01, at: 1700000100})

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
