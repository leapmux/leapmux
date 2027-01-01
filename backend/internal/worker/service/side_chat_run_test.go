package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestSideChatSinkOriginalFallbackAndTranscriptScope(t *testing.T) {
	t.Parallel()
	// A turn without a message can end with its text in the last frame, in the format of the provider.
	for _, provider := range []v1.AgentProvider{v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, v1.AgentProvider_AGENT_PROVIDER_QODER} {
		sink := newTestSideChatSink(testRegistry.Plugin(provider))
		require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
			Original:   []byte(`{"type":"result","result":"fallback answer"}`),
			Completion: agent.MessageCompletionComplete,
		}, agent.SpanInfo{}))
		assert.Equal(t, sideChatProgress{text: "fallback answer", end: sideChatEndAnswered}, sink.progress(), "%s", provider)

		failed := newTestSideChatSink(testRegistry.Plugin(provider))
		require.NoError(t, failed.PersistTurnEnd(agent.MessageContent{
			Original:   []byte(`{"type":"result","is_error":true,"result":"boom"}`),
			Completion: agent.MessageCompletionError,
		}, agent.SpanInfo{}))
		assert.Equal(t, sideChatProgress{end: sideChatEndFailed, reason: "boom"}, failed.progress(), "%s", provider)
	}
	// The frame of another provider is not read as one of Claude Code.
	other := newTestSideChatSink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CODEX))
	require.NoError(t, other.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result","is_error":true,"result":"no answer"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{}))
	assert.Equal(t, sideChatProgress{end: sideChatEndAnswered}, other.progress())
	sink := newTestSideChatSink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))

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
func TestSideChatSinkTakesTheAnswerFromTheLastMessage(t *testing.T) {
	t.Parallel()
	plugin := testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	end := agent.MessageContent{Completion: agent.MessageCompletionComplete}
	sent := func(t *testing.T, sink *sideChatSink, source v1.MessageSource, text string) {
		t.Helper()
		require.NoError(t, sink.PersistMessage(source, claudeText(t, text), agent.SpanInfo{}))
	}
	const fromAgent, fromUser = v1.MessageSource_MESSAGE_SOURCE_AGENT, v1.MessageSource_MESSAGE_SOURCE_USER

	t.Run("without deltas", func(t *testing.T) {
		t.Parallel()
		sink := newTestSideChatSink(plugin)
		sent(t, sink, fromAgent, "I look at the file.")
		sent(t, sink, fromAgent, "It waits for the jitter.")
		sent(t, sink, fromUser, "not an answer")
		require.NoError(t, sink.PersistTurnEndUnpublished(end, agent.SpanInfo{}))
		progress := sink.progress()
		assert.Equal(t, sideChatProgress{text: "It waits for the jitter.", epoch: progress.epoch, end: sideChatEndAnswered}, progress)
		sent(t, sink, fromAgent, "too late")
		assert.Equal(t, "It waits for the jitter.", sink.progress().text)
	})

	t.Run("the complete message replaces its deltas", func(t *testing.T) {
		t.Parallel()
		sink := newTestSideChatSink(plugin)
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
			sink := newTestSideChatSink(testRegistry.Plugin(tc.provider))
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

func TestSideChatTimeout(t *testing.T) {
	t.Parallel()
	for seconds, want := range map[uint32]time.Duration{
		0: 90 * time.Second, 1: 5 * time.Second, 5: 5 * time.Second, 120: 2 * time.Minute, 300: 5 * time.Minute, 301: 5 * time.Minute,
	} {
		assert.Equal(t, want, sideChatTimeout(seconds), "%d seconds", seconds)
	}
}

// The user reads the cause below the answer, so a long one is cut. The cut splits no character.
func TestSideChatSinkLimitsTheCauseOfAFailure(t *testing.T) {
	t.Parallel()
	s := newStepSink()
	require.NoError(t, s.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result","is_error":true,"result":"` + strings.Repeat("€", 2000) + `"}`),
		Completion: agent.MessageCompletionError,
	}, agent.SpanInfo{}))
	assert.Equal(t, sideChatProgress{end: sideChatEndFailed, reason: strings.Repeat("€", 1365)}, s.progress())
}

func TestSideChatSinkReportsOverflowAsFailure(t *testing.T) {
	t.Parallel()
	complete := agent.MessageContent{Completion: agent.MessageCompletionComplete}
	overflow := strings.Repeat("x", maxSideChatAnswerBytes+1)

	t.Run("in the final frame", func(t *testing.T) {
		t.Parallel()
		sink := newTestSideChatSink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))
		final := complete
		final.Original = []byte(`{"type":"result","result":"` + overflow + `"}`)
		require.NoError(t, sink.PersistTurnEnd(final, agent.SpanInfo{}))
		assert.Equal(t, sideChatProgress{end: sideChatEndOverflowed}, sink.progress(), "an answer over the limit must not look like an empty answer")
	})

	t.Run("in a whole message", func(t *testing.T) {
		t.Parallel()
		for _, ends := range []bool{true, false} {
			s := newStepSink()
			persistStep(t, s, claudeText(t, overflow), agent.SpanInfo{})
			assert.Len(t, s.progress().text, maxSideChatAnswerBytes, "the watches get no more than the limit")
			if ends {
				s.end(t)
				assert.Equal(t, sideChatEndOverflowed, s.progress().end)
			}
			result := s.result()
			assert.Len(t, result.text, maxSideChatAnswerBytes)
			assert.Zero(t, result.answerStep, "the whole message stays among the steps")
			assert.Len(t, s.saved, 1)
		}
	})

	t.Run("in the stream", func(t *testing.T) {
		t.Parallel()
		sink := newTestSideChatSink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))
		sink.appendText("The start of the answer. ")
		sink.appendText(overflow)
		require.NoError(t, sink.PersistTurnEnd(complete, agent.SpanInfo{}))
		assert.Equal(t, sideChatProgress{text: "The start of the answer. ", end: sideChatEndOverflowed}, sink.progress(), "a cut answer must not look complete")
	})
}

// A cleared turn ends the wait only after an error. Each other order here belongs to a turn that still answers.
func TestSideChatSinkWaitsForTheEndOfAClearedTurn(t *testing.T) {
	t.Parallel()
	active, idle := agent.TurnState{Active: true}, agent.TurnState{}
	for name, before := range map[string]func(*stepSink){
		// Antigravity can report a wakeup for a new session, and then that the session is idle.
		"an idle state before the turn": func(s *stepSink) {
			s.SetTurnState(agent.TurnState{WakeupPending: true}, 1)
			s.SetTurnState(idle, 2)
			s.SetTurnState(active, 3)
		},
		// OpenCode reads the state of its session again after it lost the event stream.
		"an idle state during the turn": func(s *stepSink) {
			s.SetTurnState(active, 1)
			s.SetTurnState(idle, 2)
			s.SetTurnState(active, 3)
		},
		"a retry after an error": func(s *stepSink) {
			s.SetTurnState(active, 1)
			reportError(s, "rate limit exceeded")
			s.SetTurnState(active, 2)
		},
		"a wakeup after an error": func(s *stepSink) {
			s.SetTurnState(active, 1)
			reportError(s, "rate limit exceeded")
			s.SetTurnState(agent.TurnState{WakeupPending: true}, 2)
		},
		"an idle state that a newer state overtook": func(s *stepSink) {
			s.SetTurnState(active, 2)
			reportError(s, "rate limit exceeded")
			s.SetTurnState(idle, 1)
		},
		"an error that a message follows": func(s *stepSink) {
			s.SetTurnState(active, 1)
			reportError(s, "rate limit exceeded")
			persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
			s.SetTurnState(idle, 2)
		},
		"an error that the next part of the answer follows": func(s *stepSink) {
			s.SetTurnState(active, 1)
			reportError(s, "rate limit exceeded")
			s.appendText(stepAnswer[:11])
			s.SetTurnState(idle, 2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStepSink()
			s.expectAnswer()
			before(s)
			require.Equal(t, sideChatEndNone, s.progress().end)
			s.appendText(strings.TrimPrefix(stepAnswer, s.progress().text))
			s.end(t)
			progress := s.progress()
			assert.Equal(t, sideChatProgress{text: stepAnswer, epoch: progress.epoch, end: sideChatEndAnswered}, progress)
			reportError(s, "too late")
			s.SetTurnState(idle, 9)
			assert.Equal(t, progress, s.progress(), "the first end stays")
		})
	}

	// A notice of the start, such as an MCP server that failed, is not the cause of a failed answer.
	t.Run("an error before the question", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		reportError(s, "the MCP server did not start")
		s.SetTurnState(idle, 1)
		assert.Equal(t, sideChatEndNone, s.progress().end)
		s.expectAnswer()
		s.end(t)
		assert.Empty(t, s.progress().reason)
	})
}

// A provider can report the cause of a failure only in its own notice, and not in the end of the turn.
func TestSideChatSinkReadsTheErrorOfANotice(t *testing.T) {
	t.Parallel()
	notify := func(t *testing.T, s *stepSink, notice string) {
		t.Helper()
		broadcast, err := s.PersistNotification(v1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(notice)})
		require.NoError(t, err)
		assert.False(t, broadcast)
	}
	// Copilot stores its errors as messages of the chat.
	store := func(t *testing.T, s *stepSink, message string) {
		t.Helper()
		persistStep(t, s, agent.MessageContent{Original: []byte(message)}, agent.SpanInfo{})
	}
	const commandCode, copilot = v1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, v1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	commandCodeError := func(text string) string {
		return `{"type":"event","event":{"type":"run_error","message":"` + text + `"}}`
	}
	copilotEvent := func(kind, text string) string {
		return `{"method":"session.event","params":{"sessionId":"s","event":{"id":"1","type":"` + kind + `","data":{"message":"` + text + `"}}}}`
	}
	for name, tc := range map[string]struct {
		provider v1.AgentProvider
		send     func(*testing.T, *stepSink, string)
		content  string
		want     string
		steps    int
	}{
		"an error": {provider: commandCode, send: notify, content: commandCodeError("rate limit exceeded "), want: "rate limit exceeded"},
		"an error over the limit": {
			provider: commandCode, send: notify, content: commandCodeError(strings.Repeat("x", maxSideChatReasonBytes+1)),
			want: strings.Repeat("x", maxSideChatReasonBytes),
		},
		"a notice without an error": {provider: commandCode, send: notify, content: `{"type":"event","event":{"type":"notice","message":"The model changed."}}`},
		"an error as a message":     {provider: copilot, send: store, content: copilotEvent("session.error", "rate limit exceeded"), want: "rate limit exceeded", steps: 1},
		"a message without an error": {
			provider: copilot, send: store, content: copilotEvent("session.info", "The model changed."), steps: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStepSinkOf(testRegistry.Plugin(tc.provider))
			s.expectAnswer()
			tc.send(t, s, tc.content)
			s.end(t)
			assert.Equal(t, sideChatProgress{end: sideChatEndAnswered, reason: tc.want}, s.progress())
			assert.Len(t, s.saved, tc.steps)
		})
	}
}

// The ACP base reports a refused prompt with a notice and a cleared turn, and with no turn end.
func TestSideChatSinkEndsARefusedPromptOfAnACPProvider(t *testing.T) {
	t.Parallel()
	s := newStepSinkOf(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_GROK_BUILD))
	base, _ := acptest.NewAgentForRPCWithResponder(t, func() *acp.Base { return &acp.Base{} }, func(b *acp.Base) *acp.Base { return b }, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"You are out of credits."}`)}
	})
	base.SetSinkForTest(agent.NewModelProgressResetSink(agent.NewProviderServices(s)))
	base.WireTurnActiveForTest()
	s.expectAnswer()
	_, err := base.SendInput(agent.Input{Text: "question"})
	require.NoError(t, err)
	for s.progress().end == sideChatEndNone {
		awaitSignal(t, s.changed, "the sink did not end the turn")
	}
	assert.Equal(t, sideChatProgress{end: sideChatEndFailed, reason: "prompt failed: json-rpc error -32000: You are out of credits."}, s.progress())
}
