package service

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type reductionTestProvider struct {
	agent.ProviderDefaults
}

func (provider reductionTestProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	var value struct {
		Group *string `json:"group"`
		Kind  string  `json:"kind"`
	}
	_ = json.Unmarshal(raw, &value)
	if value.Group != nil {
		return agent.ProviderScopedNotification(*value.Group)
	}
	switch value.Kind {
	case "status":
		return agent.StatusNotification()
	case "retry":
		return agent.APIRetryNotification()
	case "boundary":
		return agent.CompactionBoundaryNotification()
	default:
		return agent.NotificationClassification{}
	}
}

func reduceNotificationPrefixes(t *testing.T, inputs []json.RawMessage, provider agent.Provider) ([]json.RawMessage, agent.NotificationReductionState) {
	t.Helper()
	var messages []json.RawMessage
	var state agent.NotificationReductionState
	for index, incoming := range inputs {
		reduced, err := reduceNotificationThread(messages, state, incoming, provider)
		require.NoError(t, err, "prefix %d", index+1)
		messages, state = reduced.messages, reduced.state
		assert.Equal(t, consolidateNotificationThread(inputs[:index+1], provider), messages, "prefix %d", index+1)
		encoded, err := agent.WithNotificationReduction(nil, state, len(messages))
		require.NoError(t, err)
		state, err = agent.DecodeNotificationReduction(encoded, len(messages))
		require.NoError(t, err)
	}
	return messages, state
}

func TestNotificationReductionMatchesBatchConsolidation(t *testing.T) {
	t.Parallel()
	for _, provider := range []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX} {
		t.Run(provider.String(), func(t *testing.T) {
			inputs := []json.RawMessage{
				raw(t, settingsChanged("A", "B")), raw(t, codexStartupStatus("one", "starting", nil)),
				[]byte(`{"type":"system","subtype":"api_retry","attempt":1}`), []byte(`{"type":"context_cleared"}`),
				raw(t, settingsChanged("B", "A")), []byte(`{"type":"plan_updated","path":"first"}`),
				raw(t, codexStartupStatus("two", "ready", nil)), []byte(`{"type":"interrupted"}`),
				[]byte(`{"type":"rate_limit","rate_limit_info":{"rateLimitType":"five_hour"}}`),
				[]byte(`{"type":"rate_limit","rate_limit_info":{"rateLimitType":"seven_day"}}`),
				[]byte(`{"type":"plan_updated","path":"second"}`), raw(t, settingsChanged("unexpected-old", "C")),
				raw(t, codexStartupStatus("one", "ready", nil)), []byte(`{"type":"stop_ignored"}`),
				[]byte(`{"type":"plan_execution"}`), []byte(`{"type":"goal_updated","transition":"set"}`),
			}
			reduceNotificationPrefixes(t, inputs, testRegistry.Plugin(provider))
		})
	}
}

func TestNotificationReductionRetainsCanceledSettingsBaseline(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{
		raw(t, settingsChanged("A", "B")), raw(t, settingsChanged("B", "A")),
		[]byte(`{"type":"settings_changed","changes":{"model":{"old":"different","new":"C"},"effort":{"old":"","new":"high"}}}`),
	}
	messages, state := reduceNotificationPrefixes(t, inputs, nil)
	require.Len(t, messages, 1)
	assert.JSONEq(t, `{"type":"settings_changed","changes":{"model":{"old":"A","new":"C"},"effort":{"old":"","new":"high"}}}`, string(messages[0]))
	assert.Empty(t, state.CancelledSettings)
}

func TestNotificationReductionPreservesVisibleSettingsFieldsAtEveryPrefix(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{
		[]byte(`{"type":"settings_changed","contextCleared":true,"extra":{"n":1.00e+0},"changes":{"model":{"old":"A","new":"B","old_label":"Alpha","new_label":"Beta","label":"Model","extra":null},"effort":{"old":"","new":"high","old_label":"","new_label":"High","label":"Effort"}}}`),
		[]byte(`{"type":"settings_changed","extra":{"n":9007199254740993},"changes":{"model":{"old":"B","new":"C","old_label":"Beta","new_label":"Gamma","label":"Current model","extra":{"kept":true}}}}`),
		[]byte(`{"type":"settings_changed","changes":{"model":{"old":"C","new":"A","old_label":"Gamma","new_label":"Alpha","label":"Model"}}}`),
		[]byte(`{"type":"settings_changed","changes":{"model":{"old":"different","new":"D","old_label":"Different","new_label":"Delta","label":"Model","extra":false}}}`),
	}
	want := []string{
		`{"type":"settings_changed","extra":{"n":1.00e+0},"changes":{"model":{"old":"A","new":"B","old_label":"Alpha","new_label":"Beta","label":"Model","extra":null},"effort":{"old":"","new":"high","old_label":"","new_label":"High","label":"Effort"}}}`,
		`{"type":"settings_changed","extra":{"n":9007199254740993},"changes":{"model":{"old":"A","new":"C","old_label":"Alpha","new_label":"Gamma","label":"Current model","extra":{"kept":true}},"effort":{"old":"","new":"high","old_label":"","new_label":"High","label":"Effort"}}}`,
		`{"type":"settings_changed","changes":{"effort":{"old":"","new":"high","old_label":"","new_label":"High","label":"Effort"}}}`,
		`{"type":"settings_changed","changes":{"model":{"old":"A","new":"D","new_label":"Delta","label":"Model","extra":false},"effort":{"old":"","new":"high","old_label":"","new_label":"High","label":"Effort"}}}`,
	}
	before := make([]json.RawMessage, len(inputs))
	for index, input := range inputs {
		before[index] = append(json.RawMessage(nil), input...)
	}
	var messages []json.RawMessage
	var state agent.NotificationReductionState
	for index, input := range inputs {
		reduced, err := reduceNotificationThread(messages, state, input, nil)
		require.NoError(t, err)
		messages, state = reduced.messages, reduced.state
		require.Len(t, messages, 1)
		assert.JSONEq(t, want[index], string(messages[0]), "prefix %d", index+1)
		batch := consolidateNotificationThread(inputs[:index+1], nil)
		require.Len(t, batch, 1)
		assert.JSONEq(t, want[index], string(batch[0]), "independent batch prefix %d", index+1)
		encoded, err := agent.WithNotificationReduction(nil, state, len(messages))
		require.NoError(t, err)
		state, err = agent.DecodeNotificationReduction(encoded, len(messages))
		require.NoError(t, err)
		assert.NotContains(t, state.CancelledSettings, "old_label")
	}
	assert.Equal(t, before, inputs)
}

func TestNotificationReductionDoesNotRestoreCanceledSettingsOnNonSettingsAppend(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{raw(t, settingsChanged("", "B")), raw(t, settingsChanged("B", "")), []byte(`{"type":"system","text":"later"}`)}
	messages, state := reduceNotificationPrefixes(t, inputs, nil)
	require.Len(t, messages, 1)
	assert.JSONEq(t, string(inputs[2]), string(messages[0]))
	assert.Equal(t, map[string]string{"model": ""}, state.CancelledSettings)
}

func TestNotificationReductionRebuildsProviderIndicesAfterRemoval(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{
		[]byte(`{"kind":"status"}`), []byte(`{"group":"a","value":1}`), []byte(`{"group":"b","value":2}`),
		[]byte(`{"kind":"boundary"}`), []byte(`{"type":"context_cleared"}`), []byte(`{"group":"a","value":3}`),
	}
	messages, state := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	require.Len(t, messages, 3)
	assert.Equal(t, map[string]int{"b": 1, "a": 3}, state.ProviderSlots)
	assert.JSONEq(t, string(inputs[2]), string(messages[0]))
	assert.JSONEq(t, string(inputs[5]), string(messages[2]))
}

func TestNotificationReductionPreservesCompactionAndContextOrdering(t *testing.T) {
	t.Parallel()
	for _, inputs := range [][]json.RawMessage{
		{[]byte(`{"kind":"status"}`), []byte(`{"kind":"boundary"}`), []byte(`{"type":"context_cleared"}`)},
		{[]byte(`{"type":"context_cleared"}`), []byte(`{"kind":"retry"}`), []byte(`{"kind":"boundary"}`)},
		{[]byte(`{"kind":"boundary"}`), []byte(`{"kind":"status"}`), []byte(`{"kind":"retry"}`), []byte(`{"kind":"status","value":2}`)},
	} {
		reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	}
}

func TestNotificationReductionKeepsTheLatestProviderScopedEntry(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{
		[]byte(`{"group":"one","value":1}`),
		[]byte(`{"group":"two","value":2}`),
		[]byte(`{"group":"one","value":3}`),
	}
	messages, state := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	assert.Equal(t, inputs[1:], messages)
	assert.Equal(t, map[string]int{"two": 1, "one": 2}, state.ProviderSlots)
}

func TestNotificationReductionProviderScopedNoticeSurvivesACompaction(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{
		[]byte(`{"group":"notice","text":"keep"}`),
		[]byte(`{"kind":"status","text":"running"}`),
		[]byte(`{"kind":"boundary"}`),
	}
	messages, state := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	assert.Equal(t, []json.RawMessage{inputs[0], inputs[2]}, messages)
	assert.Equal(t, map[string]int{"notice": 1}, state.ProviderSlots)
}

func TestNotificationReductionKeepsUnclassifiedEmptyProviderKeys(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{[]byte(`{"group":"","value":1}`), []byte(`{"group":"","value":2}`)}
	messages, state := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	assert.Equal(t, inputs, messages)
	assert.Empty(t, state.ProviderSlots)
}

func TestNotificationReductionApiRetryResolvedReplacesTheRetry(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{[]byte(`{"kind":"retry","attempt":2}`), []byte(`{"type":"api_retry_resolved"}`)}
	messages, _ := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	assert.Equal(t, inputs[1:], messages)
}

func TestNotificationReductionApiRetryEnvelopeFolds(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{[]byte(`{"type":"api_retry","count":1}`), []byte(`{"type":"api_retry","count":3}`)}
	messages, _ := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	assert.Equal(t, inputs[1:], messages)
}

func TestNotificationReductionClaudeNotificationsOfOneKeyFold(t *testing.T) {
	t.Parallel()
	plugin := testRegistry.Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	inputs := []json.RawMessage{
		[]byte(`{"type":"system","subtype":"notification","key":"stop-hook-error","message":"first error"}`),
		[]byte(`{"type":"system","subtype":"notification","key":"another-key","message":"keep this"}`),
		[]byte(`{"type":"system","subtype":"notification","key":"stop-hook-error","message":"latest error"}`),
	}
	messages, _ := reduceNotificationPrefixes(t, inputs, plugin)
	assert.Equal(t, inputs[1:], messages)
}

func TestNotificationReductionCompactionEndedEndsTheStatus(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{[]byte(`{"kind":"status"}`), []byte(`{"type":"compaction_ended","outcome":"failed"}`)}
	messages, _ := reduceNotificationPrefixes(t, inputs, reductionTestProvider{})
	assert.Equal(t, inputs[1:], messages)
}

func TestNotificationReductionKeepsEveryGoalTransition(t *testing.T) {
	t.Parallel()
	inputs := []json.RawMessage{[]byte(`{"type":"goal_updated","transition":"set"}`), []byte(`{"type":"goal_updated","transition":"pause"}`), []byte(`{"type":"goal_updated","transition":"resume"}`), []byte(`{"type":"goal_updated","transition":"restart"}`), []byte(`{"type":"goal_cleared"}`)}
	messages, _ := reduceNotificationPrefixes(t, inputs, nil)
	assert.Equal(t, inputs, messages)
}

func TestNotificationReductionRejectsCorruptState(t *testing.T) {
	t.Parallel()
	messages := []json.RawMessage{raw(t, settingsChanged("A", "B"))}
	state := agent.NotificationReductionState{CancelledSettings: map[string]string{"model": "A"}}
	reduced, err := reduceNotificationThread(messages, state, []byte(`{"type":"system"}`), nil)
	require.ErrorContains(t, err, "both visible and canceled")
	assert.Nil(t, reduced.messages)
	assert.Equal(t, []json.RawMessage{raw(t, settingsChanged("A", "B"))}, messages)
	assert.Equal(t, map[string]string{"model": "A"}, state.CancelledSettings)
}

func TestClineStatusNoticeSurvivesACompaction(t *testing.T) {
	t.Parallel()
	status := json.RawMessage(`{"event":"session.notice","payload":{"message":"The context exceeded the window.","metadata":{"kind":"context_overflow_recovery","phase":"started"}}}`)
	ended := json.RawMessage(`{"event":"session.notice","payload":{"message":"The context is compacted.","metadata":{"kind":"auto_compaction","phase":"completed"}}}`)
	rows, _ := reduceNotificationPrefixes(t, []json.RawMessage{status, ended}, testRegistry.Plugin(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE))
	require.Len(t, rows, 2)
	assert.JSONEq(t, string(status), string(rows[0]))
	assert.JSONEq(t, string(ended), string(rows[1]))
}

func TestNotificationReductionFailedProviderCompactionDoesNotMarkCompleted(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		provider  leapmuxv1.AgentProvider
		payload   string
		completed bool
	}{
		{"claude failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, `{"type":"system","subtype":"status","compact_result":"failed"}`, false},
		{"claude boundary", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, `{"type":"system","subtype":"compact_boundary"}`, true},
		{"cline failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE, `{"event":"session.notice","payload":{"metadata":{"kind":"auto_compaction","phase":"failed"}}}`, false},
		{"cline skipped", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE, `{"event":"session.notice","payload":{"metadata":{"kind":"auto_compaction","phase":"skipped"}}}`, false},
		{"cline completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE, `{"event":"session.notice","payload":{"metadata":{"kind":"auto_compaction","phase":"completed"}}}`, true},
		{"codewhale failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEWHALE, `{"event":"item.failed","payload":{"item":{"kind":"context_compaction"}}}`, false},
		{"codewhale completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEWHALE, `{"event":"item.completed","payload":{"item":{"kind":"context_compaction"}}}`, true},
		{"copilot failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, `{"method":"session.event","params":{"event":{"type":"session.compaction_complete","data":{"success":false}}}}`, false},
		{"copilot succeeded", leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, `{"method":"session.event","params":{"event":{"type":"session.compaction_complete","data":{"success":true}}}}`, true},
		{"kiro failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_KIRO, `{"sessionUpdate":"session_info_update","_meta":{"kiro":{"kind":"summarization_failed"}}}`, false},
		{"kiro completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_KIRO, `{"sessionUpdate":"session_info_update","_meta":{"kiro":{"kind":"summarization_completed"}}}`, true},
		{"grok failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, `{"method":"_x.ai/session_notification","params":{"update":{"sessionUpdate":"auto_compact_failed"}}}`, false},
		{"grok cancelled", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, `{"method":"_x.ai/session_notification","params":{"update":{"sessionUpdate":"auto_compact_cancelled"}}}`, false},
		{"grok completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, `{"method":"_x.ai/session_notification","params":{"update":{"sessionUpdate":"auto_compact_completed"}}}`, true},
		{"zcode failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, `{"type":"session.updated","payload":{"operationId":"c1","status":"failed","trigger":"auto"}}`, false},
		{"zcode skipped", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, `{"type":"session.updated","payload":{"operationId":"c1","status":"skipped","trigger":"auto"}}`, false},
		{"zcode completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, `{"type":"session.updated","payload":{"operationId":"c1","status":"completed","trigger":"auto"}}`, true},
		{"opencode failed event", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, `{"type":"session.compaction.failed"}`, false},
		{"opencode failed status", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, `{"type":"compaction","status":"failed"}`, false},
		{"opencode completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, `{"type":"session.compaction.ended"}`, true},
		{"muse failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE, `{"method":"item/completed","params":{"item":{"kind":"compaction","status":"completed","outcome":"failed"}}}`, false},
		{"muse noop", leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE, `{"method":"item/completed","params":{"item":{"kind":"compaction","status":"completed","outcome":"noop"}}}`, false},
		{"muse compacted", leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE, `{"method":"item/completed","params":{"item":{"kind":"compaction","status":"completed","outcome":"compacted"}}}`, true},
		{"commandcode failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, `{"type":"event","event":{"type":"compaction_outcome","outcome":"failed"}}`, false},
		{"commandcode too-small", leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, `{"type":"event","event":{"type":"compaction_outcome","outcome":"too-small"}}`, false},
		{"commandcode summarized", leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, `{"type":"event","event":{"type":"compaction_outcome","outcome":"summarized"}}`, true},
		{"deepseek failed", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS, `{"type":"compaction/end","data":{"error":"failed"}}`, false},
		{"deepseek completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS, `{"type":"compaction/end","data":{}}`, true},
		{"pi aborted", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, `{"type":"compaction_end","aborted":true}`, false},
		{"pi error", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, `{"type":"compaction_end","aborted":false,"errorMessage":"too small"}`, false},
		{"pi completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, `{"type":"compaction_end","result":{"summary":"done"}}`, true},
		{"ohmypi aborted", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, `{"type":"auto_compaction_end","aborted":true}`, false},
		{"ohmypi error", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, `{"type":"auto_compaction_end","errorMessage":"failed"}`, false},
		{"ohmypi refused response", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, `{"type":"response","command":"compact","success":false,"error":"too small"}`, false},
		{"ohmypi completed", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, `{"type":"auto_compaction_end","result":{"summary":"s"},"aborted":false}`, true},
		{"ohmypi response ok", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, `{"type":"response","command":"compact","success":true}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plugin := testRegistry.Plugin(tc.provider)
			reduced, err := reduceNotificationThread(nil, agent.NotificationReductionState{}, []byte(tc.payload), plugin)
			require.NoError(t, err)
			assert.Equal(t, tc.completed, reduced.completedCompaction)
		})
	}
}

func TestNotificationReductionCompletedCompactionFlag(t *testing.T) {
	t.Parallel()

	t.Run("compaction_ended with no outcome and no error is true", func(t *testing.T) {
		t.Parallel()
		reduced, err := reduceNotificationThread(nil, agent.NotificationReductionState{}, []byte(`{"type":"compaction_ended"}`), nil)
		require.NoError(t, err)
		require.Len(t, reduced.messages, 1)
		assert.True(t, reduced.completedCompaction)
	})

	t.Run("compaction_ended with failed outcome is false and still emitted", func(t *testing.T) {
		t.Parallel()
		reduced, err := reduceNotificationThread(nil, agent.NotificationReductionState{}, []byte(`{"type":"compaction_ended","outcome":"`+contracts.CompactionEndOutcomeFailed+`"}`), nil)
		require.NoError(t, err)
		require.Len(t, reduced.messages, 1)
		assert.False(t, reduced.completedCompaction)
	})

	t.Run("compaction_ended with error field and no outcome is false", func(t *testing.T) {
		t.Parallel()
		reduced, err := reduceNotificationThread(nil, agent.NotificationReductionState{}, []byte(`{"type":"compaction_ended","error":"context limit"}`), nil)
		require.NoError(t, err)
		require.Len(t, reduced.messages, 1)
		assert.False(t, reduced.completedCompaction)
	})

	t.Run("plugin compaction boundary is true", func(t *testing.T) {
		t.Parallel()
		reduced, err := reduceNotificationThread(nil, agent.NotificationReductionState{}, []byte(`{"kind":"boundary"}`), reductionTestProvider{})
		require.NoError(t, err)
		require.Len(t, reduced.messages, 1)
		assert.True(t, reduced.completedCompaction)
	})

	t.Run("completed boundary followed by context_cleared is false", func(t *testing.T) {
		t.Parallel()
		reduced, err := reduceNotificationThread(nil, agent.NotificationReductionState{}, []byte(`{"type":"compaction_ended"}`), nil)
		require.NoError(t, err)
		require.True(t, reduced.completedCompaction)
		reduced, err = reduceNotificationThread(reduced.messages, reduced.state, []byte(`{"type":"context_cleared"}`), nil)
		require.NoError(t, err)
		require.Len(t, reduced.messages, 1)
		assert.False(t, reduced.completedCompaction)
	})
}
