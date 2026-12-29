package acp

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type acpLifecycleGate struct {
	entered, release         chan struct{}
	enteredOnce, releaseOnce sync.Once
}

func newACPLifecycleGate(t *testing.T) *acpLifecycleGate {
	t.Helper()
	gate := &acpLifecycleGate{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(gate.open)
	return gate
}
func (gate *acpLifecycleGate) pause() {
	gate.enteredOnce.Do(func() { close(gate.entered); <-gate.release })
}
func (gate *acpLifecycleGate) open() { gate.releaseOnce.Do(func() { close(gate.release) }) }
func waitACPLifecycleSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal(description)
	}
}

type acpLifecycleGateSink struct {
	agent.ProviderServices
	resetGate, endGate, messageGate *acpLifecycleGate
	needle                          []byte
}

func (sink *acpLifecycleGateSink) ResetSpans() {
	if sink.resetGate != nil {
		sink.resetGate.pause()
	}
	sink.ProviderServices.ResetSpans()
}
func (sink *acpLifecycleGateSink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	err := sink.ProviderServices.PersistTurnEnd(content, span)
	if err == nil && sink.endGate != nil {
		sink.endGate.pause()
	}
	return err
}
func (sink *acpLifecycleGateSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	err := sink.ProviderServices.PersistMessage(source, content, span)
	if err == nil && sink.messageGate != nil && bytes.Contains(content.Original, sink.needle) {
		sink.messageGate.pause()
	}
	return err
}

func TestPromptSpanResetCannotEraseANativeTurnThatStartsConcurrently(t *testing.T) {
	b, sink := newACPTurnBase(t, &agenttest.Stdin{})
	gate := newACPLifecycleGate(t)
	b.sink = &acpLifecycleGateSink{ProviderServices: agent.NewProviderServices(sink), resetGate: gate}
	b.promptActive = true
	b.interruptRequested = true
	ended := make(chan struct{})
	go func() { defer close(ended); b.persistFinishedTurn(json.RawMessage(`{"stopReason":"cancelled"}`)) }()
	waitACPLifecycleSignal(t, gate.entered, "the old divider did not reach its span reset")
	startNative := func() bool {
		ok := b.BeginAgentTurn()
		if ok {
			b.HandleOutput(toolCallFrame(`{"sessionUpdate":"tool_call","toolCallId":"native-new-tool","title":"Read","kind":"read","status":"pending"}`))
		}
		return ok
	}
	if b.turnMu.TryLock() {
		// The old implementation permits a complete new opener inside its reset.
		b.turnMu.Unlock()
		require.True(t, startNative())
		gate.open()
	} else {
		started := make(chan bool, 1)
		go func() { started <- startNative() }()
		gate.open()
		require.True(t, <-started)
	}
	waitACPLifecycleSignal(t, ended, "the old divider did not finish")
	assert.Equal(t, "read", sink.GetSpanType("native-new-tool"))
}

func TestNativeTurnStartingAfterDetachmentKeepsItsOwnOutput(t *testing.T) {
	for _, withDivider := range []bool{false, true} {
		t.Run(map[bool]string{false: "without divider", true: "with divider"}[withDivider], func(t *testing.T) {
			b, sink := newACPTurnBase(t, &agenttest.Stdin{})
			gate := newACPLifecycleGate(t)
			b.sink = &acpLifecycleGateSink{ProviderServices: agent.NewProviderServices(sink), messageGate: gate, needle: []byte("OLD-NATIVE-TEXT")}
			require.True(t, b.BeginAgentTurn())
			b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "OLD-NATIVE-TEXT"))
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				if withDivider {
					b.EndAgentTurn(json.RawMessage(agentTurnEndFrame))
				} else {
					b.EndAgentTurnWithoutRow()
				}
			}()
			waitACPLifecycleSignal(t, gate.entered, "the old native end did not detach its output")
			require.True(t, b.BeginAgentTurn())
			b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "NEW-NATIVE-TEXT"))
			gate.open()
			waitACPLifecycleSignal(t, ended, "the old native end did not finish")
			require.True(t, b.AgentTurnActive())
			b.EndAgentTurn(json.RawMessage(agentTurnEndFrame))
			assert.Equal(t, []string{"text:OLD-NATIVE-TEXT", "text:NEW-NATIVE-TEXT"}, assembledTexts(t, sink.Messages()))
			b.turnMu.Lock()
			remaining := b.turnAssistantText.String()
			b.turnMu.Unlock()
			assert.Empty(t, remaining)
		})
	}
}

func TestNativeEndCannotClearTheReplacementSessionsTurn(t *testing.T) {
	a, sink, _ := newRetiringTestAgent(t)
	gate := newACPLifecycleGate(t)
	a.sink = &acpLifecycleGateSink{ProviderServices: agent.NewProviderServices(sink), endGate: gate}
	require.True(t, a.BeginAgentTurn())
	ended := make(chan struct{})
	go func() { defer close(ended); a.EndAgentTurn(json.RawMessage(agentTurnEndFrame)) }()
	waitACPLifecycleSignal(t, gate.entered, "the old native end did not persist")
	sessionID, err := a.ClearContext("")
	require.NoError(t, err)
	require.Equal(t, "session-2", sessionID)
	require.True(t, a.BeginAgentTurn())
	a.HandleOutput([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-2","update":{"sessionUpdate":"tool_call","toolCallId":"replacement-tool","title":"Read","kind":"read","status":"pending"}}}`))
	gate.open()
	waitACPLifecycleSignal(t, ended, "the old native end did not finish")
	assert.Equal(t, "session-2", a.CurrentSessionID())
	assert.True(t, a.PromptActive())
	assert.True(t, a.AgentTurnActive())
	assert.Equal(t, "read", sink.GetSpanType("replacement-tool"))
}

func TestNativeEndCapturesCleanupBeforeTheSessionCanChange(t *testing.T) {
	a, sink, _ := newRetiringTestAgent(t)
	gate := newACPLifecycleGate(t)
	a.sink = &acpLifecycleGateSink{ProviderServices: agent.NewProviderServices(sink), endGate: gate}
	var mu sync.Mutex
	var captured []string
	a.hooks.CaptureTurnOutputCleanup = func() func() {
		sessionID := a.sessionID
		mu.Lock()
		captured = append(captured, sessionID)
		mu.Unlock()
		return func() {}
	}
	require.True(t, a.BeginAgentTurn())
	ended := make(chan struct{})
	go func() { defer close(ended); a.EndAgentTurn(json.RawMessage(agentTurnEndFrame)) }()
	waitACPLifecycleSignal(t, gate.entered, "the native end did not reach persistence")
	_, err := a.ClearContext("")
	require.NoError(t, err)
	require.True(t, a.BeginAgentTurn())
	gate.open()
	waitACPLifecycleSignal(t, ended, "the old native end did not finish")
	mu.Lock()
	actual := append([]string(nil), captured...)
	mu.Unlock()
	assert.NotEmpty(t, actual)
	for _, sessionID := range actual {
		assert.Equal(t, "session-1", sessionID)
	}
}

func TestReplyReconciliationRunsBetweenTextAndTurnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, sink := newACPTurnBase(t, &agenttest.Stdin{})
		queue := &agent.OutputQueue{}
		b.sink = agent.NewOrderedProviderServices(queue, agent.NewProviderServices(sink))
		hold := make(chan struct{})
		queue.Append(agent.OutputWrite{Label: "hold the output queue", Run: func() error {
			<-hold
			return nil
		}})
		flushed := make(chan error, 1)
		go func() { flushed <- queue.Flush() }()
		synctest.Wait()
		calls := 0
		b.hooks.CaptureReplyReconciliation = func() func(agent.MessageCompletion, bool) error {
			return func(agent.MessageCompletion, bool) error {
				calls++
				assert.Equal(t, []string{"text:Final answer."}, assembledTexts(t, sink.Messages()))
				assert.Empty(t, turnEndContents(sink))
				return nil
			}
		}
		require.True(t, b.BeginAgentTurn())
		b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Final answer."))
		b.EndAgentTurn(json.RawMessage(agentTurnEndFrame))
		assert.Empty(t, sink.Messages(), "the pending write retains queue order")
		close(hold)
		require.NoError(t, <-flushed)
		assert.Equal(t, 1, calls)
		require.Len(t, turnEndContents(sink), 1)
	})
}

type noopRootTranscriptCapture struct {
	spans agent.SpanServices
}

func (noopRootTranscriptCapture) Writer() agent.TranscriptServices {
	return agent.NewProviderServices(&agenttest.Sink{})
}
func (c noopRootTranscriptCapture) Spans() agent.SpanServices { return c.spans }
func (noopRootTranscriptCapture) Complete()                   {}

type noopSpanServices struct{}

func (noopSpanServices) OpenSpan(string, string)               {}
func (noopSpanServices) CloseSpan(string)                      {}
func (noopSpanServices) ReleaseSpanRail(string)                {}
func (noopSpanServices) ResetSpans()                           {}
func (noopSpanServices) SetSpanType(string, string)            {}
func (noopSpanServices) GetSpanType(string) string             { return "" }
func (noopSpanServices) ReserveSpanColor(string, string) int32 { return 0 }

func TestDeepReviewACPBufferingRegressions(t *testing.T) {
	t.Parallel()

	t.Run("admission.spans uses custom SpanServices when provided and falls back when nil", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		custom := noopSpanServices{}
		withCustom := &acpTranscriptAdmission{capture: noopRootTranscriptCapture{spans: custom}}
		assert.Equal(t, custom, withCustom.spans(sink))
		assert.True(t, withCustom.usesCustomSpans())

		withFallback := &acpTranscriptAdmission{capture: noopRootTranscriptCapture{}}
		assert.Equal(t, sink, withFallback.spans(sink))
		assert.False(t, withFallback.usesCustomSpans())
	})

	t.Run("buffered spawn update with custom Spans does not consume markSpanReleased before live update", func(t *testing.T) {
		t.Parallel()
		b, sink := newACPTurnBase(t, &agenttest.Stdin{})
		b.hooks.SubagentFromToolCallUpdate = func(tcu ToolCallUpdateEnvelope) *SubagentObservation {
			if tcu.ToolCallID == "late-spawn" {
				return &SubagentObservation{RowKey: "child-1", Title: "child", RegistryOnly: true, Spawns: true}
			}
			return nil
		}
		sink.OpenSpan("late-spawn", "")
		conv := b.main()
		target := &acpTranscriptTarget{done: make(chan struct{}), transcript: &stubBufferedRootTranscript{spans: noopSpanServices{}}}
		conv.out.rememberIncompleteTool("late-spawn", map[string]json.RawMessage{"toolCallId": json.RawMessage(`"late-spawn"`)}, json.RawMessage(`{"toolCallId":"late-spawn"}`), target)

		update := json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"late-spawn","status":"in_progress"}`)
		conv.handleToolCallUpdate(update)
		assert.Empty(t, sink.ClosedSpans(), "buffered spawn update with custom spans must not touch live tracker")

		// Now switch the tool's target to live (unbuffered) and send another in-progress spawn update: it must still close the live span.
		conv.out.turnMu.Lock()
		conv.out.toolUpdateState["late-spawn"].target = nil
		conv.out.turnMu.Unlock()
		conv.handleToolCallUpdate(update)
		assert.Equal(t, []string{"late-spawn"}, sink.ClosedSpans(), "live spawn update after buffered one must still close the span")
	})
}

type stubBufferedRootTranscript struct {
	spans agent.SpanServices
}

func (*stubBufferedRootTranscript) Prepare() error                       { return nil }
func (*stubBufferedRootTranscript) PrepareInput([]json.RawMessage) error { return nil }
func (s *stubBufferedRootTranscript) Reserve() RootTranscriptCapture {
	return noopRootTranscriptCapture{spans: s.spans}
}
func (*stubBufferedRootTranscript) Finish(RootTranscriptCompletion) error { return nil }
