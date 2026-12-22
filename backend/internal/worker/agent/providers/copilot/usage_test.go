package copilot

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func marshalCopilotSessionEvent(t *testing.T, sessionID string, event map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  contracts.CopilotMethodSessionEvent,
		"params": map[string]any{
			"sessionId": sessionID,
			"event":     event,
		},
	})
	require.NoError(t, err)
	return raw
}

func TestCopilotAssistantUsageRecordsTokensCreditsAndQuota(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.opts.WorkingDir = "/workspace/project"

	frame := marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"id":        "usage-evt-1",
		"type":      contracts.CopilotEventAssistantUsage,
		"timestamp": "2026-11-04T12:39:28.589Z",
		"ephemeral": true,
		"data": map[string]any{
			"model":              "gpt-6-luna",
			"inputTokens":        1000,
			"cacheReadTokens":    600,
			"cacheWriteTokens":   150,
			"outputTokens":       300,
			"reasoningTokens":    100,
			"totalNanoAiu":       1500000000,
			"duration":           1850,
			"timeToFirstTokenMs": 412.6,
			"accounting": map[string]any{
				"sourceSessionId": "sess-acct-1",
				"sequence":        7,
			},
			"quotaSnapshots": map[string]any{
				"premium_interactions": map[string]any{
					"isUnlimitedEntitlement":         false,
					"entitlementRequests":            300,
					"usedRequests":                   219,
					"remainingPercentage":            27,
					"overage":                        0,
					"usageAllowedWithExhaustedQuota": false,
					"resetDate":                      "2026-10-01T00:00:00Z",
				},
				"chat": map[string]any{
					"remainingPercentage":   60,
					"windowDurationSeconds": 18000,
				},
				"ai_credits": map[string]any{
					"usedNanoAiu":  740000000000,
					"limitNanoAiu": 1500000000000,
					"resetDate":    "2026-11-01",
				},
			},
		},
	})

	a.HandleOutput(frame)

	assert.Empty(t, sink.Messages(), "assistant.usage must not create a transcript row")

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, "sess-acct-1:7", rec.DedupKey)
	assert.Equal(t, "session-1", rec.AgentSessionID)
	assert.Empty(t, rec.ParentSessionID)
	assert.Equal(t, "gpt-6-luna", rec.ModelID)
	assert.Equal(t, "/workspace/project", rec.WorkingDir)
	assert.Equal(t, int64(250), rec.UncachedInputTokens)
	assert.Equal(t, int64(600), rec.CacheReadTokens)
	assert.Equal(t, int64(150), rec.CacheWriteTokens)
	assert.Equal(t, int64(200), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(100), rec.ReasoningTokens)
	assert.Equal(t, int64(1_500_000), rec.CreditsAmountMicros)
	assert.Equal(t, "AIC", rec.CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, rec.CostSource)
	assert.Equal(t, int64(1850), rec.LatencyMS)
	assert.Equal(t, int64(413), rec.TTFTMS)
	assert.Equal(t, time.Date(2026, 11, 4, 12, 39, 28, 589000000, time.UTC), rec.OccurredAt)

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 1)
	require.Len(t, quotas[0].Observations, 3)

	// Observations are sorted by BucketKey: ai_credits, chat, premium_interactions.
	aic := quotas[0].Observations[0]
	assert.Equal(t, "ai_credits", aic.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, aic.PrimitiveKind)
	assert.Equal(t, int64(740_000_000), aic.AmountUsedMicros)
	assert.Equal(t, int64(1_500_000_000), aic.AmountLimitMicros)
	assert.Equal(t, "AIC", aic.AmountCurrency)
	assert.Equal(t, "2026-11-01", aic.ResetsOn)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, aic.SourceProvenance)

	chat := quotas[0].Observations[1]
	assert.Equal(t, "chat", chat.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, chat.PrimitiveKind)
	require.NotNil(t, chat.Utilization)
	assert.InDelta(t, 0.4, *chat.Utilization, 1e-6)
	assert.Equal(t, int64(18000), chat.WindowDurationSecs)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, chat.Status)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, chat.SourceProvenance)

	premium := quotas[0].Observations[2]
	assert.Equal(t, "premium_interactions", premium.BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, premium.PrimitiveKind)
	require.NotNil(t, premium.Utilization)
	assert.InDelta(t, 0.73, *premium.Utilization, 1e-6)
	assert.Equal(t, int64(219_000_000), premium.AmountUsedMicros)
	assert.Equal(t, int64(300_000_000), premium.AmountLimitMicros)
	assert.Equal(t, "requests", premium.AmountCurrency)
	require.NotNil(t, premium.ResetsAt)
	assert.Equal(t, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), *premium.ResetsAt)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, premium.SourceProvenance)
}

func TestCopilotAssistantUsageUnpricedAndDedupFallbacks(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	// 1. Unpriced with event.ID fallback and over-subtracted cache/reasoning clamped to zero.
	a.HandleOutput(marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"id":   "evt-fallback-id",
		"type": contracts.CopilotEventAssistantUsage,
		"data": map[string]any{
			"model":           "claude-sonnet-4.5",
			"inputTokens":     100,
			"cacheReadTokens": 150,
			"outputTokens":    40,
			"reasoningTokens": 80,
		},
	}))

	// 2. Nested copilotUsage.totalNanoAiu with no accounting and no event.ID -> session+seq fallback.
	a.HandleOutput(marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"type": contracts.CopilotEventAssistantUsage,
		"data": map[string]any{
			"model":        "gpt-6-luna",
			"inputTokens":  50,
			"outputTokens": 10,
			"copilotUsage": map[string]any{
				"totalNanoAiu": 250000000,
			},
		},
	}))

	records := sink.UsageRecords()
	require.Len(t, records, 2)

	assert.Equal(t, "evt-fallback-id", records[0].DedupKey)
	assert.Equal(t, int64(0), records[0].UncachedInputTokens)
	assert.Equal(t, int64(150), records[0].CacheReadTokens)
	assert.Equal(t, int64(0), records[0].NonReasoningOutputTokens)
	assert.Equal(t, int64(80), records[0].ReasoningTokens)
	assert.Equal(t, int64(0), records[0].CreditsAmountMicros)
	assert.Empty(t, records[0].CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, records[0].CostSource)

	assert.Equal(t, "session-1:1", records[1].DedupKey)
	assert.Equal(t, int64(250_000), records[1].CreditsAmountMicros)
	assert.Equal(t, "AIC", records[1].CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, records[1].CostSource)
}

func TestCopilotAssistantUsageSubagentAttribution(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "task-usage-1",
		"toolName":   contracts.CopilotToolTask,
		"arguments":  map[string]any{"name": "Reviewer", "prompt": "Check usage"},
	}))
	a.HandleOutput(nativeCopilotEvent(t, "sub-agent-1", contracts.CopilotEventSubagentStarted, map[string]any{
		"toolCallId":       "task-usage-1",
		"agentName":        "code-reviewer",
		"agentDisplayName": "Reviewer",
	}))
	row, ok := copilotBackgroundRow(t, sink, "sub-agent-1")
	require.True(t, ok)
	childSink := sink.Child(row.ChildAgentID)

	a.HandleOutput(marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"id":        "sub-usage-1",
		"agentId":   "sub-agent-1",
		"type":      contracts.CopilotEventAssistantUsage,
		"ephemeral": true,
		"data": map[string]any{
			"model":           "claude-haiku-4.5",
			"inputTokens":     500,
			"cacheReadTokens": 200,
			"outputTokens":    120,
			"totalNanoAiu":    500000000,
			"accounting": map[string]any{
				"sourceSessionId": "session-1",
				"sequence":        3,
			},
		},
	}))

	assert.Empty(t, sink.UsageRecords(), "subagent usage must route to its child sink")
	childRecords := childSink.UsageRecords()
	require.Len(t, childRecords, 1)
	rec := childRecords[0]
	assert.Equal(t, "session-1:3", rec.DedupKey)
	assert.Equal(t, "sub-agent-1", rec.AgentSessionID)
	assert.Equal(t, "session-1", rec.ParentSessionID)
	assert.Equal(t, "code-reviewer", rec.SubagentRole)
	assert.Equal(t, int64(300), rec.UncachedInputTokens)
	assert.Equal(t, int64(200), rec.CacheReadTokens)
	assert.Equal(t, int64(120), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(500_000), rec.CreditsAmountMicros)
	assert.Equal(t, "AIC", rec.CreditsUnit)
}

func TestCopilotSessionQuotaObservationRecordsPassiveQuotaWithoutTranscriptRow(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	// Map-shaped quota_observation.
	a.HandleOutput(marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"id":   "obs-1",
		"type": contracts.CopilotEventSessionQuotaObservation,
		"data": map[string]any{
			"quotaSnapshots": map[string]any{
				"premium_interactions": map[string]any{
					"entitlementRequests": 100,
					"usedRequests":        85,
					"remainingPercentage": 15,
					"resetDate":           "2026-12-01T00:00:00Z",
				},
			},
		},
	}))

	// Single-resource flat AI Credits quota_observation.
	a.HandleOutput(marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"id":   "obs-2",
		"type": contracts.CopilotEventSessionQuotaObservation,
		"data": map[string]any{
			"quotaKey":     "ai_credits",
			"usedNanoAiu":  1500000000000,
			"limitNanoAiu": 1500000000000,
		},
	}))

	assert.Empty(t, sink.Messages(), "session.quota_observation must not create transcript rows")

	quotas := sink.UsageQuotas()
	require.Len(t, quotas, 2)

	require.Len(t, quotas[0].Observations, 1)
	assert.Equal(t, "premium_interactions", quotas[0].Observations[0].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, quotas[0].Observations[0].PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, quotas[0].Observations[0].Status)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM, quotas[0].Observations[0].SourceProvenance)

	require.Len(t, quotas[1].Observations, 1)
	assert.Equal(t, "ai_credits", quotas[1].Observations[0].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, quotas[1].Observations[0].PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, quotas[1].Observations[0].Status)
	assert.Equal(t, int64(1_500_000_000), quotas[1].Observations[0].AmountUsedMicros)
	assert.Equal(t, int64(1_500_000_000), quotas[1].Observations[0].AmountLimitMicros)
	assert.Equal(t, "AIC", quotas[1].Observations[0].AmountCurrency)
}

func TestCopilotRefreshUsageQuotaAndGitHubAuthStatus(t *testing.T) {
	t.Parallel()

	h := newCopilotRuntimeHarness(t, map[string]string{
		"session.quota.refresh": `{
			"quotaSnapshots": {
				"premium_interactions": {
					"entitlementRequests": 300,
					"usedRequests": 120,
					"remainingPercentage": 60,
					"resetDate": "2026-12-01T00:00:00Z"
				},
				"chat": {
					"remainingPercentage": 80
				}
			}
		}`,
		"session.gitHubAuth.getStatus": `{
			"isAuthenticated": true,
			"host": "https://github.enterprise.local/",
			"login": "OctoCat",
			"email": "octo@example.com",
			"copilotPlan": "enterprise",
			"organization": "acme",
			"token_based_billing": true
		}`,
	}, nil)

	res, err := h.agent.RefreshUsageQuota(t.Context())
	require.NoError(t, err)

	require.NotNil(t, res.Account)
	assert.Equal(t, "copilot:gh:github.enterprise.local:octocat", res.Account.IdentityKey)
	assert.Equal(t, "OctoCat@github.enterprise.local", res.Account.DisplayLabel)
	assert.Equal(t, "o***@example.com", res.Account.EmailRedacted)
	assert.Equal(t, "enterprise", res.Account.PlanTier)
	assert.Equal(t, "token_based_billing", res.Account.AuthMode)
	assert.Equal(t, "acme", res.Account.OrgName)

	require.Len(t, res.Snapshots, 2)
	assert.Equal(t, "chat", res.Snapshots[0].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, res.Snapshots[0].PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, res.Snapshots[0].SourceProvenance)

	assert.Equal(t, "premium_interactions", res.Snapshots[1].BucketKey)
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, res.Snapshots[1].PrimitiveKind)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, res.Snapshots[1].SourceProvenance)

	assert.ElementsMatch(t, []string{"session.quota.refresh", "session.gitHubAuth.getStatus"}, h.methods())

	// Subsequent live usage and quota events inherit the resolved account identity key.
	h.agent.HandleOutput(marshalCopilotSessionEvent(t, "session-1", map[string]any{
		"id":   "after-auth",
		"type": contracts.CopilotEventAssistantUsage,
		"data": map[string]any{
			"model":        "gpt-6-luna",
			"inputTokens":  100,
			"outputTokens": 20,
			"quotaSnapshots": map[string]any{
				"chat": map[string]any{"remainingPercentage": 75},
			},
		},
	}))
	require.Len(t, h.sink.UsageRecords(), 1)
	assert.Equal(t, "copilot:gh:github.enterprise.local:octocat", h.sink.UsageRecords()[0].AccountIdentityKey)
	require.Len(t, h.sink.UsageQuotas(), 1)
	assert.Equal(t, "copilot:gh:github.enterprise.local:octocat", h.sink.UsageQuotas()[0].AccountIdentityKey)
}

func TestCopilotRefreshUsageQuotaFallsBackToQuotaGet(t *testing.T) {
	t.Parallel()

	t.Run("refresh rpc error falls back to quota.get", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, map[string]string{
			"session.quota.refresh": `{"error":{"code":-32601,"message":"method not found"}}`,
			"session.quota.get": `{
				"quotaSnapshots": {
					"ai_credits": {
						"usedCredits": 400,
						"limitCredits": 1000
					}
				}
			}`,
			"session.gitHubAuth.getStatus": `{
				"isAuthenticated": true,
				"login": "trustin",
				"copilot_plan": "individual_pro",
				"authType": "oauth",
				"token_based_billing": false
			}`,
		}, nil)

		res, err := h.agent.RefreshUsageQuota(t.Context())
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"session.quota.refresh", "session.quota.get", "session.gitHubAuth.getStatus"}, h.methods())
		require.NotNil(t, res.Account)
		assert.Equal(t, "copilot:gh:github.com:trustin", res.Account.IdentityKey)
		assert.Equal(t, "trustin", res.Account.DisplayLabel)
		assert.Equal(t, "individual_pro", res.Account.PlanTier)
		assert.Equal(t, "oauth", res.Account.AuthMode)
		require.Len(t, res.Snapshots, 1)
		assert.Equal(t, "ai_credits", res.Snapshots[0].BucketKey)
		assert.Equal(t, int64(400_000_000), res.Snapshots[0].AmountUsedMicros)
		assert.Equal(t, int64(1_000_000_000), res.Snapshots[0].AmountLimitMicros)
		assert.Equal(t, "AIC", res.Snapshots[0].AmountCurrency)
	})

	t.Run("empty refresh response triggers quota.get", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, map[string]string{
			"session.quota.refresh": `{"refreshed":true}`,
			"session.quota.get": `{
				"quotaSnapshots": {
					"chat": {"remainingPercentage": 90}
				}
			}`,
			"session.gitHubAuth.getStatus": `{"isAuthenticated":false}`,
		}, nil)

		res, err := h.agent.RefreshUsageQuota(t.Context())
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"session.quota.refresh", "session.quota.get", "session.gitHubAuth.getStatus"}, h.methods())
		assert.Nil(t, res.Account)
		require.Len(t, res.Snapshots, 1)
		assert.Equal(t, "chat", res.Snapshots[0].BucketKey)
	})

	t.Run("stopped agent returns error", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, nil, nil)
		h.stop()
		_, err := h.agent.RefreshUsageQuota(t.Context())
		require.Error(t, err)
	})
}

func setupCopilotTestStoreDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sqlitedb.Open(dbPath, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec(`
		CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			cwd TEXT
		);
		CREATE TABLE assistant_usage_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			turn_index INTEGER,
			agent_id TEXT,
			model TEXT NOT NULL,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			reasoning_tokens INTEGER,
			total_nano_aiu INTEGER,
			duration_ms INTEGER,
			time_to_first_token_ms REAL,
			output_ttft_ms REAL,
			copilot_usage_model TEXT,
			created_at TEXT
		);
	`)
	require.NoError(t, err)
	return db
}

func writeCopilotTestSessionFiles(t *testing.T, home, sessionID, cwd string, lines []map[string]any) string {
	t.Helper()
	dir := filepath.Join(home, copilotSessionStateDirName, sessionID)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, copilotWorkspaceFileName), []byte("id: "+sessionID+"\ncwd: "+cwd+"\n"), 0o600))

	eventsPath := filepath.Join(dir, copilotSessionEventsFile)
	var buf []byte
	for _, line := range lines {
		raw, err := json.Marshal(line)
		require.NoError(t, err)
		buf = append(buf, raw...)
		buf = append(buf, '\n')
	}
	require.NoError(t, os.WriteFile(eventsPath, buf, 0o600))
	return eventsPath
}

func TestCopilotScanUsageHistoryDatabaseAndEventsJSONL(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dbPath := filepath.Join(home, copilotSessionStoreDBFile)
	db := setupCopilotTestStoreDB(t, dbPath)

	_, err := db.Exec(`INSERT INTO sessions (id, cwd) VALUES ('sess-db', '/repo/db-app')`)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO assistant_usage_events
			(session_id, turn_index, agent_id, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, total_nano_aiu, duration_ms, time_to_first_token_ms, copilot_usage_model, created_at)
		VALUES
			('sess-db', 0, '', 'gpt-6-luna', 1000, 120, 600, 150, 20, 1500000000, 1797, 1661.71, '', '2026-11-04T12:39:28.589Z'),
			('sess-db', 0, 'child-1', 'claude-haiku-4.5', 500, 80, 100, 0, 0, 250000000, 600, 210.2, 'claude-haiku-4-5-20251001', '2026-11-04T12:39:30.000Z')
	`)
	require.NoError(t, err)

	// sess-db ALSO has events.jsonl with 2 checkpoints — scanner must prefer
	// assistant_usage_events and never double-count those checkpoints.
	writeCopilotTestSessionFiles(t, home, "sess-db", "/repo/db-app", []map[string]any{
		{
			"id":        "cp-db-1",
			"type":      contracts.CopilotEventSessionUsageCheckpoint,
			"timestamp": "2026-11-04T12:39:29.000Z",
			"data": map[string]any{
				"totalNanoAiu": 1500000000,
				"accountingSnapshot": map[string]any{
					"modelMetrics": map[string]any{
						"gpt-6-luna": map[string]any{
							"usage":        map[string]any{"inputTokens": 1000, "outputTokens": 120},
							"totalNanoAiu": 1500000000,
						},
					},
				},
			},
		},
		{
			"id":        "cp-db-2",
			"type":      contracts.CopilotEventSessionUsageCheckpoint,
			"timestamp": "2026-11-04T12:39:31.000Z",
			"data": map[string]any{
				"totalNanoAiu": 1750000000,
				"accountingSnapshot": map[string]any{
					"modelMetrics": map[string]any{
						"gpt-6-luna": map[string]any{
							"usage":        map[string]any{"inputTokens": 1500, "outputTokens": 200},
							"totalNanoAiu": 1750000000,
						},
					},
				},
			},
		},
	})

	// sess-checkpoints is NOT in session-store.db and has 2 checkpoints:
	// scanner must take ONLY the latest checkpoint.
	writeCopilotTestSessionFiles(t, home, "sess-checkpoints", "/repo/cp-app", []map[string]any{
		{
			"id":        "cp-1",
			"type":      contracts.CopilotEventSessionUsageCheckpoint,
			"timestamp": "2026-11-04T13:00:00.000Z",
			"data": map[string]any{
				"totalNanoAiu": 500000000,
				"accountingSnapshot": map[string]any{
					"modelMetrics": map[string]any{
						"gpt-6-luna": map[string]any{
							"usage":        map[string]any{"inputTokens": 100, "outputTokens": 20},
							"totalNanoAiu": 500000000,
						},
					},
				},
			},
		},
		{
			"id":        "cp-2",
			"type":      contracts.CopilotEventSessionUsageCheckpoint,
			"timestamp": "2026-11-04T13:05:00.000Z",
			"data": map[string]any{
				"totalNanoAiu": 1500000000,
				"accountingSnapshot": map[string]any{
					"modelMetrics": map[string]any{
						"gpt-6-luna": map[string]any{
							"usage": map[string]any{
								"inputTokens":      400,
								"cacheReadTokens":  100,
								"cacheWriteTokens": 50,
								"outputTokens":     90,
								"reasoningTokens":  30,
							},
							"totalNanoAiu": 1500000000,
						},
					},
				},
			},
		},
	})

	// sess-records has per-turn session.usage_record rows (including a duplicate)
	// plus a checkpoint: scanner must emit only deduplicated per-turn rows.
	recordsEventsPath := writeCopilotTestSessionFiles(t, home, "sess-records", "/repo/rec-app", []map[string]any{
		{
			"id":        "ur-1",
			"type":      copilotEventSessionUsageRecord,
			"timestamp": "2026-11-04T14:00:00.000Z",
			"data": map[string]any{
				"usage": map[string]any{
					"model":           "gpt-6-luna",
					"inputTokens":     800,
					"cacheReadTokens": 300,
					"outputTokens":    60,
					"accounting":      map[string]any{"sourceSessionId": "sess-records", "sequence": 1},
					"copilotUsage":    map[string]any{"totalNanoAiu": 400000000},
				},
			},
		},
		{
			"id":        "ur-1-dup",
			"type":      copilotEventSessionUsageRecord,
			"timestamp": "2026-11-04T14:00:00.000Z",
			"data": map[string]any{
				"usage": map[string]any{
					"model":        "gpt-6-luna",
					"inputTokens":  800,
					"outputTokens": 60,
					"accounting":   map[string]any{"sourceSessionId": "sess-records", "sequence": 1},
				},
			},
		},
		{
			"id":        "cp-rec-1",
			"type":      contracts.CopilotEventSessionUsageCheckpoint,
			"timestamp": "2026-11-04T14:01:00.000Z",
			"data": map[string]any{
				"totalNanoAiu": 400000000,
				"accountingSnapshot": map[string]any{
					"modelMetrics": map[string]any{
						"gpt-6-luna": map[string]any{
							"usage":        map[string]any{"inputTokens": 800, "outputTokens": 60},
							"totalNanoAiu": 400000000,
						},
					},
				},
			},
		},
	})

	provider := copilotProvider{}
	cursors := map[string]agent.UsageScanCursor{}

	runScan := func() []agent.UsageRecord {
		var emitted []agent.UsageRecord
		res, scanErr := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
			Env:     map[string]string{"COPILOT_HOME": home},
			Cursors: cursors,
		}, func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		}, func(agent.UsageAccountInfo) error {
			return nil
		})
		require.NoError(t, scanErr)
		for _, c := range res.UpdatedCursors {
			cursors[c.SourcePath] = c
		}
		return emitted
	}

	// Scan 1: 2 DB rows + 1 latest checkpoint + 1 deduped usage_record = 4 total records.
	first := runScan()
	require.Len(t, first, 4)

	byKey := map[string]agent.UsageRecord{}
	for _, r := range first {
		byKey[r.DedupKey] = r
	}

	dbRow1, ok := byKey["sess-db:1"]
	require.True(t, ok)
	assert.Equal(t, "sess-db", dbRow1.AgentSessionID)
	assert.Empty(t, dbRow1.ParentSessionID)
	assert.Equal(t, "/repo/db-app", dbRow1.WorkingDir)
	assert.Equal(t, int64(250), dbRow1.UncachedInputTokens)
	assert.Equal(t, int64(600), dbRow1.CacheReadTokens)
	assert.Equal(t, int64(150), dbRow1.CacheWriteTokens)
	assert.Equal(t, int64(100), dbRow1.NonReasoningOutputTokens)
	assert.Equal(t, int64(20), dbRow1.ReasoningTokens)
	assert.Equal(t, int64(1_500_000), dbRow1.CreditsAmountMicros)
	assert.Equal(t, "AIC", dbRow1.CreditsUnit)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY, dbRow1.CostSource)
	assert.Equal(t, int64(1797), dbRow1.LatencyMS)
	assert.Equal(t, int64(1662), dbRow1.TTFTMS)

	dbRow2, ok := byKey["sess-db:2"]
	require.True(t, ok)
	assert.Equal(t, "child-1", dbRow2.AgentSessionID)
	assert.Equal(t, "sess-db", dbRow2.ParentSessionID)
	assert.Equal(t, "claude-haiku-4.5", dbRow2.ModelID)
	assert.Equal(t, "claude-haiku-4-5-20251001", dbRow2.ServingModelID)
	assert.Equal(t, int64(400), dbRow2.UncachedInputTokens)
	assert.Equal(t, int64(250_000), dbRow2.CreditsAmountMicros)

	cpRow, ok := byKey["sess-checkpoints:checkpoint:gpt-6-luna"]
	require.True(t, ok)
	assert.Equal(t, "sess-checkpoints", cpRow.AgentSessionID)
	assert.Equal(t, "/repo/cp-app", cpRow.WorkingDir)
	assert.Equal(t, int64(250), cpRow.UncachedInputTokens, "must use checkpoint 2 (400 - 100 - 50), not checkpoint 1")
	assert.Equal(t, int64(100), cpRow.CacheReadTokens)
	assert.Equal(t, int64(50), cpRow.CacheWriteTokens)
	assert.Equal(t, int64(60), cpRow.NonReasoningOutputTokens)
	assert.Equal(t, int64(30), cpRow.ReasoningTokens)
	assert.Equal(t, int64(1_500_000), cpRow.CreditsAmountMicros)

	recRow, ok := byKey["sess-records:1"]
	require.True(t, ok)
	assert.Equal(t, "sess-records", recRow.AgentSessionID)
	assert.Equal(t, "/repo/rec-app", recRow.WorkingDir)
	assert.Equal(t, int64(500), recRow.UncachedInputTokens)
	assert.Equal(t, int64(300), recRow.CacheReadTokens)
	assert.Equal(t, int64(400_000), recRow.CreditsAmountMicros)

	require.Contains(t, cursors, dbPath)
	assert.Equal(t, int64(2), cursors[dbPath].LastRowID)

	// Scan 2: append 1 DB row and 1 events.jsonl usage_record + checkpoint.
	_, err = db.Exec(`
		INSERT INTO assistant_usage_events
			(session_id, turn_index, agent_id, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, total_nano_aiu, created_at)
		VALUES
			('sess-db', 1, '', 'gpt-6-luna', 300, 40, 0, 0, 0, 0, '2026-11-04T12:40:00.000Z')
	`)
	require.NoError(t, err)

	appendLine := func(path string, obj map[string]any) {
		f, openErr := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		require.NoError(t, openErr)
		raw, marshalErr := json.Marshal(obj)
		require.NoError(t, marshalErr)
		_, writeErr := f.Write(append(raw, '\n'))
		require.NoError(t, writeErr)
		require.NoError(t, f.Close())
	}
	appendLine(recordsEventsPath, map[string]any{
		"id":        "ur-2",
		"type":      copilotEventSessionUsageRecord,
		"timestamp": "2026-11-04T14:05:00.000Z",
		"data": map[string]any{
			"usage": map[string]any{
				"model":        "gpt-6-luna",
				"inputTokens":  200,
				"outputTokens": 50,
				"accounting":   map[string]any{"sourceSessionId": "sess-records", "sequence": 2},
			},
		},
	})
	// Appending another checkpoint must still not emit because per-turn rows were already seen.
	appendLine(recordsEventsPath, map[string]any{
		"id":        "cp-rec-2",
		"type":      contracts.CopilotEventSessionUsageCheckpoint,
		"timestamp": "2026-11-04T14:06:00.000Z",
		"data": map[string]any{
			"totalNanoAiu": 999000000,
			"accountingSnapshot": map[string]any{
				"modelMetrics": map[string]any{
					"gpt-6-luna": map[string]any{
						"usage": map[string]any{"inputTokens": 1000, "outputTokens": 110},
					},
				},
			},
		},
	})

	second := runScan()
	require.Len(t, second, 2)
	assert.Equal(t, "sess-db:3", second[0].DedupKey)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, second[0].CostSource)
	assert.Equal(t, "sess-records:2", second[1].DedupKey)
	assert.Equal(t, int64(200), second[1].UncachedInputTokens)
	assert.Equal(t, int64(3), cursors[dbPath].LastRowID)

	// Scan 3: unchanged state emits nothing.
	third := runScan()
	assert.Empty(t, third)
}

func TestCopilotScanUsageHistoryEdgeCases(t *testing.T) {
	t.Parallel()
	provider := copilotProvider{}

	t.Run("missing copilot home returns empty without error", func(t *testing.T) {
		t.Parallel()
		res, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
			Env: map[string]string{"COPILOT_HOME": filepath.Join(t.TempDir(), "does-not-exist")},
		}, func(agent.UsageRecord) error {
			t.Fatal("unexpected emit")
			return nil
		}, func(agent.UsageAccountInfo) error {
			return nil
		})
		require.NoError(t, err)
		assert.Empty(t, res.UpdatedCursors)
	})

	t.Run("session-store without assistant_usage_events table is ignored cleanly", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		db, err := sqlitedb.Open(filepath.Join(home, copilotSessionStoreDBFile), sqlitedb.Config{})
		require.NoError(t, err)
		_, err = db.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY)`)
		require.NoError(t, err)
		require.NoError(t, db.Close())

		res, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
			Env: map[string]string{"COPILOT_HOME": home},
		}, func(agent.UsageRecord) error {
			t.Fatal("unexpected emit")
			return nil
		}, func(agent.UsageAccountInfo) error {
			return nil
		})
		require.NoError(t, err)
		assert.Empty(t, res.UpdatedCursors)
	})

	t.Run("events.jsonl truncation resets cursor via guard hash", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		eventsPath := writeCopilotTestSessionFiles(t, home, "sess-trunc", "/repo/trunc", []map[string]any{
			{
				"id":        "u-1",
				"type":      copilotEventSessionUsageRecord,
				"timestamp": "2026-11-04T15:00:00.000Z",
				"data": map[string]any{
					"model":        "gpt-6-luna",
					"inputTokens":  100,
					"outputTokens": 10,
					"accounting":   map[string]any{"sourceSessionId": "sess-trunc", "sequence": 1},
				},
			},
		})
		cursors := map[string]agent.UsageScanCursor{}
		var emitted []agent.UsageRecord
		res, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
			Env:     map[string]string{"COPILOT_HOME": home},
			Cursors: cursors,
		}, func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		}, func(agent.UsageAccountInfo) error { return nil })
		require.NoError(t, err)
		require.Len(t, emitted, 1)
		for _, c := range res.UpdatedCursors {
			cursors[c.SourcePath] = c
		}

		// Truncate and rewrite with different initial bytes.
		rewritten, err := json.Marshal(map[string]any{
			"id":        "u-2-rewritten",
			"type":      copilotEventSessionUsageRecord,
			"timestamp": "2026-11-04T16:00:00.000Z",
			"data": map[string]any{
				"model":        "gpt-6-luna",
				"inputTokens":  75,
				"outputTokens": 5,
				"accounting":   map[string]any{"sourceSessionId": "sess-trunc", "sequence": 2},
			},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(eventsPath, append(rewritten, '\n'), 0o600))

		emitted = nil
		_, err = provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{
			Env:     map[string]string{"COPILOT_HOME": home},
			Cursors: cursors,
		}, func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		}, func(agent.UsageAccountInfo) error { return nil })
		require.NoError(t, err)
		require.Len(t, emitted, 1)
		assert.Equal(t, "sess-trunc:2", emitted[0].DedupKey)
		assert.Equal(t, int64(75), emitted[0].UncachedInputTokens)
	})
}
