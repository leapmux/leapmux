package spantrack

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func assertCall(t *testing.T, tracker *SpanTracker, id string, wantSeq int64, wantRuns bool, message string) {
	t.Helper()
	call := tracker.RunningCall(id)
	assert.Equal(t, wantRuns, call != nil, message)
	assert.Equal(t, wantSeq, call.Row(), message)
}

func TestSpanTracker_RunningCall(t *testing.T) {
	t.Parallel()
	tracker := &SpanTracker{}
	assertCall(t, tracker, "c1", 0, false, "no call started")

	first := tracker.BeginCall("c1")
	assertCall(t, tracker, "c1", 0, true, "the row is not stored yet")
	first.SetRow(4)
	assertCall(t, tracker, "c1", 4, true, "the row of the call")
	assertCall(t, tracker, "c2", 0, false, "another call")
	assert.False(t, tracker.HasActiveSpans(), "a call opens no span")

	second := tracker.BeginCall("c1")
	assertCall(t, tracker, "c1", 0, true, "a later call has the ID now")
	first.SetRow(5)
	assertCall(t, tracker, "c1", 0, true, "the row of the earlier call does not count")
	second.SetRow(6)
	assertCall(t, tracker, "c1", 6, true, "the row of the later call")

	tracker.EndCall("c1")
	assertCall(t, tracker, "c1", 0, false, "the call ended")
	second.SetRow(7)
	assertCall(t, tracker, "c1", 0, false, "a late row does not start the call again")
	tracker.EndCall("c1")
}

func TestSpanTracker_CallsEndWithTheirSpans(t *testing.T) {
	t.Parallel()
	tracker := &SpanTracker{}
	for _, id := range []string{"closed", "reset"} {
		tracker.OpenSpan(id, "")
		tracker.BeginCall(id).SetRow(1)
	}
	tracker.CloseSpan("closed")
	assertCall(t, tracker, "closed", 0, false, "CloseSpan ends the call")
	assertCall(t, tracker, "reset", 1, true, "the other call runs")
	tracker.Reset()
	assertCall(t, tracker, "reset", 0, false, "Reset ends each call")
	tracker.BeginCall("reset").SetRow(2)
	assertCall(t, tracker, "reset", 2, true, "a call after the reset")
}

func TestSpanTracker_CallsWithoutAnIDOrATracker(t *testing.T) {
	t.Parallel()
	tracker := &SpanTracker{}
	tracker.BeginCall("").SetRow(1)
	assertCall(t, tracker, "", 0, false, "a row without an ID is no call")
	var none *SpanTracker
	none.BeginCall("c1").SetRow(1)
	none.EndCall("c1")
	assertCall(t, none, "c1", 0, false, "no tracker")
}

func TestSpanTracker_CallsAreSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	tracker := &SpanTracker{}
	var group sync.WaitGroup
	for seq := range int64(16) {
		group.Go(func() {
			call := tracker.BeginCall("c1")
			call.SetRow(seq + 1)
			tracker.RunningCall("c1").Row()
			tracker.EndCall("c1")
		})
	}
	group.Wait()
	assertCall(t, tracker, "c1", 0, false, "each call ended")
}
