package grok

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const weeklyRefusal = `{"message":"Weekly usage limit reached. It resets in 4 days.: Buy credits to keep going now, or upgrade your plan for more weekly usage.","failure":"usage_pricing_required"}`

func TestGrokWeeklyUsageLimit(t *testing.T) {
	t.Parallel()
	encoded, err := json.Marshal(weeklyRefusal)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, data string
		delay      time.Duration
	}{
		{"subscription", weeklyRefusal, 96 * time.Hour},
		{"encoded data", string(encoded), 96 * time.Hour},
		{"full week", `"Weekly usage limit reached. It resets in 7 days."`, 168 * time.Hour},
		{"plain", `"Weekly usage limit reached. It resets in 1 day."`, 24 * time.Hour},
		{"API key", `"API error (status 429 Too Many Requests): usage_pricing_required: Weekly usage limit reached. It resets in 2 hours."`, 2 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.SetPromptActiveForTest(true)
			before := a.Clock().Now()
			a.FinishPromptRequestForTest(grokTestSession, nil, &providerkit.JSONRPCResponseError{Code: -32003, Message: "Rate limited", Data: json.RawMessage(tc.data)})
			require.Equal(t, 1, sink.AutoScheduleCount())
			notices := sink.Notifications()
			require.NotEmpty(t, notices)
			assert.Contains(t, notices[len(notices)-1], "rpc_error")
			retry := sink.LastAutoSchedule()
			assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, retry.Kind)
			assert.JSONEq(t, tc.data, string(retry.SourcePayload))
			assert.False(t, retry.ResetAt.Before(before.Add(tc.delay)))
			assert.False(t, retry.ResetAt.After(a.Clock().Now().Add(tc.delay)))
			window := map[string]any{
				"rate_limit_type": "seven_day", "status": "exceeded",
				"label": "7-Day Rate Limit (estimated reset)", "resets_at": retry.ResetAt.Unix(),
			}
			assert.Equal(t, []any{map[string]any{
				"mode": "replace", "values": map[string]any{"seven_day": window},
			}}, sink.SessionInfoValues(contracts.SessionInfoKeyRateLimits))
			assert.Zero(t, sink.AutoCancelCount())
			a.SetPromptActiveForTest(true)
			a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{"stopReason":"end_turn"}`), nil)
			require.Equal(t, 1, sink.AutoCancelCount())
			assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, sink.LastAutoCancel())
			last, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
			require.True(t, ok)
			assert.Equal(t, map[string]any{"mode": "replace", "values": map[string]any{}}, last)
		})
	}
}

func TestGrokUsageLimitRequiresEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		code           int
		data, response string
	}{
		{"another RPC code", -32603, weeklyRefusal, ""},
		{"throttle", -32003, `"Rate limit reached. Resets in 1 hour."`, ""},
		{"invalid data", -32003, `{"message":4}`, ""},
		{"other failure", -32003, `{"message":"Weekly usage limit reached. It resets in 4 days.","failure":"another_failure"}`, ""},
		{"no response", 0, "", ""},
		{"cancelled", 0, "", `{"stopReason":"cancelled"}`},
		{"refused", 0, "", `{"stopReason":"refusal"}`},
		{"unknown outcome", 0, "", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.SetPromptActiveForTest(true)
			var err error
			if tc.code != 0 {
				err = &providerkit.JSONRPCResponseError{Code: tc.code, Message: "Rate limited", Data: json.RawMessage(tc.data)}
			}
			var response json.RawMessage
			if tc.response != "" {
				response = json.RawMessage(tc.response)
			}
			a.FinishPromptRequestForTest(grokTestSession, response, err)
			assert.Zero(t, sink.AutoScheduleCount())
			assert.Zero(t, sink.AutoCancelCount())
			assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyRateLimits))
		})
	}
}

func TestGrokWeeklyLimitWithoutUsableDelay(t *testing.T) {
	t.Parallel()
	for _, delay := range []string{"", "0 days", "-1 day", "8 days", "999999999999999999999 hours", "1 day 2 hours", "1.5 days", "tomorrow"} {
		t.Run(delay, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.SetPromptActiveForTest(true)
			data, err := json.Marshal("Weekly usage limit reached. It resets in " + delay + ".")
			require.NoError(t, err)
			a.FinishPromptRequestForTest(grokTestSession, nil, &providerkit.JSONRPCResponseError{Code: -32003, Message: "Rate limited", Data: data})
			assert.Zero(t, sink.AutoScheduleCount())
			assert.Zero(t, sink.AutoCancelCount())
			window := map[string]any{"rate_limit_type": "seven_day", "status": "exceeded"}
			assert.Equal(t, []any{map[string]any{
				"mode": "replace", "values": map[string]any{"seven_day": window},
			}}, sink.SessionInfoValues(contracts.SessionInfoKeyRateLimits))
		})
	}
}

func TestGrokInterruptedPromptDoesNotChangeUsageLimit(t *testing.T) {
	t.Parallel()
	for _, err := range []error{nil, &providerkit.JSONRPCResponseError{Code: -32003, Message: "Rate limited", Data: json.RawMessage(weeklyRefusal)}} {
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.SetPromptActiveForTest(true)
		a.NoteInterruptRequestedForTest()
		a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{"stopReason":"end_turn"}`), err)
		assert.Zero(t, sink.AutoScheduleCount())
		assert.Zero(t, sink.AutoCancelCount())
		assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyRateLimits))
	}
}
