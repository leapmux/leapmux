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
				{SpanID: "spawn-1", NoSpan: true},
				{SpanID: "s2", NoSpan: true},
				{SpanID: ""},
			},
		}
		assert.Equal(t, []string{"s1", "s2", "spawn-1"}, info.RunningStarts())
		assert.Empty(t, info.RunningCloses())
		assert.Len(t, info.Transition().Open, 3)
		assert.False(t, info.IsZero())
	})

	t.Run("NoSpan subagent spawn tracks start via Opening and closes via Closing", func(t *testing.T) {
		t.Parallel()
		open := SpanInfo{
			SpanID:  "spawn-1",
			Opening: true,
			NoSpan:  true,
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
		closes := info.RunningCloses()
		assert.Equal(t, []string{"instant-1", "also-closed"}, closes)
		assert.Equal(t, []string{"still-open"}, info.RunningStarts())
		assert.Equal(t, []string{"still-open"}, info.RunningStartsExcluding(closes))
	})

	t.Run("Clone copies ExtraOpens and ExtraCloses independently", func(t *testing.T) {
		t.Parallel()
		orig := SpanInfo{
			ExtraOpens:  []SpanOpen{{SpanID: "a", NoSpan: true}},
			ExtraCloses: []string{"b"},
		}
		cloned := orig.Clone()
		cloned.ExtraOpens[0].SpanID = "mutated"
		cloned.ExtraCloses[0] = "mutated"
		assert.Equal(t, "a", orig.ExtraOpens[0].SpanID)
		assert.Equal(t, "b", orig.ExtraCloses[0])
	})
}
