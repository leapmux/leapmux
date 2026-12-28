package antigravity

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestAntigravityPlannerThinkingSplitRecordsUsageOnceWithCostSummary(t *testing.T) {
	t.Parallel()

	a, sink := testAgent(t)
	createdAt := "2026-12-20T10:00:00Z"
	completedAt := "2026-12-20T10:00:02.500Z"

	stepRaw, err := json.Marshal(map[string]any{
		"type":   contracts.AntigravityStepTypePlannerResponse,
		"status": contracts.AntigravityStepStatusDone,
		"metadata": map[string]any{
			"createdAt":   createdAt,
			"completedAt": completedAt,
			"modelUsage": map[string]any{
				"model":                "MODEL_TEST",
				"apiProvider":          "API_PROVIDER_GOOGLE_GEMINI",
				"responseId":           "resp-split-001",
				"inputTokens":          "2118",
				"cacheReadTokens":      "235445",
				"cacheWriteTokens":     "0",
				"outputTokens":         "744",
				"thinkingOutputTokens": "597",
				"responseOutputTokens": "147",
			},
		},
		"plannerResponse": map[string]any{
			"thinking":         "private chain of thought",
			"modifiedResponse": "final visible reply",
		},
	})
	require.NoError(t, err)

	cost := 0.0425
	update := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{stepRaw})
	update.CostSummary = &antigravityCostSummary{TotalCostUSD: &cost}

	feedUpdate(t, a, update)
	// Re-delivering the exact same frame must never emit a second usage record.
	feedUpdate(t, a, update)

	// Confirm the transcript DID split into two rows (:thinking + response text).
	rows := transcriptMessages(sink)
	require.Len(t, rows, 2, "thinking + response step must still split into 2 transcript rows")

	// Confirm usage was recorded STRICTLY ONCE before the :thinking split.
	records := sink.UsageRecords()
	require.Len(t, records, 1, "split :thinking step must record exactly 1 UsageRecord, never 2")

	rec := records[0]
	assert.Equal(t, "resp-split-001", rec.DedupKey)
	assert.Equal(t, "cascade", rec.AgentSessionID)
	assert.Equal(t, "gemini-test-high", rec.ModelID)
	assert.Equal(t, "MODEL_TEST", rec.ServingModelID)
	assert.Equal(t, int64(2118), rec.UncachedInputTokens)
	assert.Equal(t, int64(235445), rec.CacheReadTokens)
	assert.Equal(t, int64(0), rec.CacheWriteTokens)
	assert.Equal(t, int64(147), rec.NonReasoningOutputTokens)
	assert.Equal(t, int64(597), rec.ReasoningTokens)
	assert.Equal(t, int64(42500), rec.CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, rec.CostSource)
	assert.Equal(t, int64(2500), rec.LatencyMS)
	assert.Equal(t, time.Date(2026, 12, 20, 10, 0, 2, 500_000_000, time.UTC), rec.OccurredAt)
}

func TestAntigravityUsageFallbackDedupAndLateConsumedRefresh(t *testing.T) {
	t.Parallel()

	a, sink := testAgent(t)
	// Step 0: textless tool-call planner step initially arrives without modelUsage,
	// then gets modelUsage attached in a later update after it was already consumed.
	initial := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"toolCalls":[{"name":"read_file"}]}}`)
	refreshed := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"toolCalls":[{"name":"read_file"}]},"metadata":{"modelUsage":{"model":"claude-opus-4-6","apiProvider":"API_PROVIDER_ANTHROPIC","inputTokens":"1000","cacheReadTokens":"600","cacheWriteTokens":"200","outputTokens":"300","thinkingOutputTokens":"100"}}}`)

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{initial}))
	assert.Empty(t, sink.UsageRecords(), "step without tokens must not emit a zero-token usage record")

	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{refreshed}))
	// Repeating the refreshed step must not emit a duplicate record.
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{refreshed}))

	records := sink.UsageRecords()
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, "cascade:0", rec.DedupKey, "missing responseId must fall back to cascadeID:stepIndex")
	assert.Equal(t, int64(1000), rec.UncachedInputTokens, "Anthropic inputTokens is cache-exclusive")
	assert.Equal(t, int64(600), rec.CacheReadTokens)
	assert.Equal(t, int64(200), rec.CacheWriteTokens)
	assert.Equal(t, int64(200), rec.NonReasoningOutputTokens, "outputTokens minus thinkingOutputTokens")
	assert.Equal(t, int64(100), rec.ReasoningTokens)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, rec.CostSource)
}

func TestAntigravityCacheInclusiveVsExclusiveServingModelNormalization(t *testing.T) {
	t.Parallel()

	t.Run("OpenAI serving model subtracts cache tokens from cache-inclusive input", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		raw := json.RawMessage(`{
			"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE",
			"status":"CORTEX_STEP_STATUS_DONE",
			"metadata":{"modelUsage":{
				"model":"gpt-5.4-codex",
				"apiProvider":"API_PROVIDER_OPENAI",
				"responseId":"resp-openai-1",
				"inputTokens":"1500",
				"cacheReadTokens":"900",
				"cacheWriteTokens":"100",
				"outputTokens":"400",
				"thinkingOutputTokens":"150"
			}},
			"plannerResponse":{"modifiedResponse":"done"}
		}`)
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{raw}))
		records := sink.UsageRecords()
		require.Len(t, records, 1)
		assert.Equal(t, int64(500), records[0].UncachedInputTokens)
		assert.Equal(t, int64(900), records[0].CacheReadTokens)
		assert.Equal(t, int64(100), records[0].CacheWriteTokens)
		assert.Equal(t, int64(250), records[0].NonReasoningOutputTokens)
		assert.Equal(t, int64(150), records[0].ReasoningTokens)
	})

	t.Run("Gemini serving model preserves cache-exclusive input when smaller than cacheRead", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		raw := json.RawMessage(`{
			"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE",
			"status":"CORTEX_STEP_STATUS_DONE",
			"metadata":{"modelUsage":{
				"model":"MODEL_PLACEHOLDER_M532",
				"apiProvider":"API_PROVIDER_GOOGLE_GEMINI",
				"responseId":"resp-gemini-1",
				"inputTokens":"400",
				"cacheReadTokens":"40000",
				"outputTokens":"120"
			}},
			"plannerResponse":{"modifiedResponse":"done"}
		}`)
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{raw}))
		records := sink.UsageRecords()
		require.Len(t, records, 1)
		assert.Equal(t, int64(400), records[0].UncachedInputTokens)
		assert.Equal(t, int64(40000), records[0].CacheReadTokens)
		assert.Equal(t, int64(120), records[0].NonReasoningOutputTokens)
		assert.Equal(t, int64(0), records[0].ReasoningTokens)
	})
}

func TestAntigravityCostSummaryFollowUpAndSubagentCosts(t *testing.T) {
	t.Parallel()

	a, sink := testAgent(t)
	a.Mu.Lock()
	a.root.childKeys["child-1"] = &childKey{role: "Researcher"}
	a.Mu.Unlock()

	var update1 agentStateUpdate
	require.NoError(t, json.Unmarshal([]byte(`{
		"status":"CASCADE_RUN_STATUS_RUNNING",
		"costSummary":{
			"totalCostUsd":0.10,
			"subagentCosts":{
				"child-1":{"totalCostUsd":0.025,"model":"MODEL_TEST"},
				"child-2":0.015
			}
		}
	}`), &update1))
	feedUpdate(t, a, update1)

	// Re-sending the exact same cumulative summary must emit zero extra records.
	feedUpdate(t, a, update1)

	// Incremental increase emits only the positive deltas.
	var update2 agentStateUpdate
	require.NoError(t, json.Unmarshal([]byte(`{
		"status":"CASCADE_RUN_STATUS_IDLE",
		"fullyIdle":true,
		"costSummary":{"totalCostUsd":0.14},
		"subagentCosts":[{"cascadeId":"child-1","totalCostUsd":0.04,"role":"Researcher"}]
	}`), &update2))
	feedUpdate(t, a, update2)

	records := sink.UsageRecords()
	require.Len(t, records, 4)

	assert.Equal(t, "cascade", records[0].AgentSessionID)
	assert.Equal(t, int64(100_000), records[0].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, records[0].CostSource)

	assert.Equal(t, "child-1", records[1].AgentSessionID)
	assert.Equal(t, "cascade", records[1].ParentSessionID)
	assert.Equal(t, "Researcher", records[1].SubagentRole)
	assert.Equal(t, "gemini-test-high", records[1].ModelID)
	assert.Equal(t, int64(25_000), records[1].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, records[1].CostSource)

	assert.Equal(t, "child-2", records[2].AgentSessionID)
	assert.Equal(t, "cascade", records[2].ParentSessionID)
	assert.Equal(t, int64(15_000), records[2].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, records[2].CostSource)

	assert.Equal(t, "cascade", records[3].AgentSessionID)
	assert.Equal(t, int64(40_000), records[3].CostUSDMicros)

	// After update1's ensureChildren opened child-1, update2's delta routes to child-1's sink.
	a.Mu.Lock()
	childState := a.cascades["child-1"]
	var childAgentID string
	if childState != nil {
		childAgentID = childState.childAgentID
	}
	a.Mu.Unlock()
	require.NotEmpty(t, childAgentID)
	childRecords := sink.Child(childAgentID).UsageRecords()
	require.Len(t, childRecords, 1)
	assert.Equal(t, "child-1", childRecords[0].AgentSessionID)
	assert.Equal(t, "cascade", childRecords[0].ParentSessionID)
	assert.Equal(t, "Researcher", childRecords[0].SubagentRole)
	assert.Equal(t, int64(15_000), childRecords[0].CostUSDMicros)
	assert.Equal(t, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, childRecords[0].CostSource)
}

func TestAntigravityQuotaRecordsAICreditsBankedResetsAndUserStatus(t *testing.T) {
	t.Parallel()

	mockClock := quartz.NewMock(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	mockClock.Set(now)

	sink := &agenttest.Sink{Plugin: Registration().Plugin}
	a := newAgentState(agent.NewProviderServices(sink), antigravityRPC{}, t.TempDir(), mockClock)
	t.Cleanup(a.streamCancel)
	a.Mu.Lock()
	a.installRoot("cascade", false)
	a.Mu.Unlock()

	rawEmail := "Trustin.Lee@Company.com"
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetUserStatus":
			_, _ = w.Write([]byte(`{"userStatus":{
				"email":"` + rawEmail + `",
				"g1Tier":"ULTRA",
				"organizationName":"Acme Corp"
			}}`))
		case languageServerService + "RetrieveUserQuotaSummary":
			_, _ = w.Write([]byte(`{"response":{"groups":[
				{"displayName":"Gemini Models","buckets":[
					{"bucketId":"gemini-weekly","displayName":"Weekly Limit Remaining","window":"weekly","remainingFraction":0.85,"resetTime":"2026-12-28T00:00:00Z","bankedResets":2},
					{"bucketId":"gemini-5h","displayName":"Five Hour Limit Remaining","window":"5h","remainingFraction":0.15,"bankedResets":"1"}
				]},
				{"displayName":"Claude and GPT models","buckets":[
					{"bucketId":"3p-weekly","displayName":"Weekly Limit Remaining","window":"weekly","remainingFraction":0.5},
					{"bucketId":"3p-5h","displayName":"Five Hour Limit Remaining","window":"5h","remainingFraction":0}
				]}
			],"buckets":[
				{"bucketId":"gemini-weekly","remainingFraction":0},
				{"bucketId":"credits","displayName":"AI credits","remainingAmount":"42.5"}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	})

	res, err := a.RefreshUsageQuota(t.Context())
	require.NoError(t, err)

	wantIdentity := "agy:email:" + providerkit.HashEmailForIdentity(rawEmail)
	wantRedacted := providerkit.RedactEmail(rawEmail)
	require.NotNil(t, res.Account)
	assert.Equal(t, wantIdentity, res.Account.IdentityKey)
	assert.Equal(t, wantRedacted, res.Account.EmailRedacted)
	assert.Equal(t, wantRedacted, res.Account.DisplayLabel)
	assert.Equal(t, "ULTRA", res.Account.PlanTier)
	assert.Equal(t, "Acme Corp", res.Account.OrgName)
	assert.NotContains(t, res.Account.IdentityKey, "trustin")
	assert.NotContains(t, res.Account.DisplayLabel, "Trustin")
	assert.NotContains(t, res.Account.EmailRedacted, "Trustin")

	accounts := sink.UsageAccounts()
	require.Len(t, accounts, 1)
	assert.Equal(t, *res.Account, accounts[0])

	require.Len(t, res.Snapshots, 5)
	byKey := make(map[string]agent.UsageQuotaObservation, len(res.Snapshots))
	for _, obs := range res.Snapshots {
		byKey[obs.BucketKey] = obs
	}

	gemWeekly := byKey["gemini-weekly"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, gemWeekly.PrimitiveKind)
	assert.Equal(t, "Gemini Models · Weekly", gemWeekly.Label)
	assert.Equal(t, "seven_day", gemWeekly.RateLimitType)
	assert.Equal(t, int64(7*24*3600), gemWeekly.WindowDurationSecs)
	assert.Equal(t, int32(2), gemWeekly.BankedResets)
	require.NotNil(t, gemWeekly.Utilization)
	assert.InDelta(t, 0.15, *gemWeekly.Utilization, 1e-9)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, gemWeekly.Status)
	assert.Equal(t, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, gemWeekly.SourceProvenance)
	require.NotNil(t, gemWeekly.ResetsAt)
	assert.Equal(t, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), *gemWeekly.ResetsAt)

	gem5h := byKey["gemini-5h"]
	assert.Equal(t, "five_hour", gem5h.RateLimitType)
	assert.Equal(t, int64(5*3600), gem5h.WindowDurationSecs)
	assert.Equal(t, int32(1), gem5h.BankedResets)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING, gem5h.Status)

	thirdParty5h := byKey["3p-5h"]
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, thirdParty5h.Status)

	credits := byKey["credits"]
	assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, credits.PrimitiveKind)
	assert.Equal(t, "AI credits", credits.Label)
	assert.Nil(t, credits.Utilization)
	assert.Equal(t, int64(0), credits.AmountLimitMicros)
	assert.Equal(t, int64(0), credits.AmountUsedMicros)
	require.NotNil(t, credits.AmountRemainingMicros)
	assert.Equal(t, int64(42_500_000), *credits.AmountRemainingMicros)
	assert.Equal(t, "AIC", credits.AmountCurrency)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, credits.Status)

	// RefreshUsageQuota returns snapshots to QuotaCollector instead of calling
	// RecordUsageQuota directly (avoiding double persistence/broadcast).
	assert.Empty(t, sink.UsageQuotas())
}

func TestAntigravityRefreshUsageQuotaCachesAccountAndStartsPostTurnCooldown(t *testing.T) {
	t.Parallel()

	mockClock := quartz.NewMock(t)
	mockClock.Set(time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC))

	sink := &agenttest.Sink{Plugin: Registration().Plugin}
	a := newAgentState(agent.NewProviderServices(sink), antigravityRPC{}, t.TempDir(), mockClock)
	t.Cleanup(a.streamCancel)
	a.Mu.Lock()
	a.installRoot("cascade", false)
	a.Mu.Unlock()

	var userStatusCalls atomic.Int32
	var quotaCalls atomic.Int32
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetUserStatus":
			userStatusCalls.Add(1)
			_, _ = w.Write([]byte(`{"userStatus":{"email":"dev@example.org","g1Tier":"PRO"}}`))
		case languageServerService + "RetrieveUserQuotaSummary":
			quotaCalls.Add(1)
			_, _ = w.Write([]byte(`{"response":{"buckets":[{"bucketId":"gemini-5h","remainingFraction":0.6}]}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	defer a.accountRefreshWork.CloseAndWait()

	res1, err := a.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.NotNil(t, res1.Account)
	assert.Equal(t, int32(1), userStatusCalls.Load())
	assert.Equal(t, int32(1), quotaCalls.Load())

	// Second active refresh reuses cached account info without another GetUserStatus RPC.
	res2, err := a.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.NotNil(t, res2.Account)
	assert.Equal(t, res1.Account.IdentityKey, res2.Account.IdentityKey)
	assert.Equal(t, int32(1), userStatusCalls.Load(), "GetUserStatus must not repeat once cached")
	assert.Equal(t, int32(2), quotaCalls.Load())

	// An immediate post-turn endTurn within the 5m cooldown skips RetrieveUserQuotaSummary.
	a.beginTurn(a.root)
	require.NoError(t, a.endTurn(a.root, agent.MessageCompletionComplete))
	a.accountRefreshWork.CloseAndWait()
	assert.Equal(t, int32(2), quotaCalls.Load())
}

func TestAntigravityRefreshUsageQuotaExtractsGoogleRPCRetryAfter(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

	cases := []struct {
		name           string
		status         int
		retryAfterHdr  string
		body           string
		wantRetryAfter time.Time
		wantHeader     string
	}{
		{
			name:   "google rpc RetryInfo retryDelay",
			status: http.StatusTooManyRequests,
			body: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[` +
				`{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"180s"}` +
				`]}}`,
			wantRetryAfter: now.Add(180 * time.Second),
		},
		{
			name:   "google rpc ErrorInfo quotaResetTimeStamp",
			status: http.StatusTooManyRequests,
			body: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[` +
				`{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetTimeStamp":"2026-12-21T09:15:00Z"}}` +
				`]}}`,
			wantRetryAfter: now.Add(15 * time.Minute),
		},
		{
			name:          "connect rpc RetryInfo debug and HTTP Retry-After header",
			status:        http.StatusTooManyRequests,
			retryAfterHdr: "120",
			body: `{"code":"resource_exhausted","message":"quota exceeded","details":[` +
				`{"type":"google.rpc.RetryInfo","debug":{"retryDelay":"240s"}}` +
				`]}`,
			wantRetryAfter: now.Add(240 * time.Second),
			wantHeader:     "120",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mockClock := quartz.NewMock(t)
			mockClock.Set(now)
			sink := &agenttest.Sink{Plugin: Registration().Plugin}
			a := newAgentState(agent.NewProviderServices(sink), antigravityRPC{}, t.TempDir(), mockClock)
			t.Cleanup(a.streamCancel)
			a.Mu.Lock()
			a.installRoot("cascade", false)
			a.usageAccount = &agent.UsageAccountInfo{IdentityKey: "agy:email:cached"}
			a.accountIdentityKey = "agy:email:cached"
			a.Mu.Unlock()

			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == languageServerService+"RetrieveUserQuotaSummary" {
					if tc.retryAfterHdr != "" {
						w.Header().Set("Retry-After", tc.retryAfterHdr)
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				_, _ = w.Write([]byte(`{}`))
			})

			res, err := a.RefreshUsageQuota(t.Context())
			require.Error(t, err)
			assert.Equal(t, tc.wantRetryAfter, res.RetryAfter)

			var statusErr *providerkit.HTTPStatusError
			require.ErrorAs(t, err, &statusErr)
			assert.Equal(t, tc.status, statusErr.HTTPStatusCode())
			assert.Equal(t, tc.wantHeader, statusErr.HTTPRetryAfter())
		})
	}
}

func TestAntigravityUserStatusFallsBackToAuthStatus(t *testing.T) {
	t.Parallel()

	a, sink := testAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetUserStatus":
			http.NotFound(w, r)
		case languageServerService + "GetAuthStatus":
			_, _ = w.Write([]byte(`{"authStatus":{"email":"dev@example.org","g1Tier":"PRO","organizationName":"Example Labs"}}`))
		case languageServerService + "RetrieveUserQuotaSummary":
			_, _ = w.Write([]byte(`{"response":{"buckets":[{"bucketId":"credits","displayName":"AI credits","remainingAmount":"0"}]}}`))
		default:
			http.NotFound(w, r)
		}
	})

	res, err := a.RefreshUsageQuota(t.Context())
	require.NoError(t, err)
	require.NotNil(t, res.Account)
	assert.Equal(t, "agy:email:"+providerkit.HashEmailForIdentity("dev@example.org"), res.Account.IdentityKey)
	assert.Equal(t, "d***@example.org", res.Account.EmailRedacted)
	assert.Equal(t, "PRO", res.Account.PlanTier)
	assert.Equal(t, "Example Labs", res.Account.OrgName)
	require.Len(t, res.Snapshots, 1)
	assert.Equal(t, leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED, res.Snapshots[0].Status)
	assert.Len(t, sink.UsageAccounts(), 1)
}

func TestAntigravityPollUsageQuotaCLIFallbackAndGracefulSkip(t *testing.T) {
	t.Parallel()
	provider := antigravityProvider{}

	t.Run("missing binary skips cleanly without error", func(t *testing.T) {
		t.Parallel()
		missing := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{}, launch.Missing
		})
		res, err := provider.PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			HomeDir:        t.TempDir(),
			RuntimeLocator: &missing,
		})
		require.NoError(t, err)
		assert.Nil(t, res.Account)
		assert.Empty(t, res.Snapshots)
	})

	if runtime.GOOS == "windows" {
		return
	}

	t.Run("unauthenticated CLI skips cleanly without error", func(t *testing.T) {
		t.Parallel()
		script := filepath.Join(t.TempDir(), "agy-unauth")
		testutil.WriteExecutable(t, script, "#!/bin/sh\nexit 1\n")
		loc := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{Program: script}, launch.Found
		})
		res, err := provider.PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			HomeDir:        t.TempDir(),
			RuntimeLocator: &loc,
		})
		require.NoError(t, err)
		assert.Nil(t, res.Account)
		assert.Empty(t, res.Snapshots)
	})

	t.Run("authenticated CLI parses login status and usage json", func(t *testing.T) {
		t.Parallel()
		script := filepath.Join(t.TempDir(), "agy-fake")
		testutil.WriteExecutable(t, script, `#!/bin/sh
if [ "$1" = "login" ] && [ "$2" = "--status" ]; then
  echo "Signed in as alice@example.com (Google OAuth)."
  exit 0
fi
if [ "$1" = "usage" ] && [ "$2" = "--json" ]; then
  cat <<'EOF'
{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.9,"reset_time":"2026-12-27T06:09:07Z","banked_resets":3}]}],"buckets":[{"id":"credits","name":"AI credits","remaining_amount":"120"}]}}}
EOF
  exit 0
fi
exit 2
`)
		loc := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{Program: script}, launch.Found
		})
		res, err := provider.PollUsageQuota(t.Context(), agent.StoredSessionQuery{
			HomeDir:        t.TempDir(),
			RuntimeLocator: &loc,
		})
		require.NoError(t, err)
		require.NotNil(t, res.Account)
		assert.Equal(t, "agy:email:"+providerkit.HashEmailForIdentity("alice@example.com"), res.Account.IdentityKey)
		assert.Equal(t, "a***@example.com", res.Account.EmailRedacted)
		assert.Equal(t, "Google OAuth", res.Account.AuthMode)
		require.Len(t, res.Snapshots, 2)
		assert.Equal(t, "gemini-weekly", res.Snapshots[0].BucketKey)
		assert.Equal(t, int32(3), res.Snapshots[0].BankedResets)
		assert.InDelta(t, 0.1, *res.Snapshots[0].Utilization, 1e-9)
		assert.Equal(t, "credits", res.Snapshots[1].BucketKey)
		assert.Equal(t, leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE, res.Snapshots[1].PrimitiveKind)
		assert.Equal(t, int64(0), res.Snapshots[1].AmountLimitMicros)
		require.NotNil(t, res.Snapshots[1].AmountRemainingMicros)
		assert.Equal(t, int64(120_000_000), *res.Snapshots[1].AmountRemainingMicros)
	})
}

const antigravityConversationDDL = `
CREATE TABLE trajectory_meta (
	trajectory_id text PRIMARY KEY,
	cascade_id text,
	trajectory_type integer,
	source integer
);
CREATE TABLE steps (
	idx integer PRIMARY KEY,
	step_type integer NOT NULL DEFAULT 0,
	status integer NOT NULL DEFAULT 0,
	has_subtrajectory numeric NOT NULL DEFAULT false,
	metadata blob,
	error_details blob,
	permissions blob,
	task_details blob,
	render_info blob,
	step_payload blob,
	step_format integer NOT NULL DEFAULT 0
);`

func encodeProtoTimestamp(t time.Time) []byte {
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(t.Unix()))
	if nanos := t.Nanosecond(); nanos > 0 {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(nanos))
	}
	return b
}

func encodeTestStepMetadataProto(
	createdAt, completedAt time.Time,
	modelEnum uint64,
	inputTokens, outputTokens, cacheWrite, cacheRead uint64,
	responseID string,
	thinkingTokens, responseTokens uint64,
	cascadeID string,
) []byte {
	var mu []byte
	if modelEnum > 0 {
		mu = protowire.AppendTag(mu, 1, protowire.VarintType)
		mu = protowire.AppendVarint(mu, modelEnum)
	}
	if inputTokens > 0 {
		mu = protowire.AppendTag(mu, 2, protowire.VarintType)
		mu = protowire.AppendVarint(mu, inputTokens)
	}
	if outputTokens > 0 {
		mu = protowire.AppendTag(mu, 3, protowire.VarintType)
		mu = protowire.AppendVarint(mu, outputTokens)
	}
	if cacheWrite > 0 {
		mu = protowire.AppendTag(mu, 4, protowire.VarintType)
		mu = protowire.AppendVarint(mu, cacheWrite)
	}
	if cacheRead > 0 {
		mu = protowire.AppendTag(mu, 5, protowire.VarintType)
		mu = protowire.AppendVarint(mu, cacheRead)
	}
	if responseID != "" {
		mu = protowire.AppendTag(mu, 7, protowire.BytesType)
		mu = protowire.AppendString(mu, responseID)
	}
	if thinkingTokens > 0 {
		mu = protowire.AppendTag(mu, 9, protowire.VarintType)
		mu = protowire.AppendVarint(mu, thinkingTokens)
	}
	if responseTokens > 0 {
		mu = protowire.AppendTag(mu, 10, protowire.VarintType)
		mu = protowire.AppendVarint(mu, responseTokens)
	}

	var src []byte
	if cascadeID != "" {
		src = protowire.AppendTag(src, 4, protowire.BytesType)
		src = protowire.AppendString(src, cascadeID)
	}

	var meta []byte
	if !createdAt.IsZero() {
		meta = protowire.AppendTag(meta, 1, protowire.BytesType)
		meta = protowire.AppendBytes(meta, encodeProtoTimestamp(createdAt))
	}
	if !completedAt.IsZero() {
		meta = protowire.AppendTag(meta, 8, protowire.BytesType)
		meta = protowire.AppendBytes(meta, encodeProtoTimestamp(completedAt))
	}
	if len(mu) > 0 {
		meta = protowire.AppendTag(meta, 9, protowire.BytesType)
		meta = protowire.AppendBytes(meta, mu)
	}
	if len(src) > 0 {
		meta = protowire.AppendTag(meta, 20, protowire.BytesType)
		meta = protowire.AppendBytes(meta, src)
	}
	return meta
}

func TestAntigravityScanUsageHistoryReadsConversationsDBReadOnlyAndResumes(t *testing.T) {
	t.Parallel()

	provider := antigravityProvider{}

	t.Run("absent conversations dir returns empty without error", func(t *testing.T) {
		t.Parallel()
		res, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{HomeDir: t.TempDir()}, func(agent.UsageRecord) error {
			t.Fatal("must not emit records for absent directory")
			return nil
		}, nil)
		require.NoError(t, err)
		assert.Empty(t, res.UpdatedCursors)
	})

	t.Run("decodes protobuf steps, links summary metadata, and resumes incrementally", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		workingDir := filepath.Join(home, "workspace", "my repo")
		baseDir := filepath.Join(home, ".gemini", "antigravity-cli")
		convPath := filepath.Join(baseDir, "conversations", "conv-child-1.db")

		// Seed conversation_summaries.db with parent link and workspace URI.
		summariesPath := filepath.Join(baseDir, "conversation_summaries.db")
		agenttest.NewFixtureDB(t, summariesPath, antigravitySessionDDL+`
INSERT INTO conversation_summaries (conversation_id,title,preview,last_modified_time,workspace_uris,parent_conversation_id,agent_name,last_user_input_time) VALUES
('conv-child-1','Child scan','','2026-12-20 12:00:00','["`+fileURI(workingDir)+`"]','conv-root-1','Code Reviewer','2026-12-20 12:00:00');`)

		created1 := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
		completed1 := created1.Add(3 * time.Second)
		meta1 := encodeTestStepMetadataProto(created1, completed1, 1532, 5825, 4351, 0, 27155, "resp-proto-1", 642, 3709, "conv-child-1")
		// Step 2: no responseId -> fallback dedup key conv-child-1:2
		created2 := completed1.Add(10 * time.Second)
		completed2 := created2.Add(1500 * time.Millisecond)
		meta2 := encodeTestStepMetadataProto(created2, completed2, 1525, 1200, 300, 50, 10000, "", 100, 200, "conv-child-1")
		// Step 3: still running (status=2) -> must not be emitted and must hold cursor before idx 3.
		meta3Open := encodeTestStepMetadataProto(completed2.Add(time.Second), time.Time{}, 1532, 500, 50, 0, 0, "resp-open-3", 20, 30, "conv-child-1")

		db := agenttest.NewFixtureDB(t, convPath, antigravityConversationDDL+`
CREATE TABLE executor_metadata (idx integer PRIMARY KEY, data blob);`)
		// Each executor stores the variant ID alongside the numeric model token.
		variant := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 1532)
		variant = protowire.AppendString(protowire.AppendTag(variant, 28, protowire.BytesType), "gemini-4-neon-high")
		config := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), variant)
		executor := protowire.AppendBytes(protowire.AppendTag(nil, 10, protowire.BytesType), config)
		_, insertErr := db.Exec(`INSERT INTO executor_metadata VALUES (1, ?), (2, x'ff')`, executor)
		require.NoError(t, insertErr)
		_, err := db.Exec(`INSERT INTO trajectory_meta (trajectory_id, cascade_id, trajectory_type, source) VALUES ('traj-1', 'conv-child-1', 4, 17)`)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps (idx, step_type, status, metadata) VALUES (0, 101, 3, ?)`, []byte{})
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps (idx, step_type, status, metadata) VALUES (1, 15, 3, ?)`, meta1)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps (idx, step_type, status, metadata) VALUES (2, 15, 3, ?)`, meta2)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps (idx, step_type, status, metadata) VALUES (3, 15, 2, ?)`, meta3Open)
		require.NoError(t, err)

		var emitted []agent.UsageRecord
		res1, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{HomeDir: home}, func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		}, nil)
		require.NoError(t, err)
		require.Len(t, emitted, 2)
		require.Len(t, res1.UpdatedCursors, 1)
		assert.Equal(t, convPath, res1.UpdatedCursors[0].SourcePath)
		assert.Equal(t, int64(3), res1.UpdatedCursors[0].LastRowID, "cursor must stop before open step idx=3")

		assert.Equal(t, "resp-proto-1", emitted[0].DedupKey)
		assert.Equal(t, "conv-child-1", emitted[0].AgentSessionID)
		assert.Equal(t, "conv-root-1", emitted[0].ParentSessionID)
		assert.Equal(t, "Code Reviewer", emitted[0].SubagentRole)
		assert.Equal(t, filepath.ToSlash(workingDir), filepath.ToSlash(emitted[0].WorkingDir))
		assert.Equal(t, "gemini-4-neon-high", emitted[0].ModelID)
		assert.Equal(t, "MODEL_PLACEHOLDER_M532", emitted[0].ServingModelID)
		assert.Equal(t, int64(5825), emitted[0].UncachedInputTokens)
		assert.Equal(t, int64(27155), emitted[0].CacheReadTokens)
		assert.Equal(t, int64(3709), emitted[0].NonReasoningOutputTokens)
		assert.Equal(t, int64(642), emitted[0].ReasoningTokens)
		assert.Equal(t, int64(3000), emitted[0].LatencyMS)
		assert.Equal(t, completed1, emitted[0].OccurredAt)

		assert.Equal(t, "conv-child-1:2", emitted[1].DedupKey)
		assert.Empty(t, emitted[1].ModelID)
		assert.Equal(t, "MODEL_PLACEHOLDER_M525", emitted[1].ServingModelID)
		assert.Equal(t, int64(1200), emitted[1].UncachedInputTokens)
		assert.Equal(t, int64(50), emitted[1].CacheWriteTokens)
		assert.Equal(t, int64(10000), emitted[1].CacheReadTokens)
		assert.Equal(t, int64(200), emitted[1].NonReasoningOutputTokens)
		assert.Equal(t, int64(100), emitted[1].ReasoningTokens)

		// A cursor that predates model resolution must revisit the same responses.
		old := res1.UpdatedCursors[0]
		old.GuardHash = ""
		var replay []agent.UsageRecord
		_, err = provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{HomeDir: home, Cursors: map[string]agent.UsageScanCursor{convPath: old}}, func(rec agent.UsageRecord) error {
			replay = append(replay, rec)
			return nil
		}, nil)
		require.NoError(t, err)
		assert.Equal(t, emitted, replay)

		// An unchanged file with a current cursor emits zero duplicates.
		cursors := map[string]agent.UsageScanCursor{convPath: res1.UpdatedCursors[0]}
		emitted = nil
		res2, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{HomeDir: home, Cursors: cursors}, func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		}, nil)
		require.NoError(t, err)
		assert.Empty(t, emitted)
		assert.Empty(t, res2.UpdatedCursors)

		// Now mark step 3 DONE with completed timestamp and advance file mtime.
		completed3 := completed2.Add(5 * time.Second)
		meta3Done := encodeTestStepMetadataProto(completed2.Add(time.Second), completed3, 1532, 900, 150, 0, 11200, "resp-done-3", 40, 110, "conv-child-1")
		_, err = db.Exec(`UPDATE steps SET status = 3, metadata = ? WHERE idx = 3`, meta3Done)
		require.NoError(t, err)
		future := time.Now().Add(2 * time.Second)
		require.NoError(t, os.Chtimes(convPath, future, future))

		res3, err := provider.ScanUsageHistory(t.Context(), agent.UsageScanQuery{HomeDir: home, Cursors: cursors}, func(rec agent.UsageRecord) error {
			emitted = append(emitted, rec)
			return nil
		}, nil)
		require.NoError(t, err)
		require.Len(t, emitted, 1)
		assert.Equal(t, "resp-done-3", emitted[0].DedupKey)
		assert.Equal(t, int64(900), emitted[0].UncachedInputTokens)
		assert.Equal(t, int64(110), emitted[0].NonReasoningOutputTokens)
		assert.Equal(t, int64(40), emitted[0].ReasoningTokens)
		require.Len(t, res3.UpdatedCursors, 1)
		assert.Equal(t, int64(4), res3.UpdatedCursors[0].LastRowID)
	})
}

func TestAntigravityUsageModelVariants(t *testing.T) {
	t.Parallel()
	provider := antigravityProvider{}
	for _, id := range []string{"", "gemini-4-neon-low", "gemini-4-neon-xhigh"} {
		assert.Empty(t, provider.UsageModelVariants(id), id)
	}
	for _, family := range []string{"gemini-4-neon", "gemini-4-hydrogen-tiered", "gemini-3.5-flash-lite"} {
		model, level := provider.SplitUsageModel(family)
		assert.Equal(t, family, model)
		assert.Empty(t, level)
		var levels []string
		for _, variant := range provider.UsageModelVariants(family) {
			model, level := provider.SplitUsageModel(variant)
			assert.Equal(t, family, model)
			levels = append(levels, level)
		}
		assert.ElementsMatch(t, []string{"low", "medium", "high", "xhigh", "max"}, levels)
	}
}
