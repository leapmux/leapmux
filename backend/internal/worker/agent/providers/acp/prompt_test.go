package acp

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACPPromptCanStartAfterTheSessionChanges(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	a, _ := newACPTurnBase(t, agenttest.NopStdin(&output))
	require.NoError(t, agenttest.SendInput(a, "Old session input", nil))
	cleared := make(chan error, 1)
	go func() {
		_, err := a.ClearContext("")
		cleared <- err
	}()
	testutil.RequireEventually(t, func() bool {
		return a.IsPendingForTest(int64(2))
	})
	a.HandleJSONRPCResponseForTest(providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"new-session"}}`)))
	require.NoError(t, <-cleared)
	require.NoError(t, agenttest.SendInput(a, "New session input", nil))
}

func TestACPPromptIgnoresAResponseFromThePreviousSession(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	a, sink := newACPTurnBase(t, agenttest.NopStdin(&output))
	require.NoError(t, agenttest.SendInput(a, "Current session input", nil))
	a.finishPromptRequest("previous-session", json.RawMessage(`{"stopReason":"end_turn"}`), nil)
	assert.Empty(t, sink.Messages())
	active, _ := sink.LastTurnActive()
	assert.True(t, active)
	require.ErrorIs(t, agenttest.SendInput(a, "Later input", nil), agent.ErrAgentBusy)
}

func TestPromptPreparedRunsAfterAdmissionBeforeRequestPreparation(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	b, _ := newACPTurnBase(t, agenttest.NopStdin(&output))
	var events []string
	b.hooks.PromptPrepared = func() {
		assert.True(t, b.PromptActive())
		require.True(t, b.Mu.TryLock(), "the hook must not hold the state mutex")
		b.Mu.Unlock()
		require.True(t, b.turnMu.TryLock(), "the hook must not hold the turn mutex")
		b.turnMu.Unlock()
		events = append(events, "shared")
	}
	require.NoError(t, b.SendPreparedPrompt("prompt", nil, func(sessionID string) error {
		assert.Equal(t, "session-1", sessionID)
		events = append(events, "request")
		return nil
	}))
	assert.Equal(t, []string{"shared", "request"}, events)
	require.ErrorIs(t, agenttest.SendInput(b, "busy", nil), agent.ErrAgentBusy)
	require.Error(t, agenttest.SendInputForSession(b, "other-session", "stale", nil))
	assert.Equal(t, []string{"shared", "request"}, events)
}

func TestACPPromptPreservesTheCompleteNativeResultWrapper(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	a, sink := newACPTurnBase(t, agenttest.NopStdin(&output))
	original := json.RawMessage(` {"id":"native-result", "role":"result", "future":9007199254740993, "content":{"stopReason":"end_turn","usage":{"totalTokens":0}}} `)
	a.handleACPPromptResponse(original)
	require.Len(t, sink.Messages(), 1)
	assert.Equal(t, []byte(original), sink.Messages()[0].Content)
	assert.True(t, sink.Messages()[0].TurnEnd)
}

// promptEnd is one call of Hooks.PromptEnded.
type promptEnd struct {
	err     error
	stopped bool
}

// recordPromptEnds sets Hooks.PromptEnded to record each call.
func recordPromptEnds(b *Base) *[]promptEnd {
	var ends []promptEnd
	b.hooks.PromptEnded = func(result PromptOutcome) PromptEnding {
		err, stopped := result.Err, result.Stopped
		ends = append(ends, promptEnd{err: err, stopped: stopped})
		return PromptEnding{}
	}
	return &ends
}

// The hook reads each end of a prompt of the current session before the base
// writes its row or its note, so a provider can settle what it holds for the
// prompt.
func TestACPPromptEndedReadsEachEndBeforeTheBaseWritesIt(t *testing.T) {
	t.Parallel()
	failure := &providerkit.JSONRPCResponseError{Code: -32000, Message: "Rate exceeded"}
	for _, tc := range []struct {
		name        string
		response    json.RawMessage
		err         error
		interrupted bool
		// agentStopped states that the agent process stopped, as a Stop leaves it.
		agentStopped bool
		want         promptEnd
	}{
		{name: "a result", response: json.RawMessage(`{"stopReason":"end_turn"}`), want: promptEnd{}},
		{name: "an error", err: failure, want: promptEnd{err: failure}},
		{name: "an error of a stopped prompt", err: failure, interrupted: true, want: promptEnd{err: failure, stopped: true}},
		{name: "a result of a stopped prompt", response: json.RawMessage(`{"stopReason":"cancelled"}`), interrupted: true, want: promptEnd{stopped: true}},
		{name: "an error of a stopped agent", err: failure, agentStopped: true, want: promptEnd{err: failure, stopped: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var output bytes.Buffer
			b, sink := newACPTurnBase(t, agenttest.NopStdin(&output))
			var ends []promptEnd
			written := -1
			b.hooks.PromptEnded = func(result PromptOutcome) PromptEnding {
				err, stopped := result.Err, result.Stopped
				written = len(sink.Messages()) + sink.NotificationCount()
				ends = append(ends, promptEnd{err: err, stopped: stopped})
				return PromptEnding{}
			}
			b.promptActive = true
			if tc.interrupted {
				b.noteACPInterruptRequested()
			}
			b.SetStoppedForTest(tc.agentStopped)

			b.finishPromptRequest("session-1", tc.response, tc.err)

			assert.Equal(t, []promptEnd{tc.want}, ends)
			assert.Zero(t, written, "the hook runs before the base writes the end")
		})
	}
}

func TestACPPromptEndedSkipsAResponseOfThePreviousSession(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	b, _ := newACPTurnBase(t, agenttest.NopStdin(&output))
	ends := recordPromptEnds(b)

	b.finishPromptRequest("previous-session", json.RawMessage(`{"stopReason":"end_turn"}`), nil)

	assert.Empty(t, *ends, "the prompt of a replaced session is no prompt of the current one")
}

func TestACPFinishOwnedPromptRequestSerializesPromptEndedWithStoppedAndOwnership(t *testing.T) {
	t.Parallel()

	t.Run("interrupt landing while reader holds sessionUpdates passes stopped=true to PromptEnded", func(t *testing.T) {
		t.Parallel()
		var output bytes.Buffer
		b, sink := newACPTurnBase(t, agenttest.NopStdin(&output))
		b.Mu.Lock()
		b.promptActive = true
		b.Mu.Unlock()
		b.main().handleToolCall(json.RawMessage(`{"toolCallId":"call-race","kind":"execute","title":"Sleep"}`))

		hookEntered := make(chan struct{}, 1)
		var hookCalled, hookStopped, locksReleased bool
		b.hooks.PromptEnded = func(result PromptOutcome) PromptEnding {
			stopped := result.Stopped
			hookCalled = true
			hookStopped = stopped
			if b.sessionUpdates.mu.TryLock() {
				b.sessionUpdates.mu.Unlock()
				if b.turnMu.TryLock() {
					b.turnMu.Unlock()
					if b.Mu.TryLock() {
						b.Mu.Unlock()
						locksReleased = true
					}
				}
			}
			select {
			case hookEntered <- struct{}{}:
			default:
			}
			return PromptEnding{}
		}

		b.sessionUpdates.mu.Lock()
		done := make(chan struct{})
		go func() {
			defer close(done)
			b.finishOwnedPromptRequest("session-1", nil, nil, json.RawMessage(`{"stopReason":"end_turn"}`), nil)
		}()

		// Wait until finishOwnedPromptRequest holds sessionMu.RLock and blocks on sessionUpdates.mu.
		testutil.RequireEventually(t, func() bool {
			if !b.sessionMu.TryLock() {
				return true
			}
			b.sessionMu.Unlock()
			return false
		})
		select {
		case <-hookEntered:
			t.Fatal("PromptEnded must not run while sessionUpdates.mu is held")
		default:
		}
		b.noteACPInterruptRequested()
		b.sessionUpdates.mu.Unlock()
		<-done

		assert.True(t, hookCalled)
		assert.True(t, locksReleased, "PromptEnded must run after releasing sessionUpdates.mu, turnMu, and Mu")
		assert.True(t, hookStopped, "PromptEnded must receive the same locked stopped=true value as the turn drain")
		assert.Equal(t, []agent.MessageCompletion{agent.MessageCompletionInterrupted}, closingRows(sink, "call-race"))
		assert.False(t, b.HasOpenRootTool("call-race"))
	})

	t.Run("prompt drained while reader holds sessionUpdates skips PromptEnded", func(t *testing.T) {
		t.Parallel()
		var output bytes.Buffer
		b, _ := newACPTurnBase(t, agenttest.NopStdin(&output))
		b.Mu.Lock()
		b.promptActive = true
		b.Mu.Unlock()

		hookEntered := make(chan struct{}, 1)
		var hookCalled bool
		b.hooks.PromptEnded = func(PromptOutcome) PromptEnding {
			hookCalled = true
			select {
			case hookEntered <- struct{}{}:
			default:
			}
			return PromptEnding{}
		}

		b.sessionUpdates.mu.Lock()
		done := make(chan struct{})
		go func() {
			defer close(done)
			b.finishOwnedPromptRequest("session-1", nil, nil, json.RawMessage(`{"stopReason":"end_turn"}`), nil)
		}()

		// Wait until finishOwnedPromptRequest holds sessionMu.RLock and blocks on sessionUpdates.mu.
		testutil.RequireEventually(t, func() bool {
			if !b.sessionMu.TryLock() {
				return true
			}
			b.sessionMu.Unlock()
			return false
		})
		select {
		case <-hookEntered:
			t.Fatal("PromptEnded must not run while sessionUpdates.mu is held")
		default:
		}
		b.Mu.Lock()
		b.promptOutputDrained = true
		b.Mu.Unlock()
		b.sessionUpdates.mu.Unlock()
		<-done

		assert.False(t, hookCalled, "PromptEnded must not run when the prompt lost ownership before locking")
	})
}

// The conversation that a resumed session replays before its session/load reply
// is history the Worker already stores as its own transcript rows, so the base
// drops it. Goose, Fast Agent and Dirac all replay inside the load
// handler, before the reply; persisting their replay drew every stored row a
// second time beside the copy the Worker restored.
func TestResumeReplayBeforeTheLoadReplyIsDropped(t *testing.T) {
	t.Parallel()
	peer := &handshakePeer{linesBefore: map[string][]string{
		MethodSessionLoad: {
			string(acptest.Chunk("stored-1", contracts.ACPUpdateUserMessageChunk, "OLDPROMPT")),
			string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "OLD")),
			string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentThoughtChunk, "OLDTHOUGHT")),
		},
		MethodSessionPrompt: {string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "NEW"))},
	}}
	b, sink, session := runHandshakeForTest(t, peer, Hooks{},
		agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("stored-1")},
		SessionConfig{NewMethod: MethodSessionNew, ResumeMethod: MethodSessionLoad},
		func(method string) json.RawMessage {
			switch method {
			case MethodInitialize:
				return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`)
			case MethodSessionPrompt:
				return json.RawMessage(`{"stopReason":"end_turn"}`)
			default:
				return json.RawMessage(`{}`)
			}
		})
	require.Equal(t, "stored-1", session.SessionID)
	// Start drains the handshake buffer after the startup settings apply. The
	// replay below the load reply is gone, so no row holds the old conversation.
	b.finishSessionUpdates()
	assert.Empty(t, sink.Messages(), "the replay a load reply covers persists no row")

	require.NoError(t, agenttest.SendInput(b, "NEXT", nil))
	testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

	messages := sink.Messages()
	assert.Equal(t, []string{"text:NEW"}, assembledTexts(t, messages))
	require.NotEmpty(t, messages)
	assert.True(t, messages[len(messages)-1].TurnEnd, "the turn end follows the new segment alone")
}

// A chunk that arrives after the session/load reply is live output of the
// resumed session, not replay, so it still persists as its own segment even
// though it was buffered while the startup settings applied: an OpenCode or
// Kilo idle stream can run through the rest of the startup.
func TestLiveTextAfterTheLoadReplyIsKept(t *testing.T) {
	t.Parallel()
	peer := &handshakePeer{linesBefore: map[string][]string{
		MethodSessionLoad: {
			string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "OLD")),
		},
		MethodSessionPrompt: {string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "NEW"))},
	}}
	b, sink, session := runHandshakeForTest(t, peer, Hooks{},
		agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("stored-1")},
		SessionConfig{NewMethod: MethodSessionNew, ResumeMethod: MethodSessionLoad},
		func(method string) json.RawMessage {
			switch method {
			case MethodInitialize:
				return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`)
			case MethodSessionPrompt:
				return json.RawMessage(`{"stopReason":"end_turn"}`)
			default:
				return json.RawMessage(`{}`)
			}
		})
	require.Equal(t, "stored-1", session.SessionID)
	// The load reply arrived, so what follows it is conversation of this session.
	b.HandleOutput(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "LATE"))
	b.finishSessionUpdates()
	require.NoError(t, agenttest.SendInput(b, "NEXT", nil))
	testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

	// The turn start stored the live chunk as a segment of its own, the reply
	// stored the new answer, and the replay below the reply stored nothing.
	assert.Equal(t, []string{"text:LATE", "text:NEW"}, assembledTexts(t, sink.Messages()))
}

// bufferedSessionUpdates is the number of session/update notifications that the
// base holds back while startup runs.
func bufferedSessionUpdates(b *Base) int {
	b.sessionUpdates.mu.Lock()
	defer b.sessionUpdates.mu.Unlock()
	return len(b.sessionUpdates.pending)
}

func TestRestartDiscardsLoadReplayBeforeBuffering(t *testing.T) {
	t.Parallel()
	chunk := func(text string) string {
		return string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, text))
	}
	for name, history := range map[string][]string{
		"many":  slices.Repeat([]string{chunk("OLD")}, providerkit.MaxResumeFrames+1),
		"large": slices.Repeat([]string{chunk(strings.Repeat("x", contracts.MaxMessageSize/32))}, 32),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			peer := &handshakePeer{
				linesBefore: map[string][]string{MethodInitialize: {chunk("EARLY")}, MethodSessionLoad: history, MethodSessionPrompt: {chunk("NEW")}},
				linesAfter:  map[string][]string{MethodSessionLoad: {chunk("LIVE")}},
			}
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput("stored-1", "", func(agent.ResumeProof) error {
				return proof.CommitIfPending(func() error { return nil })
			}, nil)
			b, sink, _ := runHandshakeForTest(t, peer, Hooks{},
				agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("stored-1"), ResumeOutput: proof},
				acpDefaultSessionConfig, func(method string) json.RawMessage {
					switch method {
					case MethodInitialize:
						return json.RawMessage(`{"protocolVersion":1}`)
					case MethodSessionPrompt:
						return json.RawMessage(`{"stopReason":"end_turn"}`)
					default:
						return json.RawMessage(`{}`)
					}
				})
			require.True(t, proof.OutputAdmitted())
			// The peer writes LIVE after the load reply. A later reply proves
			// that the reader staged it before the next prompt starts.
			_, err := b.SendRequest("test/barrier", nil, 30*time.Second)
			require.NoError(t, err)
			b.finishSessionUpdates()
			require.NoError(t, agenttest.SendInput(b, "NEXT", nil))
			testutil.RequireEventually(t, func() bool { return !b.PromptActive() })
			assert.Equal(t, []string{"text:LIVE", "text:NEW"}, assembledTexts(t, sink.Messages()))
		})
	}
}

// A chunk that the agent writes right after its session/load reply is live
// output. The reader can buffer it before the handshake goroutine wakes from the
// reply. So the mark that separates the replay from live output cannot wait for
// that goroutine. The trap on the timer of the load request parks the goroutine
// as it leaves the request, with the chunk already buffered. The case with no
// replay puts the live chunk first in the buffer.
func TestLiveTextRightAfterTheLoadReplyIsKept(t *testing.T) {
	t.Parallel()
	for name, replay := range map[string][]string{
		"after a replay":    {string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "OLD"))},
		"after no replay":   nil,
		"after two replays": {string(acptest.Chunk("stored-1", contracts.ACPUpdateUserMessageChunk, "OLDPROMPT")), string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "OLD"))},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			stopTimer := clock.Trap().TimerStop(providerkit.AwaitResponseTimerTag, MethodSessionLoad)
			t.Cleanup(stopTimer.Close)
			peer := &handshakePeer{
				linesBefore: map[string][]string{
					MethodSessionLoad:   replay,
					MethodSessionPrompt: {string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "NEW"))},
				},
				linesAfter: map[string][]string{
					MethodSessionLoad: {string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "LIVE"))},
				},
			}
			rig := newHandshakeRig(t, peer, Hooks{}, clock, func(method string) json.RawMessage {
				switch method {
				case MethodInitialize:
					return json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`)
				case MethodSessionPrompt:
					return json.RawMessage(`{"stopReason":"end_turn"}`)
				default:
					return json.RawMessage(`{}`)
				}
			})
			type handshakeResult struct {
				session *SessionResult
				err     error
			}
			handshook := make(chan handshakeResult, 1)
			go func() {
				session, err := rig.handshake(
					agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("stored-1")},
					SessionConfig{NewMethod: MethodSessionNew, ResumeMethod: MethodSessionLoad})
				handshook <- handshakeResult{session, err}
			}()

			ctx := testutil.DeadlineContext(t)
			parked := stopTimer.MustWait(ctx)
			testutil.RequireEventually(t, func() bool { return bufferedSessionUpdates(rig.base) == len(replay)+1 },
				"the reader buffers the replay and the live chunk while the handshake goroutine waits")
			parked.MustRelease(ctx)
			var result handshakeResult
			select {
			case result = <-handshook:
			case <-ctx.Done():
				require.FailNow(t, "the handshake never ended")
			}
			require.NoError(t, result.err)
			require.Equal(t, "stored-1", result.session.SessionID)

			b := rig.base
			b.finishSessionUpdates()
			require.NoError(t, agenttest.SendInput(b, "NEXT", nil))
			testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

			assert.Equal(t, []string{"text:LIVE", "text:NEW"}, assembledTexts(t, rig.sink.Messages()),
				"the replay below the reply stores nothing, and the chunk after it stores a segment")
		})
	}
}

// session/resume sends no replay, so every conversation update that arrives
// before its reply is live output. OpenCode and Kilo forward the output of each
// client of a session, and an update of such a client can arrive in that window.
// Only session/load has a replay to drop.
func TestUpdatesBeforeTheResumeReplyAreLiveOutput(t *testing.T) {
	t.Parallel()
	peer := &handshakePeer{linesBefore: map[string][]string{
		MethodSessionResume: {
			string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "OTHERCLIENT")),
		},
		MethodSessionPrompt: {string(acptest.Chunk("stored-1", contracts.ACPUpdateAgentMessageChunk, "NEW"))},
	}}
	b, sink, session := runHandshakeForTest(t, peer, Hooks{},
		agent.Options{WorkingDir: "/work", Session: agent.ResumeSession("stored-1")},
		SessionConfig{NewMethod: MethodSessionNew, ResumeMethod: MethodSessionResume},
		func(method string) json.RawMessage {
			switch method {
			case MethodInitialize:
				return json.RawMessage(`{"protocolVersion":1}`)
			case MethodSessionPrompt:
				return json.RawMessage(`{"stopReason":"end_turn"}`)
			default:
				return json.RawMessage(`{}`)
			}
		})
	require.Equal(t, "stored-1", session.SessionID)
	b.finishSessionUpdates()
	require.NoError(t, agenttest.SendInput(b, "NEXT", nil))
	testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

	assert.Equal(t, []string{"text:OTHERCLIENT", "text:NEW"}, assembledTexts(t, sink.Messages()),
		"a resume has no replay, so the update before its reply persists")
}

// A chunk that trails the end of a turn reaches no turn. It is a segment of its
// own, and the next prompt does not start with it. A thought is the same.
func TestPromptDoesNotInheritATrailingSegment(t *testing.T) {
	t.Parallel()
	for name, updateType := range map[string]string{
		"text":    contracts.ACPUpdateAgentMessageChunk,
		"thought": contracts.ACPUpdateAgentThoughtChunk,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := &agenttest.Stdin{}
			b, sink := newACPTurnBase(t, out)
			require.NoError(t, agenttest.SendInput(b, "first", nil))
			b.HandleOutput(acptest.Chunk("session-1", updateType, "FIRST"))
			b.HandleJSONRPCResponseForTest(promptResponse(1))
			testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

			b.HandleOutput(acptest.Chunk("session-1", updateType, "TRAIL"))
			require.NoError(t, agenttest.SendInput(b, "second", nil))
			b.HandleOutput(acptest.Chunk("session-1", updateType, "SECOND"))
			b.HandleJSONRPCResponseForTest(promptResponse(2))
			testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

			prefix := name + ":"
			assert.Equal(t, []string{prefix + "FIRST", prefix + "TRAIL", prefix + "SECOND"}, assembledTexts(t, sink.Messages()))
		})
	}
}

// A tool call that completed while no turn ran already has its row. The next
// turn-end row counts the tools of its own turn only.
func TestPromptDoesNotCountAToolThatCompletedBeforeItStarted(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, sink := newACPTurnBase(t, out)
	b.HandleOutput(toolCallFrame(`{"sessionUpdate":"tool_call","toolCallId":"idle-tool","title":"Read","kind":"read","status":"completed"}`))
	require.Len(t, closingRows(sink, "idle-tool"), 1, "the idle tool call keeps its row")

	require.NoError(t, agenttest.SendInput(b, "next", nil))
	b.HandleOutput(toolCallFrame(`{"sessionUpdate":"tool_call","toolCallId":"turn-tool","title":"Read","kind":"read","status":"completed"}`))
	b.HandleJSONRPCResponseForTest(promptResponse(1))
	testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

	var counts []string
	for _, message := range sink.Messages() {
		if message.TurnEnd {
			counts = append(counts, string(message.Metadata))
		}
	}
	require.Len(t, counts, 1)
	assert.JSONEq(t, `{"`+contracts.MessageMetadataFieldToolUses+`":1}`, counts[0], "the turn counts its own tool call only")
}

// A prompt that starts with nothing buffered writes nothing and reports nothing.
func TestPromptWithNothingBufferedStoresNothingAtItsStart(t *testing.T) {
	t.Parallel()
	out := &agenttest.Stdin{}
	b, sink := newACPTurnBase(t, out)

	require.NoError(t, agenttest.SendInput(b, "hello", nil))

	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.ProgressUpdates())
}

// The reader can hand a chunk to the base while a prompt starts. Each chunk
// lands in at most three segments (before claiming the prompt, between claim
// and stdin dispatch in startInputReply, or in the prompt itself) and never in
// more than one or in none.
func TestPromptStartKeepsEachConcurrentChunkOnce(t *testing.T) {
	t.Parallel()
	const chunks = 200
	out := &agenttest.Stdin{}
	b, sink := newACPTurnBase(t, out)
	streamed := make(chan struct{})
	go func() {
		defer close(streamed)
		for range chunks {
			b.HandleOutput(acptest.Chunk("session-1", contracts.ACPUpdateAgentMessageChunk, "a"))
		}
	}()
	require.NoError(t, agenttest.SendInput(b, "hello", nil))
	<-streamed
	b.HandleJSONRPCResponseForTest(promptResponse(1))
	testutil.RequireEventually(t, func() bool { return !b.PromptActive() })

	texts := assembledTexts(t, sink.Messages())
	require.NotEmpty(t, texts)
	assert.LessOrEqual(t, len(texts), 3, "at most pre-claim, pre-dispatch, and prompt segments")
	stored := ""
	for _, text := range texts {
		segment, isText := strings.CutPrefix(text, "text:")
		require.True(t, isText, text)
		stored += segment
	}
	assert.Equal(t, strings.Repeat("a", chunks), stored, "each chunk is stored exactly once")
}
