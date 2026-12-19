package antigravity

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
	require.False(t, quotaForModels(map[string]bool{"gemini-4-neon-low": true})(source))
	require.False(t, quotaForModels(map[string]bool{"other": true})(source))
	match := quotaForModels(map[string]bool{"gemini-4-neon-high": true})
	require.True(t, match(source))
	require.True(t, match([]byte(`{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"model":"gemini-4-neon"}}`)))
}

func TestAntigravityDoesNotScheduleARecoveredOrInterruptedQuotaFailure(t *testing.T) {
	t.Parallel()
	for _, interrupted := range []bool{false, true} {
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
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
		require.Zero(t, sink.AutoScheduleCount())
	}
}

func TestAntigravityQuotaRetryRejectsUnrelatedFailuresAndUsesClockFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	for _, failure := range []string{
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
