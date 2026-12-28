package providerkit

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// OpenToolSpan holds the order every provider's tool call needs: reserve before
// the persist, persist before the open, record the type either way. Each
// provider still decides `spawns` from its own wire shape.
func TestOpenToolSpan_OrdinaryToolReservesPersistsAndOpens(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	require.NoError(t, OpenToolSpan(sink, agent.MessageContent{Original: []byte(`{"type":"tool_call"}`)}, "tc-read", "read", false))

	assert.Equal(t, []string{"tc-read"}, sink.ReservedColorSpans())
	open := sink.OpenSpans()
	require.Len(t, open, 1)
	assert.Equal(t, "tc-read", open[0].SpanID)
	assert.Empty(t, open[0].ParentSpanID, "the root helper uses no parent")
	assert.Equal(t, "read", sink.GetSpanType("tc-read"))

	// The row persisted BEFORE its own span opened, so it draws no rail of its
	// own. Reversing the two would give every tool call a self-connector.
	msgs := sink.Messages()
	require.Len(t, msgs, 1)
	assert.Empty(t, msgs[0].SpansOpenAtPersist)
	assert.Equal(t, "tc-read", msgs[0].SpanID)
}

// A spawn reserves nothing and opens nothing, and still records its type.
func TestOpenToolSpan_SpawnOpensNothingButRecordsItsType(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	require.NoError(t, OpenToolSpan(sink, agent.MessageContent{Original: []byte(`{"type":"tool_call"}`)}, "tc-spawn", "Agent", true))

	assert.Empty(t, sink.ReservedColorSpans(), "a spawn blocks no color")
	assert.Empty(t, sink.OpenSpans(), "and draws no rail")
	assert.Equal(t, "Agent", sink.GetSpanType("tc-spawn"),
		"the closing message still reads the type back")

	msgs := sink.Messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, "tc-spawn", msgs[0].SpanID, "the row still carries the span id")
	assert.True(t, msgs[0].Opening, "the spawn marks Opening alongside NoSpan so elapsed time tracks it")
	assert.True(t, msgs[0].NoSpan, "the spawn marks NoSpan so SpanTracker opens no rail")
}

// A spawn takes no column, so a tool that starts next sits where the spawn
// would have been rather than one column right of it.
func TestOpenToolSpan_ASpawnLeavesTheNextToolAtTheSameDepth(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	require.NoError(t, OpenToolSpan(sink, agent.MessageContent{Original: []byte(`{}`)}, "tc-spawn", "Agent", true))
	require.NoError(t, OpenToolSpan(sink, agent.MessageContent{Original: []byte(`{}`)}, "tc-read", "read", false))

	msgs := sink.Messages()
	require.Len(t, msgs, 2)
	assert.Empty(t, msgs[1].SpansOpenAtPersist, "the spawn contributes no rail to draw")
}

// A duplicate IdempotencyKey or failed persist must not open or resurrect a span.
func TestOpenToolSpan_DuplicateIdempotencyKeyAndFailedPersistDoNotOpenSpan(t *testing.T) {
	t.Parallel()

	t.Run("duplicate idempotency key does not reopen closed span", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		sink.UpdateSessionID("s1")
		content := agent.MessageContent{Original: []byte(`{"tool":"open"}`), IdempotencyKey: "k-1"}
		require.NoError(t, OpenToolSpan(sink, content, "tc-dup", "read", false))
		sink.CloseSpan("tc-dup")

		// Replaying the same IdempotencyKey inserts no row and must not reopen tc-dup.
		require.NoError(t, OpenToolSpan(sink, content, "tc-dup", "read", false))
		assert.Equal(t, []agenttest.SpanOpen{{SpanID: "tc-dup"}}, sink.OpenSpans(),
			"duplicate IdempotencyKey must not open a second span")
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":true}`)}, agent.SpanInfo{}))
		msgs := sink.Messages()
		assert.Empty(t, msgs[len(msgs)-1].SpansOpenAtPersist, "duplicate IdempotencyKey must not resurrect closed span in SpanTracker")
	})

	t.Run("failed persist returns error without opening span", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{PersistErr: assert.AnError}
		err := OpenToolSpan(sink, agent.MessageContent{Original: []byte(`{}`)}, "tc-read", "read", false)

		require.ErrorIs(t, err, assert.AnError)
		assert.Empty(t, sink.OpenSpans(), "failed persist must not open a span")
		sink.PersistErr = nil
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":true}`)}, agent.SpanInfo{}))
		msgs := sink.Messages()
		assert.Empty(t, msgs[len(msgs)-1].SpansOpenAtPersist, "failed persist must leave SpanTracker clean")
	})
}

func TestOpenToolSpanWithParentKeepsTheParentAndWriteOrder(t *testing.T) {
	t.Parallel()
	for _, writeFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "stored", true: "failed write"}[writeFails], func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			sink.OpenSpan("parent", "")
			if writeFails {
				sink.PersistErr = assert.AnError
			}
			err := OpenToolSpanWithParent(sink, agent.MessageContent{Original: []byte(`{}`)}, "child", "read", "parent", false)
			if writeFails {
				require.ErrorIs(t, err, assert.AnError)
				assert.Equal(t, []agenttest.SpanOpen{{SpanID: "parent", ParentSpanID: ""}}, sink.OpenSpans())
			} else {
				require.NoError(t, err)
				require.Len(t, sink.Messages(), 1)
				assert.Equal(t, "parent", sink.Messages()[0].ParentSpanID)
				assert.Equal(t, []agenttest.SpanOpen{{SpanID: "parent", ParentSpanID: ""}}, sink.Messages()[0].SpansOpenAtPersist)
				assert.Equal(t, []agenttest.SpanOpen{{SpanID: "parent", ParentSpanID: ""}, {SpanID: "child", ParentSpanID: "parent"}}, sink.OpenSpans())
			}
			assert.Equal(t, "read", sink.GetSpanType("child"))
		})
	}
}
