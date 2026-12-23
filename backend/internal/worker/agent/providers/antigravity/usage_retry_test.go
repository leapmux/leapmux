package antigravity

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/require"
)

func quotaStep(t *testing.T, details ...string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"type": contracts.AntigravityStepTypeErrorMessage, "status": contracts.AntigravityStepStatusDone,
		"metadata":     map[string]string{"createdAt": "2026-12-18T01:48:07.506731Z"},
		"errorMessage": map[string]any{"error": map[string]any{"errorCode": 429, "rpcErrorDetails": details, "fullError": "HTTP 429 with headers"}}})
	require.NoError(t, err)
	return raw
}

const quotaInfo = `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","domain":"cloudcode-pa.googleapis.com","metadata":{"model":"gemini-4-neon-high","quotaResetTimeStamp":"2026-12-19T23:43:15Z","quotaResetDelay":"45h55m7.567627303s"}}`
const quotaDelay = `{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"165307.567627303s"}`

func TestAntigravityUsageLimitRetry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label string
		step  json.RawMessage
		reset string
	}{
		{"reported time", quotaStep(t, quotaInfo, quotaDelay), "2026-12-19T23:43:15Z"},
		{"provider delay", quotaStep(t, `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"45h55m7.567627303s"}}`), "2026-12-19T23:43:15.074358303Z"},
		{"retry delay", quotaStep(t, quotaDelay, `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED"}`), "2026-12-19T23:43:15.074358303Z"},
		{"embedded details", json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_ERROR_MESSAGE","status":"CORTEX_STEP_STATUS_DONE","errorMessage":{"error":{"details":%q}}}`, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[`+quotaInfo+`]}}`)), "2026-12-19T23:43:15Z"},
		{"capacity", quotaStep(t, quotaDelay), ""},
		{"zero", quotaStep(t, `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"0s"}}`), ""},
		{"invalid", quotaStep(t, "not JSON", `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"-1m"}}`), ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{tc.step}))
			require.Zero(t, sink.AutoScheduleCount())
			feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
			feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
			if tc.reset == "" {
				require.Zero(t, sink.AutoScheduleCount())
				return
			}
			require.Equal(t, 1, sink.AutoScheduleCount())
			retry := sink.LastAutoSchedule()
			require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, retry.Kind)
			require.Equal(t, tc.reset, retry.ResetAt.UTC().Format(time.RFC3339Nano))
			require.NotContains(t, string(retry.SourcePayload), "HTTP 429 with headers")
		})
	}
}

func TestQuotaRecoveryMatchesOnlyTheAffectedModel(t *testing.T) {
	t.Parallel()
	_, source := quotaRetry(quotaStep(t, quotaInfo), time.Time{})
	require.NotEmpty(t, source)
	require.False(t, quotaForModels(map[string]bool{"gemini-4-neon-low": true})(source, time.Time{}))
	require.False(t, quotaForModels(map[string]bool{"other": true})(source, time.Time{}))
	match := quotaForModels(map[string]bool{"gemini-4-neon-high": true})
	require.True(t, match(source, time.Time{}))
	require.True(t, match([]byte(`{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"model":"gemini-4-neon"}}`), time.Time{}))
}

func TestAntigravityDoesNotScheduleARecoveredOrInterruptedQuotaFailure(t *testing.T) {
	t.Parallel()
	for _, fullyIdle := range []bool{true, false} {
		for _, interrupted := range []bool{false, true} {
			t.Run(fmt.Sprintf("interrupted=%t/fullyIdle=%t", interrupted, fullyIdle), func(t *testing.T) {
				t.Parallel()
				a, sink := testAgent(t)
				failure := quotaStep(t, quotaInfo, quotaDelay)
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{failure}))
				if interrupted {
					a.Mu.Lock()
					a.root.interrupted = true
					a.Mu.Unlock()
				} else {
					feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "resumed")}))
				}
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: fullyIdle})
				require.Zero(t, sink.AutoScheduleCount())
			})
		}
	}
}

// The language server reports fullyIdle=false when a turn ends while background
// work, a subagent, or a timer is still open. That turn is over, so its quota
// failure schedules the retry at once. No later frame repeats the failure.
func TestAntigravityUsageLimitRetrySurvivesOpenBackgroundWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label string
		later []agentStateUpdate
	}{
		{"background work stays open", nil},
		{"idle frame reports the end", []agentStateUpdate{{Status: cascadeStatusIdle, FullyIdle: true}}},
		{"delta frame reports the end", []agentStateUpdate{{FullyIdle: true}}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{quotaStep(t, quotaInfo, quotaDelay)}))
			require.Zero(t, sink.AutoScheduleCount())
			feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
			state, published := sink.LatestTurnState()
			require.True(t, published)
			require.True(t, state.WakeupPending)
			require.Equal(t, 1, sink.AutoScheduleCount())
			for _, update := range tc.later {
				feedUpdate(t, a, update)
			}
			require.Equal(t, 1, sink.AutoScheduleCount(), "one failure schedules one retry")
			require.Zero(t, sink.AutoCancelCount(), "the end of background work is no recovery")
			retry := sink.LastAutoSchedule()
			require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, retry.Kind)
			require.Equal(t, "2026-12-19T23:43:15Z", retry.ResetAt.UTC().Format(time.RFC3339Nano))
		})
	}
}

// A subagent reports its failure to its parent, which owns the continuation. A
// teardown ends the turn without a native idle frame, so its outcome is unknown.
func TestAntigravityUsageLimitRetryNeedsTheNativeEndOfARootTurn(t *testing.T) {
	t.Parallel()
	for _, fullyIdle := range []bool{true, false} {
		t.Run(fmt.Sprintf("subagent/fullyIdle=%t", fullyIdle), func(t *testing.T) {
			t.Parallel()
			a, sink := testAgent(t)
			feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
			child := attachRunningChild(t, a, a.root, "child", "Worker")
			require.NoError(t, a.applyUpdate(child, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{quotaStep(t, quotaInfo, quotaDelay)}), false))
			require.NoError(t, a.applyUpdate(child, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: fullyIdle}, false))
			require.Equal(t, cascadeTurnIdle, child.turnPhase)
			require.Zero(t, sink.AutoScheduleCount())
			require.Zero(t, sink.Child(child.childAgentID).AutoScheduleCount())
		})
	}
	t.Run("teardown", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{quotaStep(t, quotaInfo, quotaDelay)}))
		require.NoError(t, a.finishCascadeOutput(a.root, agent.MessageCompletionError))
		require.Equal(t, cascadeTurnIdle, a.root.turnPhase)
		require.Zero(t, sink.AutoScheduleCount())
	})
}

// Background work can start a new turn after the quota failure. The result of
// that turn decides whether the retry stays.
func TestAntigravityWakeupTurnSettlesTheUsageLimitRetry(t *testing.T) {
	t.Parallel()
	for _, fullyIdle := range []bool{true, false} {
		for _, recovered := range []bool{true, false} {
			t.Run(fmt.Sprintf("recovered=%t/fullyIdle=%t", recovered, fullyIdle), func(t *testing.T) {
				t.Parallel()
				a, sink := testAgent(t)
				a.catalog = buildAntigravityCatalog(antigravityCatalogReply{ClientModelConfigs: []antigravityModelConfig{{
					ModelID: "gemini-4-neon-high", Label: "Gemini 4 Neon",
					ModelOrAlias: struct {
						Model string `json:"model"`
					}{Model: "HIGH"},
				}}})
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{quotaStep(t, quotaInfo, quotaDelay)}))
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: false})
				require.Equal(t, 1, sink.AutoScheduleCount())
				source := sink.LastAutoSchedule().SourcePayload

				step := quotaStep(t, quotaInfo, quotaDelay)
				if recovered {
					step = plannerStep(contracts.AntigravityStepStatusDone, "resumed")
				}
				feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1}, []json.RawMessage{step}))
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: fullyIdle})
				require.Equal(t, recovered, sink.UsageCancellationMatches(source, time.Time{}))
				if recovered {
					require.Equal(t, 1, sink.AutoScheduleCount())
				} else {
					require.Equal(t, 2, sink.AutoScheduleCount())
				}
			})
		}
	}
}

func TestAntigravityQuotaRetryRejectsUnrelatedFailuresAndUsesClockFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	for _, failure := range []string{
		`{"details":"{\"error\":{\"code\":429,\"details\":false}}","rpcErrorDetails":[` + quotaInfo + `]}`,
		`{"errorCode":503,"rpcErrorDetails":[` + quotaInfo + `]}`,
		`{"errorCode":429,"rpcErrorDetails":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"},` + quotaDelay + `]}`,
		`{"errorCode":429,"details":"unreadable","rpcErrorDetails":[null,false,42]}`,
		`{"errorCode":429,"rpcErrorDetails":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"99999999999999h"}}]}`,
	} {
		reset, source := quotaRetry([]byte(`{"errorMessage":{"error":`+failure+`}}`), now)
		require.Zero(t, reset, failure)
		require.Empty(t, source, failure)
	}

	// The metadata timestamp is malformed and this step has no creation time.
	const declaration = `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetTimeStamp":"invalid","quotaResetDelay":"2.25s"}}`
	reset, source := quotaRetry([]byte(`{"errorMessage":{"error":{"errorCode":429,"rpcErrorDetails":[`+declaration+`,`+quotaDelay+`]}}}`), now)
	require.Equal(t, now.Add(2250*time.Millisecond), reset)
	require.JSONEq(t, declaration, string(source))
}

func TestQuotaUsesModelAndTimeOfObservation(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	const model = "gemini-4-neon-high"
	a.settleUsageRetry(agent.MessageCompletionError, model, quotaStep(t, quotaDelay, `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED"}`))
	require.Equal(t, 1, sink.AutoScheduleCount())
	source := sink.LastAutoSchedule().SourcePayload
	a.settleUsageRetry(agent.MessageCompletionComplete, model, nil)
	require.True(t, sink.UsageCancellationMatches(source, time.Time{}))
	require.False(t, quotaForModels(map[string]bool{"gemini-4-neon-low": true})(source, time.Time{}))
}
func TestQuotaRejectsOldCatalog(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.rpc, _ = testCatalogSendRPC(t, `{"clientModelConfigs":[{"modelId":"gemini-4-neon-high","modelOrAlias":{"model":"HIGH"},"quotaInfo":{"remainingFraction":1}}]}`)
	a.refreshAccountCatalog()
	require.True(t, sink.UsageCancellationMatches([]byte(quotaInfo), time.Time{}))
	require.False(t, sink.UsageCancellationMatches([]byte(quotaInfo), a.clock.Now().Add(time.Second)))
}

func TestAntigravityConsumedStepDropsReasoning(t *testing.T) {
	t.Parallel()
	a, _ := testAgent(t)
	record := &stepState{thinking: "private", text: "draft"}
	a.root.steps[1] = record
	a.consumeStep(a.root, 1)
	require.Empty(t, record.thinking)
	require.Empty(t, record.text)
}
