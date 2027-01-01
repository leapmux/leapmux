package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestSideQuerySinkOriginalFallbackAndTranscriptScope(t *testing.T) {
	t.Parallel()
	// A turn without a message can end with its text in the last frame, in the format of the provider.
	for _, provider := range []v1.AgentProvider{v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, v1.AgentProvider_AGENT_PROVIDER_QODER} {
		sink := newSideQuerySink(testRegistry.Plugin(provider), nil)
		require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
			Original:   []byte(`{"type":"result","result":"fallback answer"}`),
			Completion: agent.MessageCompletionComplete,
		}, agent.SpanInfo{}))
		assert.Equal(t, sideQueryProgress{text: "fallback answer", settled: true}, sink.progress(), "%s", provider)

		failed := newSideQuerySink(testRegistry.Plugin(provider), nil)
		require.NoError(t, failed.PersistTurnEnd(agent.MessageContent{
			Original:   []byte(`{"type":"result","is_error":true,"result":"boom"}`),
			Completion: agent.MessageCompletionError,
		}, agent.SpanInfo{}))
		assert.Equal(t, sideQueryProgress{settled: true, failed: true}, failed.progress(), "%s", provider)
	}
	// The frame of another provider is not read as one of Claude Code.
	other := newSideQuerySink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CODEX), nil)
	require.NoError(t, other.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result","is_error":true,"result":"no answer"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{}))
	assert.Equal(t, sideQueryProgress{settled: true}, other.progress())
	sink := newSideQuerySink(nil, nil)

	// TranscriptScopeFor preserves captured writer and WriteReceipt, and supports Historical/Goal facets.
	outer := agent.NewProbeProviderServices()
	receipt := agent.NewTranscriptWriteReceipt()
	captured := agent.CaptureTranscript(outer, agent.MessageContent{Original: []byte("orig")}, agent.SpanInfo{})
	scope, err := sink.TranscriptScopeFor(captured)
	require.NoError(t, err)
	nested, err := scope.CaptureTranscript(agent.MessageContent{Original: []byte("child"), WriteReceipt: receipt}, agent.SpanInfo{})
	require.NoError(t, err)
	assert.Equal(t, outer, nested.TranscriptWriter())
	assert.Same(t, receipt, nested.FrozenContent().WriteReceipt)

	histScope, err := sink.HistoricalTranscriptScopeFor(captured)
	require.NoError(t, err)
	require.NotNil(t, histScope)
	goalWriter, err := sink.GoalWriterFor(captured)
	require.NoError(t, err)
	require.NoError(t, goalWriter.ClearGoal())
}

// Some providers send the answer as a message and stream no text.
func TestSideQuerySinkTakesTheAnswerFromTheLastMessage(t *testing.T) {
	t.Parallel()
	plugin := testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	message := func(text string) agent.MessageContent {
		return agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}`)}
	}
	end := agent.MessageContent{Completion: agent.MessageCompletionComplete}
	sent := func(t *testing.T, sink *sideQuerySink, source v1.MessageSource, text string) {
		t.Helper()
		require.NoError(t, sink.PersistMessage(source, message(text), agent.SpanInfo{}))
	}
	const fromAgent, fromUser = v1.MessageSource_MESSAGE_SOURCE_AGENT, v1.MessageSource_MESSAGE_SOURCE_USER

	t.Run("without deltas", func(t *testing.T) {
		t.Parallel()
		sink := newSideQuerySink(plugin, nil)
		sent(t, sink, fromAgent, "I look at the file.")
		sent(t, sink, fromAgent, "It waits for the jitter.")
		sent(t, sink, fromUser, "not an answer")
		require.NoError(t, sink.PersistTurnEndUnpublished(end, agent.SpanInfo{}))
		progress := sink.progress()
		assert.Equal(t, sideQueryProgress{text: "It waits for the jitter.", epoch: progress.epoch, settled: true}, progress)
		sent(t, sink, fromAgent, "too late")
		assert.Equal(t, "It waits for the jitter.", sink.progress().text)
	})

	t.Run("the complete message replaces its deltas", func(t *testing.T) {
		t.Parallel()
		sink := newSideQuerySink(plugin, nil)
		sink.appendText("streamed")
		sent(t, sink, fromAgent, "message")
		require.NoError(t, sink.PersistTurnEnd(end, agent.SpanInfo{}))
		assert.Equal(t, "message", sink.progress().text)
	})
}

// A helper often writes a remark before a tool call. The remark is a step and not a part of the answer.
func TestSideChatAnswerIsTheLastMessage(t *testing.T) {
	t.Parallel()
	const remark, answer = "Let me check the code.", "The handler stops after attempt 10."
	for name, tc := range map[string]struct {
		provider     v1.AgentProvider
		streams      bool
		text         func(string) string
		call, result string
	}{
		"Claude Code with deltas": {
			provider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, streams: true,
			text: func(text string) string {
				return `{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}`
			},
			call:   `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call","name":"Read","input":{"file_path":"a.go"}}]}}`,
			result: `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"package a"}]}}`,
		},
		"Codex with whole messages": {
			provider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
			text: func(text string) string {
				return `{"item":{"type":"agentMessage","id":"message","text":"` + text + `"}}`
			},
			call:   `{"item":{"type":"commandExecution","id":"call","command":"cat a.go","status":"inProgress"}}`,
			result: `{"item":{"type":"commandExecution","id":"call","command":"cat a.go","status":"completed","aggregatedOutput":"package a"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := newSideQuerySink(testRegistry.Plugin(tc.provider), nil)
			send := func(content string, span agent.SpanInfo) {
				t.Helper()
				require.NoError(t, sink.PersistMessage(v1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(content)}, span))
			}
			say := func(text string) {
				t.Helper()
				if tc.streams {
					sink.appendText(text[:5])
					sink.appendText(text[5:])
				}
				send(tc.text(text), agent.SpanInfo{})
			}
			call := agent.SpanInfo{SpanID: "call", SpanType: "Read"}
			say(remark)
			send(tc.call, call)
			send(tc.result, call)
			say(answer)
			require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
			assert.Equal(t, answer, sink.progress().text)
		})
	}
}

func TestSideChatSinkReportsOverflowAsFailure(t *testing.T) {
	t.Parallel()
	complete := agent.MessageContent{Completion: agent.MessageCompletionComplete}
	overflow := strings.Repeat("x", maxSideChatAnswerBytes+1)

	t.Run("in the final frame", func(t *testing.T) {
		t.Parallel()
		sink := newSideQuerySink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), nil)
		final := complete
		final.Original = []byte(`{"type":"result","result":"` + overflow + `"}`)
		require.NoError(t, sink.PersistTurnEnd(final, agent.SpanInfo{}))
		assert.Equal(t, sideQueryProgress{settled: true, failed: true, overflow: true}, sink.progress(), "an answer over the limit must not look like an empty answer")
	})

	t.Run("in the stream", func(t *testing.T) {
		t.Parallel()
		sink := newSideQuerySink(nil, nil)
		sink.appendText("The start of the answer. ")
		sink.appendText(overflow)
		require.NoError(t, sink.PersistTurnEnd(complete, agent.SpanInfo{}))
		assert.Equal(t, sideQueryProgress{text: "The start of the answer. ", settled: true, failed: true, overflow: true}, sink.progress(), "a cut answer must not look complete")
	})
}
