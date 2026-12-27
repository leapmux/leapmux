package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSpanInfoRunningStartsAndCloses(t *testing.T) {
	t.Parallel()

	t.Run("regular open with extra opens and deduplication", func(t *testing.T) {
		t.Parallel()
		info := SpanInfo{
			SpanID:  "s1",
			Opening: true,
			ExtraOpens: []SpanOpen{
				{SpanID: "s2"},
				{SpanID: "s1"},
				{SpanID: ""},
			},
			ExtraRunningStarts: []string{"spawn-1", "s2", ""},
		}
		assert.Equal(t, []string{"s1", "s2", "spawn-1"}, info.RunningStarts())
		assert.Empty(t, info.RunningCloses())
		assert.False(t, info.IsZero())
	})

	t.Run("NoSpan subagent spawn tracks start via ExtraRunningStarts and closes via Closing", func(t *testing.T) {
		t.Parallel()
		open := SpanInfo{
			SpanID:             "spawn-1",
			NoSpan:             true,
			ExtraRunningStarts: []string{"spawn-1"},
		}
		assert.Empty(t, open.Transition().Open, "NoSpan spawn opens no rail")
		assert.Equal(t, []string{"spawn-1"}, open.RunningStarts())
		assert.False(t, open.IsZero())

		closeRow := SpanInfo{
			SpanID:  "spawn-1",
			NoSpan:  true,
			Closing: true,
		}
		assert.Empty(t, closeRow.Transition().Close, "NoSpan spawn closes no rail")
		assert.Equal(t, []string{"spawn-1"}, closeRow.RunningCloses())
	})

	t.Run("single-frame opening and closing excludes the same span from RunningStarts", func(t *testing.T) {
		t.Parallel()
		info := SpanInfo{
			SpanID:      "instant-1",
			Opening:     true,
			Closing:     true,
			ExtraOpens:  []SpanOpen{{SpanID: "still-open"}, {SpanID: "also-closed"}},
			ExtraCloses: []string{"also-closed"},
		}
		assert.Equal(t, []string{"instant-1", "also-closed"}, info.RunningCloses())
		assert.Equal(t, []string{"still-open"}, info.RunningStarts())
	})

	t.Run("Clone copies ExtraRunningStarts independently", func(t *testing.T) {
		t.Parallel()
		orig := SpanInfo{ExtraRunningStarts: []string{"a", "b"}}
		cloned := orig.Clone()
		cloned.ExtraRunningStarts[0] = "mutated"
		assert.Equal(t, []string{"a", "b"}, orig.ExtraRunningStarts)
	})
}
