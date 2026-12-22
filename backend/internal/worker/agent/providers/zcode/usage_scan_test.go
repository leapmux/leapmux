package zcode

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/util/oskeyring"
)

const zcodeModelUsageTestDDL = `
CREATE TABLE session (
	id TEXT PRIMARY KEY,
	parent_id TEXT,
	directory TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	time_created INTEGER NOT NULL DEFAULT 0,
	time_updated INTEGER,
	time_archived INTEGER
);
CREATE TABLE model_usage (
	session_id TEXT NOT NULL,
	query_source TEXT NOT NULL,
	logical_request_id TEXT NOT NULL,
	attempt_index INTEGER NOT NULL DEFAULT 0,
	provider_id TEXT NOT NULL DEFAULT '',
	model_id TEXT NOT NULL DEFAULT '',
	serving_model_id TEXT NOT NULL DEFAULT '',
	input_tokens INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd REAL NOT NULL DEFAULT 0,
	currency TEXT NOT NULL DEFAULT 'USD',
	latency_ms INTEGER NOT NULL DEFAULT 0,
	ttft_ms INTEGER NOT NULL DEFAULT 0,
	time_created INTEGER NOT NULL DEFAULT 0
);`

const zcodeLegacyMessageTestDDL = `
CREATE TABLE session (
	id TEXT PRIMARY KEY,
	parent_id TEXT,
	directory TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	time_created INTEGER NOT NULL DEFAULT 0,
	time_updated INTEGER,
	time_archived INTEGER
);
CREATE TABLE message (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	time_created INTEGER NOT NULL DEFAULT 0,
	time_updated INTEGER,
	data TEXT NOT NULL
);`

type zcodeStubStorageQuery struct {
	path string
	err  error
}

func (q zcodeStubStorageQuery) DatabasePath(context.Context, agent.StoredSessionQuery) (string, error) {
	return q.path, q.err
}

type zcodeTestRoundTripper func(*http.Request) (*http.Response, error)

func (f zcodeTestRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func zcodeHTTPResponse(status int, body string, headers map[string]string) *http.Response {
	h := http.Header{"Content-Type": []string{"application/json"}}
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func waitForZCodeUsageRecords(t *testing.T, sink *agenttest.Sink, want int) []agent.UsageRecord {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		records := sink.UsageRecords()
		if len(records) >= want {
			return records
		}
		time.Sleep(5 * time.Millisecond)
	}
	records := sink.UsageRecords()
	require.Len(t, records, want)
	return records
}

func insertZCodeModelUsageRow(
	t *testing.T,
	db *sql.DB,
	sessionID, querySource, logicalReqID string,
	attempt int,
	providerID, modelID string,
	input, cacheRead, cacheWrite, output, reasoning, total int64,
	costUSD float64,
	currency string,
	createdMS int64,
) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO model_usage (
			session_id, query_source, logical_request_id, attempt_index,
			provider_id, model_id, input_tokens, cache_read_tokens, cache_write_tokens,
			output_tokens, reasoning_tokens, total_tokens, cost_usd, currency, time_created
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, querySource, logicalReqID, attempt,
		providerID, modelID, input, cacheRead, cacheWrite,
		output, reasoning, total, costUSD, currency, createdMS,
	)
	require.NoError(t, err)
}

func TestZCodeLiveUsage_SingleRecordPerTurnAndFailedTurnCaptureAndScanParity(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "db.sqlite")
	db := agenttest.NewFixtureDB(t, dbPath, zcodeModelUsageTestDDL)
	_, err := db.Exec(`INSERT INTO session (id, parent_id, directory, time_created) VALUES ('sess-1', NULL, '/work/repo', 1700000000000)`)
	require.NoError(t, err)

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.Mu.Lock()
	a.usageDBPath = dbPath
	a.usageAccountIdentityKey = "zcode:zai:user-42"
	a.workingDir = "/work/repo"
	a.Mu.Unlock()

	// Start turn 1 and emit session.updated with per-request usage.
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"content":"Hi","querySource":"main_turn","stopReason":"end_turn","usage":{"inputTokens":1000,"outputTokens":200,"cacheReadTokens":300,"cacheWriteTokens":100,"totalTokens":1200}}`))
	// session.updated must update ephemeral context_usage only, never calling RecordUsage.
	assert.Empty(t, sink.UsageRecords(), "session.updated must never call RecordUsage")

	// Commit the model_usage row before turn.completed arrives.
	insertZCodeModelUsageRow(t, db, "sess-1", "main_turn", "req-1", 0,
		"builtin:zai-coding-plan", "GLM-5.3",
		1000, 300, 100, 200, 50, 1200, 0.025, "USD", 1700000005000)

	// Emit turn.completed with totals; only the model_usage row should be recorded (once).
	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventTurnCompleted,
		`{"resultType":"completed","usage":{"inputTokens":1000,"outputTokens":200,"cacheReadTokens":300,"cacheWriteTokens":100,"totalTokens":1200}}`))

	records := waitForZCodeUsageRecords(t, sink, 1)
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, "main_turn:req-1:0", rec.DedupKey)
	assert.Equal(t, "sess-1", rec.AgentSessionID)
	assert.Equal(t, "zcode:zai:user-42", rec.AccountIdentityKey)
	assert.Equal(t, "builtin:zai-coding-plan/GLM-5.3", rec.ModelID)
	assert.Equal(t, "/work/repo", rec.WorkingDir)
	assert.Equal(t, int64(600), rec.UncachedInputTokens, "cache-inclusive input 1000 - 300 - 100 = 600")
	assert.Equal(t, int64(300), rec.CacheReadTokens)
	assert.Equal(t, int64(100), rec.CacheWriteTokens)
	assert.Equal(t, int64(150), rec.NonReasoningOutputTokens, "reasoning-inclusive output 200 - 50 = 150")
	assert.Equal(t, int64(50), rec.ReasoningTokens)
	assert.Equal(t, int64(25000), rec.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED, rec.CostSource)

	// Start turn 2, commit a partial-turn model_usage row with non-USD currency, and emit turn.failed.
	a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-2", contracts.ZCodeEventTurnStarted, `{"turnNumber":2}`))
	insertZCodeModelUsageRow(t, db, "sess-1", "main_turn", "req-2", 1,
		"builtin:zai-coding-plan", "GLM-5.3",
		500, 100, 0, 80, 0, 580, 1.50, "CNY", 1700000010000)
	a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-2", contracts.ZCodeEventTurnFailed,
		`{"error":{"type":"rate_limit","message":"quota reached","retryable":false}}`))

	records = waitForZCodeUsageRecords(t, sink, 2)
	require.Len(t, records, 2)
	failedRec := records[1]
	assert.Equal(t, "main_turn:req-2:1", failedRec.DedupKey)
	assert.Equal(t, int64(400), failedRec.UncachedInputTokens)
	assert.Equal(t, int64(100), failedRec.CacheReadTokens)
	assert.Equal(t, int64(80), failedRec.NonReasoningOutputTokens)
	assert.Equal(t, int64(0), failedRec.CostUSDMicros, "non-USD currency must never be recorded as USD")
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, failedRec.CostSource)

	// Drain before running scanner check.
	a.usageRefresh.CloseAndWait()

	// Verify ScanUsageHistory produces exact dedup_key parity and advances last_rowid incrementally.
	provider := zcodeProvider{storageQuery: zcodeStubStorageQuery{path: dbPath}}
	var scanned []agent.UsageRecord
	res, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Clock: quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		scanned = append(scanned, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, scanned, 2)
	assert.Equal(t, records[0].DedupKey, scanned[0].DedupKey)
	assert.Equal(t, records[1].DedupKey, scanned[1].DedupKey)
	require.Len(t, res.UpdatedCursors, 1)
	assert.Equal(t, int64(2), res.UpdatedCursors[0].LastRowID)

	// Re-scanning with saved cursor emits nothing.
	var secondPass []agent.UsageRecord
	res2, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Cursors: map[string]agent.UsageScanCursor{
			res.UpdatedCursors[0].SourcePath: res.UpdatedCursors[0],
		},
		Clock: quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		secondPass = append(secondPass, r)
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, secondPass)
	assert.Empty(t, res2.UpdatedCursors)
}

func TestZCodeLiveUsage_ResumedSessionWatermarkNeverReplaysHistoricalRows(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "db.sqlite")
	db := agenttest.NewFixtureDB(t, dbPath, zcodeModelUsageTestDDL)
	_, err := db.Exec(`INSERT INTO session (id, parent_id, directory, time_created) VALUES ('sess-1', NULL, '/work', 1700000000000)`)
	require.NoError(t, err)
	// Two historical rows committed before this resumed session started.
	insertZCodeModelUsageRow(t, db, "sess-1", "main_turn", "hist-1", 0, "zai", "GLM-5.3", 500, 0, 0, 50, 0, 550, 0, "USD", 1700000001000)
	insertZCodeModelUsageRow(t, db, "sess-1", "main_turn", "hist-2", 0, "zai", "GLM-5.3", 600, 0, 0, 60, 0, 660, 0, "USD", 1700000002000)

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.Mu.Lock()
	a.usageDBPath = dbPath
	a.Mu.Unlock()

	// Seed watermark before first live turn (mirrors Start on resume).
	a.seedZCodeUsageWatermark(t.Context(), "sess-1")
	a.Mu.Lock()
	assert.Equal(t, int64(2), a.lastUsageRowID)
	a.Mu.Unlock()

	// New live turn commits rowid 3.
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-live", contracts.ZCodeEventTurnStarted, `{"turnNumber":3}`))
	insertZCodeModelUsageRow(t, db, "sess-1", "main_turn", "live-3", 0, "zai", "GLM-5.3", 700, 100, 0, 70, 0, 770, 0, "USD", 1700000003000)
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-live", contracts.ZCodeEventTurnCompleted, `{"resultType":"completed"}`))

	records := waitForZCodeUsageRecords(t, sink, 1)
	a.usageRefresh.CloseAndWait()
	require.Len(t, records, 1, "historical rows must never be replayed as LEAPMUX_LIVE")
	assert.Equal(t, "main_turn:live-3:0", records[0].DedupKey)
}

func TestZCodeLiveUsage_SyntheticFallbackWhenDatabasePathEmpty(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.Mu.Lock()
	a.model = "zai/GLM-5.3"
	a.workingDir = "/work"
	a.Mu.Unlock()

	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"content":"partial","querySource":"main_turn","stopReason":"end_turn","usage":{"inputTokens":200,"outputTokens":40,"cacheReadTokens":50,"cacheWriteTokens":10,"totalTokens":240}}`))
	assert.Empty(t, sink.UsageRecords(), "session.updated must never record durable usage")

	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventTurnCompleted,
		`{"resultType":"completed","usage":{"inputTokens":200,"outputTokens":40,"cacheReadTokens":50,"cacheWriteTokens":10,"totalTokens":240}}`))

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	assert.Equal(t, "sess-1:1", records[0].DedupKey)
	assert.Equal(t, int64(140), records[0].UncachedInputTokens)
	assert.Equal(t, int64(50), records[0].CacheReadTokens)
	assert.Equal(t, int64(10), records[0].CacheWriteTokens)
	assert.Equal(t, int64(40), records[0].NonReasoningOutputTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, records[0].CostSource)
}

func TestZCodeStopAndWait_DrainAsyncModelUsageReader(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"Stop", "Wait"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dbPath := filepath.Join(t.TempDir(), "db.sqlite")
			db := agenttest.NewFixtureDB(t, dbPath, zcodeModelUsageTestDDL)
			_, err := db.Exec(`INSERT INTO session (id, parent_id, directory, time_created) VALUES ('sess-1', NULL, '/work', 1700000000000)`)
			require.NoError(t, err)
			insertZCodeModelUsageRow(t, db, "sess-1", "main_turn", "req-drain", 0, "zai", "GLM-5.3", 100, 0, 0, 20, 0, 120, 0, "USD", 1700000001000)

			entered := make(chan struct{})
			release := make(chan struct{})
			var finished atomic.Bool

			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			a.Mu.Lock()
			a.usageDBPath = dbPath
			a.beforeLiveUsageRead = func() {
				close(entered)
				<-release
				finished.Store(true)
			}
			a.Mu.Unlock()

			a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
			a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventTurnCompleted, `{"resultType":"completed"}`))

			select {
			case <-entered:
			case <-testutil.WallClockContext(t).Done():
				t.Fatal("async model_usage reader did not start")
			}

			a.SimulateExitForTest()
			done := make(chan struct{})
			go func() {
				if mode == "Stop" {
					a.Stop()
				} else {
					_ = a.Wait()
				}
				close(done)
			}()

			// Stop/Wait must block while the async SQLite reader is still active.
			select {
			case <-done:
				t.Fatalf("%s returned before in-flight model_usage reader finished", mode)
			case <-time.After(30 * time.Millisecond):
			}

			close(release)
			select {
			case <-done:
			case <-testutil.WallClockContext(t).Done():
				t.Fatalf("%s did not unblock after async model_usage reader exited", mode)
			}
			assert.True(t, finished.Load())
			assert.False(t, a.usageRefresh.Run(zcodeLiveUsageWorkKey, func() {}), "closed CoalescingWork must refuse new work")
		})
	}
}

func TestZCodeScanUsageHistory_LegacyMessageTableFallback(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "legacy.sqlite")
	db := agenttest.NewFixtureDB(t, dbPath, zcodeLegacyMessageTestDDL)
	_, err := db.Exec(`INSERT INTO session (id, parent_id, directory, time_created) VALUES ('ses_old', NULL, '/legacy', 1700000000000)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO message (id, session_id, time_created, data) VALUES (?, ?, ?, ?)`,
		"msg_u1", "ses_old", 1700000001000, `{"role":"user","text":"hello"}`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO message (id, session_id, time_created, data) VALUES (?, ?, ?, ?)`,
		"msg_a1", "ses_old", 1700000002000,
		`{"role":"assistant","providerID":"builtin:zai-coding-plan","modelID":"GLM-5.3","cost":0.012,"tokens":{"input":800,"output":120,"reasoning":30,"cache":{"read":200,"write":50}},"time":{"created":1700000002000,"completed":1700000003500}}`)
	require.NoError(t, err)

	provider := zcodeProvider{storageQuery: zcodeStubStorageQuery{path: dbPath}}
	var records []agent.UsageRecord
	res, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
		Clock: quartz.NewMock(t),
	}, func(r agent.UsageRecord) error {
		records = append(records, r)
		return nil
	}, nil)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "ses_old:msg_a1", records[0].DedupKey)
	assert.Equal(t, "builtin:zai-coding-plan/GLM-5.3", records[0].ModelID)
	assert.Equal(t, "/legacy", records[0].WorkingDir)
	assert.Equal(t, int64(800), records[0].UncachedInputTokens)
	assert.Equal(t, int64(200), records[0].CacheReadTokens)
	assert.Equal(t, int64(50), records[0].CacheWriteTokens)
	assert.Equal(t, int64(120), records[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(30), records[0].ReasoningTokens)
	assert.Equal(t, int64(12000), records[0].CostUSDMicros)
	assert.Equal(t, int64(1500), records[0].LatencyMS)
	require.Len(t, res.UpdatedCursors, 1)
	assert.Equal(t, dbPath+zcodeLegacyMsgCursorSuffix, res.UpdatedCursors[0].SourcePath)
	assert.Equal(t, int64(2), res.UpdatedCursors[0].LastRowID)
}

func TestZCodePollUsageQuota_LockedKeyringSkipsWithoutPrompt(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	credDir := filepath.Join(home, ".zcode", "v2")
	require.NoError(t, os.MkdirAll(credDir, 0o700))
	credPath := filepath.Join(credDir, "credentials.json")
	require.NoError(t, os.WriteFile(filepath.Join(credDir, zcodeCredentialSourceFile), []byte(zcodeCredentialOSSourceMarker), 0o600))

	osKey := [32]byte{1, 2, 3, 4}
	rawCreds, err := json.Marshal(map[string]string{
		zcodeOAuthAccessTokenKey("zai"): zcodeTestEncryptV2Credential(t, osKey, zcodeCredentialSourceOS, "secret-oauth-token"),
		zcodeOAuthUserInfoKey("zai"):    `{"user_id":"uid-locked","name":"Locked User","email":"locked@example.com"}`,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(credPath, rawCreds, 0o600))

	var keyringReads atomic.Int32
	var httpCalls atomic.Int32
	store := zcodeCredentialStore{
		path:    credPath,
		homeDir: home,
		osKeyProbe: func(string, string) oskeyring.AccessState {
			return oskeyring.AccessMayPrompt
		},
		osKeyReader: func(context.Context, string, string) (string, bool, error) {
			keyringReads.Add(1)
			t.Fatal("background quota polling must never trigger an OS Keychain read when AccessMayPrompt")
			return "", false, nil
		},
		osKeyCache: &zcodeOSKeyCache{},
	}
	client := newZCodeStartPlanHTTPClient(zcodeTestRoundTripper(func(*http.Request) (*http.Response, error) {
		httpCalls.Add(1)
		return zcodeHTTPResponse(http.StatusOK, `{}`, nil), nil
	}))

	res, err := pollZCodeUsageQuota(t.Context(), zcodeQuotaPollConfig{
		homeDir:     home,
		credentials: store,
		identity:    zcodeTestIdentity,
		httpClient:  client,
		endpoints:   zcodeProductionAccountEndpoints,
		now:         time.Unix(1797000000, 0).UTC(),
	})
	require.NoError(t, err)
	assert.Zero(t, keyringReads.Load(), "locked keyring must not be read")
	assert.Zero(t, httpCalls.Load(), "no HTTP call when only encrypted credentials are locked")
	assert.Empty(t, res.Snapshots)
	// Plaintext non-secret user_info is still extracted with redacted email.
	require.NotNil(t, res.Account)
	assert.Equal(t, "zcode:zai:uid-locked", res.Account.IdentityKey)
	assert.Equal(t, "l***@example.com", res.Account.EmailRedacted)
}

func TestZCodePollUsageQuota_ParsesCodingPlanLimitsBoosterMCPAndBillingBalance(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	store := zcodeTestCredentialStore(t, map[string]string{
		zcodeCredentialActiveProvider:   "zai",
		zcodeOAuthAccessTokenKey("zai"): "coding-plan-oauth-token",
		zcodeCredentialZCodeJWT:         "start-plan-jwt-token",
		zcodeOAuthUserInfoKey("zai"):    `{"user_id":"user-99","name":"Trustin","email":"trustin@example.com"}`,
	})

	const quotaLimitJSON = `{
		"code": 200,
		"success": true,
		"data": {
			"level": "pro",
			"limits": [
				{"type": "TOKENS_LIMIT", "unit": 3, "number": 5, "percentage": 79, "nextResetTime": 1797018000000},
				{"type": "TOKENS_LIMIT", "unit": 6, "number": 1, "percentage": 35, "nextResetTime": 1797600000000},
				{"type": "TIME_LIMIT", "unit": 5, "number": 1, "usage": 1000, "currentValue": 250, "remaining": 750, "percentage": 25, "nextResetTime": 1799000000000}
			],
			"boosterPack": {"usage": 500, "currentValue": 120, "remaining": 380, "percentage": 24, "currency": "CREDITS"}
		}
	}`
	const billingBalanceJSON = `{
		"code": 0,
		"data": {
			"server_time": 1797000000,
			"plans": [{"plan_id": "zcode-start-plan", "user_plan_id": "up-1", "name": "Start Plan", "status": "active", "ends_at": 1800000000}],
			"balances": [{"plan_id": "zcode-start-plan", "user_plan_id": "up-1", "show_name": "GLM-5.3", "total": 100, "used": 40, "remaining": 60, "currency": "USD"}]
		}
	}`

	client := newZCodeStartPlanHTTPClient(zcodeTestRoundTripper(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case zcodeCodingPlanQuotaLimitPath:
			assert.Equal(t, "Bearer coding-plan-oauth-token", r.Header.Get("Authorization"))
			return zcodeHTTPResponse(http.StatusOK, quotaLimitJSON, nil), nil
		case zcodeStartPlanBalancePath:
			assert.Equal(t, "Bearer start-plan-jwt-token", r.Header.Get("Authorization"))
			return zcodeHTTPResponse(http.StatusOK, billingBalanceJSON, nil), nil
		default:
			t.Fatalf("unexpected HTTP path %s", r.URL.Path)
			return nil, nil
		}
	}))

	now := time.Unix(1797000000, 0).UTC()
	res, err := pollZCodeUsageQuota(t.Context(), zcodeQuotaPollConfig{
		homeDir:     home,
		credentials: store,
		identity:    zcodeTestIdentity,
		httpClient:  client,
		endpoints:   zcodeProductionAccountEndpoints,
		now:         now,
	})
	require.NoError(t, err)
	require.NotNil(t, res.Account)
	assert.Equal(t, "zcode:zai:user-99", res.Account.IdentityKey)
	assert.Equal(t, "Trustin", res.Account.DisplayLabel)
	assert.Equal(t, "t***@example.com", res.Account.EmailRedacted)
	assert.Equal(t, "pro", res.Account.PlanTier)
	assert.Equal(t, "oauth", res.Account.AuthMode)

	byBucket := map[string]agent.UsageQuotaObservation{}
	for _, obs := range res.Snapshots {
		byBucket[obs.BucketKey] = obs
	}
	require.Len(t, byBucket, 5)

	fiveHour := byBucket["coding-plan:five_hour"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, fiveHour.PrimitiveKind)
	assert.Equal(t, contracts.RateLimitTypeFiveHour, fiveHour.RateLimitType)
	assert.Equal(t, int64(18000), fiveHour.WindowDurationSecs)
	require.NotNil(t, fiveHour.Utilization)
	assert.InDelta(t, 0.79, *fiveHour.Utilization, 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, fiveHour.Status)

	sevenDay := byBucket["coding-plan:seven_day"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, sevenDay.PrimitiveKind)
	assert.Equal(t, contracts.RateLimitTypeSevenDay, sevenDay.RateLimitType)
	assert.Equal(t, int64(604800), sevenDay.WindowDurationSecs)
	require.NotNil(t, sevenDay.Utilization)
	assert.InDelta(t, 0.35, *sevenDay.Utilization, 1e-9)

	mcp := byBucket["coding-plan:mcp"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, mcp.PrimitiveKind)
	assert.Equal(t, int64(250_000_000), mcp.AmountUsedMicros)
	assert.Equal(t, int64(1_000_000_000), mcp.AmountLimitMicros)
	assert.Equal(t, "CALLS", mcp.AmountCurrency)

	booster := byBucket["coding-plan:booster_pack"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, booster.PrimitiveKind)
	assert.Equal(t, int64(120_000_000), booster.AmountUsedMicros)
	assert.Equal(t, int64(500_000_000), booster.AmountLimitMicros)
	assert.Equal(t, "CREDITS", booster.AmountCurrency)

	balance := byBucket["billing-balance:up-1:glm-5.3"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, balance.PrimitiveKind)
	assert.Equal(t, int64(40_000_000), balance.AmountUsedMicros)
	assert.Equal(t, int64(100_000_000), balance.AmountLimitMicros)
	assert.Equal(t, "USD", balance.AmountCurrency)
	require.NotNil(t, balance.ResetsAt)
	assert.Equal(t, time.Unix(1800000000, 0).UTC(), *balance.ResetsAt)
}

func TestZCodePollUsageQuota_HonorsRetryAfterOn429(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	store := zcodeTestCredentialStore(t, map[string]string{
		zcodeOAuthAccessTokenKey("zai"): "coding-plan-oauth-token",
	})
	client := newZCodeStartPlanHTTPClient(zcodeTestRoundTripper(func(*http.Request) (*http.Response, error) {
		return zcodeHTTPResponse(http.StatusTooManyRequests, `{"msg":"too many requests"}`, map[string]string{"Retry-After": "120"}), nil
	}))
	now := time.Unix(1797000000, 0).UTC()
	res, err := pollZCodeUsageQuota(t.Context(), zcodeQuotaPollConfig{
		homeDir:     home,
		credentials: store,
		identity:    zcodeTestIdentity,
		httpClient:  client,
		endpoints:   zcodeProductionAccountEndpoints,
		now:         now,
	})
	require.Error(t, err)
	assert.Equal(t, now.Add(120*time.Second), res.RetryAfter)
}
