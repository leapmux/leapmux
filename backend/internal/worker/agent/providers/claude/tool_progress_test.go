package claude

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below are verbatim captures from `claude 2.1.258` running with
// the same flags Start passes (--output-format stream-json --verbose),
// so the field names and the synthetic tool_use_id shapes are the CLI's own and
// not a guess at them.
const (
	claudeHeartbeatFrame = `{"type":"tool_progress","tool_use_id":"toolu_01TZ7EZih11vksrqCqRgGVi2-heartbeat-0",` +
		`"tool_name":"Bash","parent_tool_use_id":"toolu_01TZ7EZih11vksrqCqRgGVi2","elapsed_time_seconds":30,` +
		`"heartbeat":true,"session_id":"995209bb-888f-46e8-8b21-f8c37c4f8043","uuid":"c984f7dd-41ff-4850-b2d4-519102d23649"}`

	claudeSubagentRetryFrame = `{"type":"tool_progress","tool_use_id":"agent_msg_01abc","tool_name":"Agent",` +
		`"parent_tool_use_id":"toolu_01LPaMFvQw8He49JbtUk7MZx","elapsed_time_seconds":0,"subagent_type":"Explore",` +
		`"subagent_retry":{"agent_id":"a-1","attempt":2,"max_retries":5,"retry_delay_ms":4000,` +
		`"error_status":529,"error_category":"overloaded"},"session_id":"s-1","uuid":"u-1"}`

	// The resolved signal: the SAME frame with subagent_retry absent. There is no
	// separate "resolved" type on the wire.
	claudeSubagentRetryResolvedFrame = `{"type":"tool_progress","tool_use_id":"agent_msg_01abc","tool_name":"Agent",` +
		`"parent_tool_use_id":"toolu_01LPaMFvQw8He49JbtUk7MZx","elapsed_time_seconds":0,"subagent_type":"Explore",` +
		`"session_id":"s-1","uuid":"u-2"}`
)

// runningToolUpdate returns the running_tool payload of the last broadcast, and
// fails the test when none was broadcast.
func runningToolUpdate(t *testing.T, sink *outputTestSink) map[string]any {
	t.Helper()
	v, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
	require.True(t, ok, "expected a running_tool broadcast")
	update, ok := v.(map[string]any)
	require.True(t, ok, "running_tool must be an object, got %T", v)
	return update
}

// Heartbeat frames are ignored because the Worker now emits and replays
// elapsed_ms for every open tool span across all providers and subagents.
func TestHandleOutput_ToolProgressHeartbeatIsIgnored(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	agent.HandleOutput([]byte(claudeHeartbeatFrame))

	_, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
	assert.False(t, ok, "heartbeat frames must not broadcast running_tool")

	// Ephemeral: nothing reaches the timeline or notifications either.
	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
}

// The span id alone does not address a tool_use row: it is unique inside one
// provider session, and the browser keys its live entry by the pair. The
// producer must therefore state the session it runs in.
func TestHandleOutput_ToolProgressStatesTheAgentSession(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	sink.UpdateSessionID("sess-1")
	agent.HandleOutput([]byte(claudeSubagentRetryFrame))

	assert.Equal(t, "sess-1", runningToolUpdate(t, sink)[contracts.RunningToolFieldAgentSessionId])
}

// The session the update states must be the one the worker stamps on the rows,
// so it follows the CLI rather than the id the launch chose. The transcript rows
// of the new session would otherwise find no entry.
func TestHandleOutput_ToolProgressFollowsASessionTheCLIReports(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	sink.UpdateSessionID("sess-1")
	agent.HandleOutput([]byte(`{"type":"system","subtype":"init","session_id":"sess-2"}`))
	agent.HandleOutput([]byte(claudeSubagentRetryFrame))

	assert.Equal(t, "sess-2", runningToolUpdate(t, sink)[contracts.RunningToolFieldAgentSessionId])
}

// A frame that arrives before any session is known still ships. An empty string
// is what the browser reads for a row that states no session, so the two meet at
// one key rather than the update dropping.
func TestHandleOutput_ToolProgressShipsAnEmptySessionUnchanged(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	agent.HandleOutput([]byte(claudeSubagentRetryFrame))

	update := runningToolUpdate(t, sink)
	require.Contains(t, update, contracts.RunningToolFieldAgentSessionId)
	assert.Equal(t, "", update[contracts.RunningToolFieldAgentSessionId])
}

// The leak this handler closes: before it existed, tool_progress fell to the
// default case and was broadcast as a span-less stream chunk. With NO span open
// -- exactly the state during a top-level Agent/Task call, which opens none --
// the tracker let it through and the frontend appended the raw JSON to the
// chat's streaming text.
func TestHandleOutput_ToolProgressNeverReachesTheStreamingText(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	require.Empty(t, sink.OpenSpans(), "the leak needs no span open, which is the Agent-tool case")

	agent.HandleOutput([]byte(claudeHeartbeatFrame))
	agent.HandleOutput([]byte(claudeSubagentRetryFrame))
	assert.Equal(t, 0, sink.MessageCount())
}

func TestParseClaudeToolProgress_HeartbeatWithSubagentTypeDoesNotClearRetry(t *testing.T) {
	t.Parallel()

	frame := []byte(`{"type":"tool_progress","tool_use_id":"toolu_sub-heartbeat-0","tool_name":"Agent",` +
		`"parent_tool_use_id":"toolu_sub","elapsed_time_seconds":30,"heartbeat":true,"subagent_type":"Explore"}`)
	update, ok := parseClaudeToolProgress(frame, "sess-1")
	assert.False(t, ok, "a heartbeat frame carrying subagent_type must not emit retry: null")
	assert.Nil(t, update)
}

// Subagent spawn calls carry NoSpan alongside Opening: true so they open no
// rail in SpanTracker, yet still appear in RunningStarts so the Worker tracks
// and replays their elapsed time alongside regular tool calls.
func TestClaudeSpanInfoFor_TracksSpawnToolUsesInRunningStarts(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	services := agent.NewProviderServices(sink)
	env := &messageEnvelope{}
	require.NoError(t, json.Unmarshal([]byte(`{"type":"assistant","message":{"content":[`+
		`{"type":"tool_use","id":"agent-1","name":"Agent","input":{}},`+
		`{"type":"tool_use","id":"bash-1","name":"Bash","input":{}},`+
		`{"type":"tool_use","id":"task-2","name":"Task","input":{}}`+
		`]}}`), env))

	info := claudeSpanInfoFor(services, claudeMsgTypeAssistant, env, "")
	assert.True(t, info.NoSpan)
	assert.True(t, info.Opening)
	assert.Equal(t, []agent.SpanOpen{
		{SpanID: "bash-1", SpanType: "Bash"},
		{SpanID: "task-2", SpanType: "Task", NoSpan: true},
	}, info.ExtraOpens)
	assert.Equal(t, []string{"agent-1", "bash-1", "task-2"}, info.RunningStarts())
	require.Len(t, info.Transition().Open, 1)
	assert.Equal(t, "bash-1", info.Transition().Open[0].SpanID)
}

// Claude runs subagents in parallel, so retry updates can interleave. Each must
// address its own card.
func TestHandleOutput_ToolProgressKeepsParallelToolsApart(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	agent.HandleOutput([]byte(`{"type":"tool_progress","tool_use_id":"agent_msg_A","tool_name":"Agent",` +
		`"parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"subagent_type":"Explore",` +
		`"subagent_retry":{"agent_id":"a-1","attempt":1,"max_retries":5,"retry_delay_ms":1000,"error_status":529,"error_category":"overloaded"}}`))
	agent.HandleOutput([]byte(`{"type":"tool_progress","tool_use_id":"agent_msg_B","tool_name":"Agent",` +
		`"parent_tool_use_id":"toolu_B","elapsed_time_seconds":0,"subagent_type":"Plan",` +
		`"subagent_retry":{"agent_id":"a-2","attempt":2,"max_retries":5,"retry_delay_ms":2000,"error_status":529,"error_category":"overloaded"}}`))

	infos := sink.SessionInfos()
	require.Len(t, infos, 2)
	first := infos[0][contracts.SessionInfoKeyRunningTool].(map[string]any)
	second := infos[1][contracts.SessionInfoKeyRunningTool].(map[string]any)
	assert.Equal(t, "toolu_A", first[contracts.RunningToolFieldSpanId])
	assert.Equal(t, "toolu_B", second[contracts.RunningToolFieldSpanId])
}

func TestHandleOutput_ToolProgressSubagentRetryCarriesEveryField(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	agent.HandleOutput([]byte(claudeSubagentRetryFrame))

	update := runningToolUpdate(t, sink)
	assert.Equal(t, "toolu_01LPaMFvQw8He49JbtUk7MZx", update[contracts.RunningToolFieldSpanId])
	// elapsed_ms is owned by the Worker's span lifecycle, never overwritten by a
	// subagent retry frame.
	assert.NotContains(t, update, contracts.RunningToolFieldElapsedMs)

	retry, ok := update[contracts.RunningToolFieldRetry].(map[string]any)
	require.True(t, ok, "an unresolved retry ships an object")
	assert.Equal(t, 2, retry[contracts.RunningToolRetryFieldAttempt])
	assert.Equal(t, 5, retry[contracts.RunningToolRetryFieldMaxRetries])
	assert.Equal(t, int64(4000), retry[contracts.RunningToolRetryFieldRetryDelayMs])
	assert.Equal(t, 529, retry[contracts.RunningToolRetryFieldErrorStatus])
	assert.Equal(t, "overloaded", retry[contracts.RunningToolRetryFieldErrorCategory])
}

func TestHandleOutput_ToolProgressResolvedRetryShipsAnExplicitNull(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	agent.HandleOutput([]byte(claudeSubagentRetryResolvedFrame))

	update := runningToolUpdate(t, sink)
	// Present AND nil. An absent key would leave the badge stuck on the last
	// attempt; a nil one tells the frontend the retry resolved.
	require.Contains(t, update, contracts.RunningToolFieldRetry)
	assert.Nil(t, update[contracts.RunningToolFieldRetry])

	// It must survive the marshal the broadcast path performs, as JSON null.
	encoded, err := json.Marshal(update)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"retry":null`)
}

// error_status is nullable on the wire. A null must not become a 0, which reads
// as a real HTTP status.
func TestHandleOutput_ToolProgressRetryKeepsANullErrorStatusNull(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))
	agent.HandleOutput([]byte(`{"type":"tool_progress","tool_use_id":"agent_x","tool_name":"Agent",` +
		`"parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"subagent_type":"Plan",` +
		`"subagent_retry":{"agent_id":"a","attempt":1,"max_retries":3,"retry_delay_ms":1000,` +
		`"error_status":null,"error_category":"connection_error"}}`))

	retry := runningToolUpdate(t, sink)[contracts.RunningToolFieldRetry].(map[string]any)
	assert.Nil(t, retry[contracts.RunningToolRetryFieldErrorStatus])
	assert.Equal(t, "connection_error", retry[contracts.RunningToolRetryFieldErrorCategory])
}

func TestHandleOutput_ToolProgressDropsWhatNoCardCanCarry(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		// Nothing to attach the badge to.
		"absent parent": `{"type":"tool_progress","tool_use_id":"toolu_A-heartbeat-0","tool_name":"Bash","elapsed_time_seconds":30,"heartbeat":true}`,
		"null parent":   `{"type":"tool_progress","tool_use_id":"toolu_A-heartbeat-0","tool_name":"Bash","parent_tool_use_id":null,"elapsed_time_seconds":30,"heartbeat":true}`,
		"empty parent":  `{"type":"tool_progress","tool_use_id":"toolu_A-heartbeat-0","tool_name":"Bash","parent_tool_use_id":"","elapsed_time_seconds":30,"heartbeat":true}`,
		// The bash_progress family: reachable only under CLAUDE_CODE_REMOTE or a
		// container id, so it is dropped rather than guessed at.
		"bash_progress": `{"type":"tool_progress","tool_use_id":"toolu_A","tool_name":"Bash","parent_tool_use_id":"toolu_A","elapsed_time_seconds":30,"task_id":"t-1"}`,
		// The repl_tool_call family: needs the REPL tool.
		"repl_call": `{"type":"tool_progress","tool_use_id":"toolu_A","tool_name":"REPL","parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"repl_call":{"phase":"start"}}`,
		"malformed": `{"type":"tool_progress",`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sink := &outputTestSink{}
			agent := newTestAgent(agent.NewProviderServices(sink))
			agent.HandleOutput([]byte(line))

			_, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
			assert.False(t, ok, "nothing to show, so nothing is broadcast")
			assert.Equal(t, 0, sink.MessageCount())
		})
	}
}

// A frame whose subagent_retry does not decode is dropped WHOLE rather than
// degraded to "running, no retry". That costs nothing: the retry family always
// reports elapsed_time_seconds 0, so a degraded update would carry no elapsed
// time and the badge would render nothing anyway.
func TestHandleOutput_ToolProgressDropsAnUndecodableRetry(t *testing.T) {
	t.Parallel()

	for name, retry := range map[string]string{
		"a string":         `"x"`,
		"a number":         `42`,
		"a mistyped field": `{"attempt":"2","max_retries":5}`,
		"an array":         `[1,2]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sink := &outputTestSink{}
			agent := newTestAgent(agent.NewProviderServices(sink))
			agent.HandleOutput([]byte(`{"type":"tool_progress","tool_use_id":"agent_x","tool_name":"Agent",` +
				`"parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"subagent_type":"Plan",` +
				`"subagent_retry":` + retry + `}`))

			_, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
			assert.False(t, ok)
		})
	}
}

// The update carries the span identity and retry state, and NOTHING else.
// The card already shows the tool's name and a subagent's type from the tool_use
// row, so broadcasting either here would store a value no component reads.
//
// `tool_name` is also not captured at all, which is what keeps a MISTYPED one
// harmless: an unknown field is skipped, while a `tool_name` field of the wrong
// type would fail the whole decode and cost the badge a readable retry update.
func TestHandleOutput_ToolProgressCarriesOnlyWhatTheBadgeRenders(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		"a well-formed frame": `{"type":"tool_progress","tool_use_id":"agent_x","tool_name":"Agent",` +
			`"parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"subagent_type":"Explore"}`,
		"no tool name": `{"type":"tool_progress","tool_use_id":"agent_x",` +
			`"parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"subagent_type":"Explore"}`,
		"a mistyped tool name": `{"type":"tool_progress","tool_use_id":"agent_x","tool_name":42,` +
			`"parent_tool_use_id":"toolu_A","elapsed_time_seconds":0,"subagent_type":"Explore"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sink := &outputTestSink{}
			agent := newTestAgent(agent.NewProviderServices(sink))
			sink.UpdateSessionID("sess-1")
			agent.HandleOutput([]byte(line))

			update := runningToolUpdate(t, sink)
			assert.Equal(t, map[string]any{
				contracts.RunningToolFieldSpanId:         "toolu_A",
				contracts.RunningToolFieldAgentSessionId: "sess-1",
				contracts.RunningToolFieldRetry:          nil,
			}, update)
		})
	}
}

func TestClaudeNonNegativeCount(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		raw    string
		want   int64
		wantOk bool
	}{
		"plain integer":      {`30`, 30, true},
		"zero":               {`0`, 0, true},
		"absent":             {``, 0, false},
		"quoted":             {`"30"`, 0, false},
		"json null":          {`null`, 0, false},
		"fractional":         {`230.0`, 230, true},
		"exponent":           {`1.5e4`, 15000, true},
		"truncates down":     {`29.9`, 29, true},
		"negative":           {`-5`, 0, false},
		"negative fraction":  {`-0.5`, 0, false},
		"float64 overflow":   {`1e400`, 0, false},
		"int64 out of range": {`1e300`, 0, false},
		"not a number":       {`{"a":1}`, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := claudeNonNegativeCount(json.RawMessage(tc.raw))
			assert.Equal(t, tc.want, got)
			// A real 0 is distinct from "no usable number": the elapsed-time
			// caller ships the first and omits the key for the second.
			assert.Equal(t, tc.wantOk, ok)
		})
	}
}

// The shared clamp must give the thinking-token estimate the same answers it
// gave before it was extracted.
func TestParseThinkingTokens_SanitizesThroughTheSharedClamp(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		line string
		want int64
		ok   bool
	}{
		"plain":             {`{"type":"system","subtype":"thinking_tokens","estimated_tokens":230}`, 230, true},
		"negative":          {`{"type":"system","subtype":"thinking_tokens","estimated_tokens":-5}`, 0, true},
		"overflow":          {`{"type":"system","subtype":"thinking_tokens","estimated_tokens":1e400}`, 0, true},
		"out of range":      {`{"type":"system","subtype":"thinking_tokens","estimated_tokens":1e300}`, 0, true},
		"quoted":            {`{"type":"system","subtype":"thinking_tokens","estimated_tokens":"230"}`, 0, true},
		"absent count":      {`{"type":"system","subtype":"thinking_tokens"}`, 0, true},
		"another subtype":   {`{"type":"system","subtype":"init","estimated_tokens":230}`, 0, false},
		"not a system line": {`{"type":"assistant"}`, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseThinkingTokens([]byte(tc.line))
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

// An unhandled frame, an incomplete stream event or a delta for another
// session must never affect the counters or the saved transcript.
func TestHandleOutput_NoUnhandledTypeReachesTheStreamingText(t *testing.T) {
	t.Parallel()

	sink := &outputTestSink{}
	agent := newTestAgent(agent.NewProviderServices(sink))

	agent.sessionID = "current"
	for _, line := range []string{
		`{"type":"stream_event","event":{"type":"content_block_delta"}}`,
		`{"type":"stream_event","session_id":"stale","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"old answer"}}}`,
		`{"type":"stream_event","session_id":"current","event":{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"private argument"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"unknown","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"child thought"}}}`,
		`{"type":"tool_use_summary","summary":"x"}`,
		`{"type":"sdk_status","status":"requesting"}`,
		`{"type":"compact_progress"}`,
		`{"type":"an_unknown_future_frame"}`,
	} {
		agent.HandleOutput([]byte(line))
	}
	assert.Empty(t, sink.ProgressUpdates())
	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
}
