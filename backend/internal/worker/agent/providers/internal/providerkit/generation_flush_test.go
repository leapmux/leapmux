package providerkit

import (
	"errors"
	"reflect"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type generationFlushSink struct {
	agent.TranscriptServices
	rows       []agent.MessageContent
	progress   []agent.ProgressUpdate
	failAt     int
	onProgress func()
	onCapture  func()
}

func (s *generationFlushSink) CaptureMessage(content agent.MessageContent, _ agent.SpanInfo) agent.MessageContent {
	if s.onCapture != nil {
		s.onCapture()
	}
	return content.Clone()
}

func (s *generationFlushSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if source != leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT || !reflect.DeepEqual(span, agent.SpanInfo{}) {
		return errors.New("invalid generation row")
	}
	if s.failAt > 0 && len(s.rows)+1 == s.failAt {
		return errors.New("write failed")
	}
	s.rows = append(s.rows, content)
	return nil
}

func (s *generationFlushSink) ReportProgress(update agent.ProgressUpdate) {
	s.progress = append(s.progress, update)
	if s.onProgress != nil {
		s.onProgress()
	}
}

func TestPersistGenerationScopesWritesInOrderAndCompletesProgress(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	buffer.Append("first", agent.AssembledMessageKindText, "one", JoinVerbatim)
	buffer.Append("second", agent.AssembledMessageKindReasoning, "two", JoinVerbatim)
	sink := &generationFlushSink{}
	require.NoError(t, PersistGenerationScopes(&buffer, sink, []string{"second", "first", "missing"}, agent.MessageCompletionInterrupted, false))
	require.Len(t, sink.rows, 2)
	assert.Equal(t, "two", StringField(sink.rows[0].Original, "text"))
	assert.Equal(t, "reasoning", StringField(sink.rows[0].Original, "kind"))
	assert.Equal(t, "one", StringField(sink.rows[1].Original, "text"))
	assert.Equal(t, "interrupted", StringField(sink.rows[1].Original, "completion"))
	assert.Equal(t, []agent.ProgressUpdate{agent.CompleteModelProgress("second"), agent.CompleteModelProgress("first"), agent.CompleteModelProgress("missing")}, sink.progress)
	assert.Empty(t, buffer.ScopeIDs())
}

func TestPersistGenerationScopesStopsAtFirstFailedWriteAndStillCompletesProgress(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	for _, scope := range []string{"first", "second", "third"} {
		buffer.Append(scope, agent.AssembledMessageKindText, scope, JoinVerbatim)
	}
	sink := &generationFlushSink{failAt: 2}
	require.ErrorContains(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false), `scope "second"`)
	require.Len(t, sink.rows, 1)
	assert.Equal(t, "first", StringField(sink.rows[0].Original, "text"))
	assert.Empty(t, buffer.ScopeIDs())
	assert.True(t, buffer.HasPendingWrites())
	assert.Equal(t, []agent.ProgressUpdate{agent.CompleteModelProgress("first"), agent.CompleteModelProgress("second"), agent.CompleteModelProgress("third")}, sink.progress)
	sink.failAt = 0
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	require.Len(t, sink.rows, 3)
	assert.Equal(t, "second", StringField(sink.rows[1].Original, "text"))
	assert.Equal(t, "third", StringField(sink.rows[2].Original, "text"))
}

func TestPersistGenerationScopesDiscardResetsProgressAndKeepsUnlistedScopes(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	buffer.Append("drop", agent.AssembledMessageKindText, "discard", JoinVerbatim)
	buffer.Append("keep", agent.AssembledMessageKindText, "retain", JoinVerbatim)
	sink := &generationFlushSink{}
	require.NoError(t, PersistGenerationScopes(&buffer, sink, []string{"drop"}, agent.MessageCompletionComplete, true))
	assert.Empty(t, sink.rows)
	assert.Equal(t, []string{"keep"}, buffer.ScopeIDs())
	assert.Equal(t, []agent.ProgressUpdate{agent.ResetModelScopeProgress("drop")}, sink.progress)
}

func TestFlushGenerationDiscardKeepsASegmentAppendedDuringTheDiscard(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	buffer.Append("old", agent.AssembledMessageKindText, "old", JoinVerbatim)
	sink := &generationFlushSink{onProgress: func() {
		buffer.Append("new", agent.AssembledMessageKindText, "new", JoinVerbatim)
	}}
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, true))
	assert.Equal(t, []string{"new"}, buffer.ScopeIDs())
	assert.Empty(t, sink.rows)
}

func TestFlushGenerationEmptyBufferWritesNothing(t *testing.T) {
	t.Parallel()
	for _, discarding := range []bool{false, true} {
		var buffer GenerationBuffer
		sink := &generationFlushSink{}
		require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, discarding))
		assert.Empty(t, sink.rows)
		assert.Empty(t, sink.progress)
	}
}

func TestFlushGenerationKeepsTheOriginalSessionAcrossAFailedWrite(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	sink := &agenttest.Sink{PersistErr: assert.AnError}
	sink.UpdateSessionID("old-session")
	buffer.Append("a", agent.AssembledMessageKindText, "earlier", JoinVerbatim)
	buffer.Append("b", agent.AssembledMessageKindText, "also earlier", JoinVerbatim)
	require.ErrorIs(t, FlushGeneration(&buffer, sink, agent.MessageCompletionInterrupted, false), assert.AnError)
	sink.UpdateSessionID("new-session")
	sink.PersistErr = nil
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	messages := sink.Messages()
	require.Len(t, messages, 3)
	for _, message := range messages {
		assert.Equal(t, "old-session", message.AgentSessionID)
	}
}

func TestFlushGenerationReservesTheBatchBeforeAReentrantNativeCapture(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	buffer.Append("a", agent.AssembledMessageKindText, "earlier", JoinVerbatim)
	buffer.Append("b", agent.AssembledMessageKindText, "second", JoinVerbatim)
	sink := &generationFlushSink{}
	sink.onCapture = func() {
		sink.onCapture = nil
		writer := agent.OrderedTranscript(buffer.OutputQueue(), sink)
		err := writer.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"text":"later"}`)}, agent.SpanInfo{})
		assert.True(t, agent.OutputRetained(err))
	}
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	require.Len(t, sink.rows, 3)
	assert.Equal(t, "earlier", StringField(sink.rows[0].Original, "text"))
	assert.Equal(t, "second", StringField(sink.rows[1].Original, "text"))
	assert.Equal(t, "later", StringField(sink.rows[2].Original, "text"))
}

func TestFlushGenerationSubmitsEveryScopeBeforeLaterNativeRows(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	var queue agent.OutputQueue
	raw := &agenttest.Sink{PersistErr: assert.AnError}
	sink := agent.NewOrderedProviderServices(&queue, agent.NewProviderServices(raw))
	buffer.Append("first", agent.AssembledMessageKindText, "first", JoinVerbatim)
	buffer.Append("second", agent.AssembledMessageKindText, "second", JoinVerbatim)
	require.Error(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	raw.PersistErr = nil
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"text":"native"}`)}, agent.SpanInfo{}))
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	messages := raw.Messages()
	require.Len(t, messages, 4)
	assert.Equal(t, "first", StringField(messages[1].Content, "text"))
	assert.Equal(t, "second", StringField(messages[2].Content, "text"))
	assert.Equal(t, "native", StringField(messages[3].Content, "text"))
}

type forwardingGenerationSink struct {
	agent.ProviderServices
	writes int
}

func (sink *forwardingGenerationSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	sink.writes++
	return sink.ProviderServices.PersistMessage(source, content, span)
}

func TestFlushGenerationKeepsAnOuterDecoratorWithoutEnqueueingAgain(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	raw := &agenttest.Sink{}
	sink := &forwardingGenerationSink{ProviderServices: agent.NewModelProgressResetSink(agent.NewProviderServices(raw))}
	buffer.Append("a", agent.AssembledMessageKindText, "first", JoinVerbatim)
	buffer.Append("b", agent.AssembledMessageKindText, "second", JoinVerbatim)
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	require.Len(t, raw.Messages(), 2)
	assert.Equal(t, 2, sink.writes)
	assert.False(t, buffer.OutputQueue().HasPending())
}

type generationSessionReplacingSink struct{ *agenttest.Sink }

func (sink generationSessionReplacingSink) PersistMessage(leapmuxv1.MessageSource, agent.MessageContent, agent.SpanInfo) error {
	sink.UpdateSessionID("new")
	sink.ReportProgress(agent.ModelTextProgress("same-scope", "new session text"))
	return assert.AnError
}

func TestFlushGenerationDoesNotCompleteAReplacementSessionsScope(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	raw := &agenttest.Sink{}
	raw.UpdateSessionID("old")
	sink := generationSessionReplacingSink{Sink: raw}
	buffer.Append("same-scope", agent.AssembledMessageKindText, "old session text", JoinVerbatim)
	require.ErrorIs(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false), assert.AnError)
	assert.Equal(t, []agent.ProgressUpdate{agent.ModelTextProgress("same-scope", "new session text")}, raw.ProgressUpdates())
}

type rejectingGenerationReservation struct {
	agent.ProviderServices
	refusal error
}

func (sink *rejectingGenerationReservation) ReserveTranscriptOutput(queue *agent.OutputQueue, writes ...agent.OutputWrite) ([]*agent.OutputTicket, error) {
	if sink.refusal != nil {
		return nil, sink.refusal
	}
	return sink.ProviderServices.ReserveTranscriptOutput(queue, writes...)
}

func TestGenerationReservationUsesTheSameWriterAsItsCapturedDestination(t *testing.T) {
	t.Parallel()
	raw := &agenttest.Sink{}
	refusal := errors.New("the old destination retired")
	old := &rejectingGenerationReservation{ProviderServices: agent.NewProviderServices(raw), refusal: refusal}
	newer := agent.NewProviderServices(raw)
	var buffer GenerationBuffer
	buffer.Append("scope", agent.AssembledMessageKindText, "kept", JoinVerbatim)
	buffer.bindOutput(old)
	buffer.bindOutput(newer)
	destination := generationDestination{writer: old}
	_, err := buffer.persistScopes([]string{"scope"}, agent.MessageCompletionComplete, destination.prepare, old)
	require.ErrorIs(t, err, refusal)
	assert.Empty(t, raw.Messages())
	_, text, exists := buffer.ScopeSnapshot("scope")
	assert.True(t, exists)
	assert.Equal(t, "kept", text)
	assert.False(t, buffer.OutputQueue().HasPending())
}

func TestGenerationRetryDoesNotRequireFreshAdmission(t *testing.T) {
	t.Parallel()
	raw := &agenttest.Sink{PersistErr: errors.New("storage unavailable")}
	sink := &rejectingGenerationReservation{ProviderServices: agent.NewProviderServices(raw)}
	var buffer GenerationBuffer
	buffer.AppendForNativeTurn("scope", agent.AssembledMessageKindText, "kept", JoinVerbatim, NativeTurnRef{SessionID: "original-session", TurnID: "original-turn"})
	require.True(t, agent.OutputRetained(FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false)))
	attempt := raw.Messages()
	require.Len(t, attempt, 1)
	require.False(t, attempt[0].Stored())
	raw.PersistErr = nil
	sink.refusal = errors.New("fresh admission closed")
	require.NoError(t, FlushGeneration(&buffer, sink, agent.MessageCompletionComplete, false))
	messages := raw.Messages()
	require.Len(t, messages, 2)
	assert.True(t, messages[1].Stored())
	assert.Equal(t, "original-session", messages[1].AgentSessionID)
	assert.Equal(t, "original-turn", messages[1].NativeTurnID)
	assert.False(t, buffer.OutputQueue().HasPending())
	assert.False(t, buffer.HasPendingWrites())
}

func TestGenerationKeepsOnlyNativeTurnIdentityThatEveryFragmentProves(t *testing.T) {
	t.Parallel()
	var source, destination GenerationBuffer
	const text = agent.AssembledMessageKindText
	source.AppendForNativeTurn("confirmed", text, "one", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: "turn"})
	source.AppendForNativeTurn("confirmed", text, " two", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: "turn"})
	source.AppendForNativeTurn("mixed", text, "one", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: "turn"})
	source.AppendForNativeTurn("mixed", text, " two", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: "other-turn"})
	source.AppendForNativeTurn("mixed", text, " three", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: "other-turn"})
	source.AppendForNativeTurn("missing", text, "one", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: "turn"})
	source.AppendForNativeTurn("missing", text, " two", JoinVerbatim, NativeTurnRef{SessionID: "session", TurnID: ""})
	source.MoveAllTo(&destination)
	sink := &generationFlushSink{}
	require.NoError(t, FlushGeneration(&destination, sink, agent.MessageCompletionInterrupted, false))
	require.Len(t, sink.rows, 3)
	assert.Equal(t, "session", sink.rows[0].AgentSessionID)
	assert.Equal(t, "turn", sink.rows[0].NativeTurnID)
	assert.Empty(t, sink.rows[1].NativeTurnID)
	assert.Empty(t, sink.rows[2].NativeTurnID)
	assert.Contains(t, string(sink.rows[1].Original), "one two three")
	assert.Contains(t, string(sink.rows[2].Original), "one two")
}

func TestGenerationPrepareClearsStaleNativeInputIDAndMixedTurnMetadata(t *testing.T) {
	t.Parallel()
	var buffer GenerationBuffer
	const text = agent.AssembledMessageKindText
	buffer.AppendForNativeTurn("mixed", text, "one", JoinVerbatim, NativeTurnRef{SessionID: "s1", TurnID: "turn-1"})
	buffer.AppendForNativeTurn("mixed", text, " two", JoinVerbatim, NativeTurnRef{SessionID: "s1", TurnID: "turn-2"})
	buffer.AppendForNativeTurn("earlier-turn", text, "old", JoinVerbatim, NativeTurnRef{SessionID: "s1", TurnID: "turn-1"})
	buffer.AppendForNativeTurn("same-turn", text, "cur", JoinVerbatim, NativeTurnRef{SessionID: "s1", TurnID: "turn-2"})
	buffer.Append("unassigned", text, "plain", JoinVerbatim)

	sink := &generationFlushSink{}
	template := agent.MessageContent{
		AgentSessionID: "s1",
		NativeTurnID:   "turn-2",
		NativeInputID:  "input-2",
	}
	require.NoError(t, buffer.PersistAllTo(agent.MessageCompletionComplete, sink, template, agent.SpanInfo{}))
	require.Len(t, sink.rows, 4)

	// mixed-turn segment must clear both NativeTurnID and NativeInputID rather than inheriting template's turn-2/input-2.
	assert.Equal(t, "s1", sink.rows[0].AgentSessionID)
	assert.Empty(t, sink.rows[0].NativeTurnID)
	assert.Empty(t, sink.rows[0].NativeInputID)

	// earlier-turn segment must override NativeTurnID to turn-1 and clear stale NativeInputID from turn-2.
	assert.Equal(t, "s1", sink.rows[1].AgentSessionID)
	assert.Equal(t, "turn-1", sink.rows[1].NativeTurnID)
	assert.Empty(t, sink.rows[1].NativeInputID)

	// same-turn segment keeps template's NativeTurnID and NativeInputID.
	assert.Equal(t, "s1", sink.rows[2].AgentSessionID)
	assert.Equal(t, "turn-2", sink.rows[2].NativeTurnID)
	assert.Equal(t, "input-2", sink.rows[2].NativeInputID)

	// plain Append segment (no native turn attached) inherits template metadata unchanged.
	assert.Equal(t, "s1", sink.rows[3].AgentSessionID)
	assert.Equal(t, "turn-2", sink.rows[3].NativeTurnID)
	assert.Equal(t, "input-2", sink.rows[3].NativeInputID)
}

func (s *generationFlushSink) ReserveTranscriptOutput(queue *agent.OutputQueue, writes ...agent.OutputWrite) ([]*agent.OutputTicket, error) {
	return queue.Append(writes...), nil
}
func (s *generationFlushSink) ValidateTranscriptOutput(ticket *agent.OutputTicket) error {
	return agent.ValidateTranscriptOutputTicket(ticket)
}
