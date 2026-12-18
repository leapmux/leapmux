package hermes

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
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
	values := rateLimits(windows, &planGauge{ID: "weekly", UsedBasisPoints: 9900, Label: "Weekly", ResetsAtMillis: &millis})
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
	assert.Empty(t, rateLimits(nil, nil))
	assert.Empty(t, rateLimits(nil, &planGauge{UsedBasisPoints: 10}), "a gauge without an id has no row")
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
