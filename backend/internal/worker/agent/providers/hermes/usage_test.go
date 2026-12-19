package hermes

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestContextUse(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	count := func() int { return len(r.sink.SessionInfoValues(contracts.SessionInfoKeyContextUsage)) }
	r.emit("session.usage", "a1", object{"usage": object{"context_used": 1180, "context_max": 128000, "input": 99999}})
	value, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	usage := value.(map[string]any)
	assert.EqualValues(t, 1180, usage[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 128000, usage[contracts.ContextUsageFieldContextWindow])

	before := count()
	r.emit("session.usage", "a1", object{"usage": object{"context_used": 1180, "context_max": 128000}})
	for _, usage := range []any{object{}, object{"context_used": -1}, nil} {
		r.emit("session.usage", "a1", object{"usage": usage})
	}
	r.emit("session.usage", "a1", "not an object")
	assert.Equal(t, before, count(), "an equal or an absent value publishes nothing")

	r.emit("session.usage", "a1", object{"usage": object{"context_used": 0}})
	value, _ = r.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	usage = value.(map[string]any)
	assert.EqualValues(t, 0, usage[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 128000, usage[contracts.ContextUsageFieldContextWindow], "the size of the window stays known")
}

func TestTheTurnEndUpdatesTheContextUse(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.finish(r.prompt("Work."), "completed", object{"usage": object{"context_used": 42, "context_max": 1000}})
	value, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	assert.EqualValues(t, 42, value.(map[string]any)[contracts.ContextUsageFieldContextTokens])
}

func TestRateLimits(t *testing.T) {
	t.Parallel()
	windows := map[string]json.RawMessage{
		"requests_min":  json.RawMessage(`{"limit":100,"remaining":25,"reset_seconds":30,"captured_at":1000}`),
		"tokens_min":    json.RawMessage(`{"limit":1000,"remaining":1000,"reset_seconds":0,"captured_at":1000}`),
		"tokens_hour":   json.RawMessage(`{"limit":0,"remaining":0}`),
		"requests_hour": json.RawMessage(`{"limit":10,"remaining":-1}`),
		"provider":      json.RawMessage(`"acme"`),
	}
	millis := float64(time.Unix(2000, 0).UnixMilli())
	values, recovered := rateLimits(windows, &planGauge{ID: "weekly", UsedBasisPoints: new(9900.0), Label: "Weekly", ResetsAtMillis: &millis})
	assert.False(t, recovered, "the report contains invalid windows")
	require.Len(t, values, 3)
	requests := values["requests_min"].(map[string]any)
	assert.InDelta(t, 0.75, requests[contracts.RateLimitFieldUtilization], 1e-9)
	assert.EqualValues(t, 1030, requests[contracts.RateLimitFieldResetsAt])
	tokens := values["tokens_min"].(map[string]any)
	assert.InDelta(t, 0, tokens[contracts.RateLimitFieldUtilization], 1e-9)
	assert.NotContains(t, tokens, contracts.RateLimitFieldResetsAt, "zero seconds is an unread time")
	plan := values["plan:weekly"].(map[string]any)
	assert.InDelta(t, 0.99, plan[contracts.RateLimitFieldUtilization], 1e-9)
	assert.EqualValues(t, 2000, plan[contracts.RateLimitFieldResetsAt])
	assert.Equal(t, "Weekly", plan[contracts.RateLimitFieldLabel])
	empty, cleared := rateLimits(nil, nil)
	assert.Empty(t, empty)
	assert.False(t, cleared)
	unnamed, cleared := rateLimits(nil, &planGauge{UsedBasisPoints: new(10.0)})
	assert.Empty(t, unnamed, "a gauge without an id has no row")
	assert.False(t, cleared)
}

func TestUsageEventsPublishTheRateLimits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("session.usage", "a1", object{"rate_limit": object{"requests_min": object{"limit": 10, "remaining": 5}}})
	value, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	require.True(t, ok)
	update := value.(map[string]any)
	assert.Equal(t, contracts.RateLimitUpdateModeReplace, update[contracts.RateLimitUpdateFieldMode])
	assert.Contains(t, update[contracts.RateLimitUpdateFieldValues], "requests_min")
}

func TestHermesRecoveredUsageCancelsOnlyTheUsageRetry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, remaining := range []int{0, 4} {
		r.emit("session.usage", "a1", object{"rate_limit": object{"requests_min": object{"limit": 10, "remaining": remaining}}})
		if remaining == 0 {
			require.Zero(t, r.sink.AutoCancelCount())
		}
	}
	require.Equal(t, 1, r.sink.AutoCancelCount())
}

func TestHermesPlanRecoveryRequiresAReading(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		gauge  object
		cancel bool
	}{
		{"missing", object{"id": "weekly"}, false},
		{"null", object{"id": "weekly", "used_bp": nil}, false},
		{"negative", object{"id": "weekly", "used_bp": -1}, false},
		{"exhausted", object{"id": "weekly", "used_bp": 10000}, false},
		{"explicit zero", object{"id": "weekly", "used_bp": 0}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit("session.usage", "a1", object{"plan_gauge": tc.gauge, "rate_limit": object{"requests_min": object{"limit": 10, "remaining": 5}}})
			if tc.cancel {
				require.Equal(t, 1, r.sink.AutoCancelCount())
				assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, r.sink.LastAutoCancel())
			} else {
				assert.Zero(t, r.sink.AutoCancelCount())
			}
		})
	}
}

func TestHermesPartialQuotaPublishesValidWindowWithoutCancellingRetry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("session.usage", "a1", object{
		"rate_limit": object{
			"requests_min": object{"limit": 10, "remaining": 5, "reset_seconds": 10, "captured_at": 100},
			"tokens_hour":  object{"limit": 1000},
		},
	})
	updates := r.sink.SessionInfoValues(contracts.SessionInfoKeyRateLimits)
	require.Len(t, updates, 1)
	update := updates[0].(map[string]any)
	assert.Equal(t, contracts.RateLimitUpdateModeReplace, update[contracts.RateLimitUpdateFieldMode])
	windows := update[contracts.RateLimitUpdateFieldValues].(map[string]any)
	assert.Contains(t, windows, "requests_min")
	assert.NotContains(t, windows, "tokens_hour")
	assert.Zero(t, r.sink.AutoCancelCount(), "the missing token count prevents a recovery decision")
}

func TestHermesUsageRecoveryRequiresMatchingWindow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("session.usage", "a1", object{"rate_limit": object{"requests_min": object{"limit": 10, "remaining": 5, "reset_seconds": 10, "captured_at": 100}}})
	for _, source := range []string{`{"error_surface":{"resets_at":7777}}`, `{"error_surface":{}}`, `{}`, `{`} {
		assert.False(t, r.sink.UsageCancellationMatches([]byte(source), time.Time{}), "source %q", source)
	}
	assert.True(t, r.sink.UsageCancellationMatches([]byte(`{"error_surface":{"resets_at":110}}`), time.Time{}))
}
