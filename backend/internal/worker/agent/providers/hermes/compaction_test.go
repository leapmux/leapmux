package hermes

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// compactionEnds returns the rows with which LeapMux states a compaction that no
// native event states.
func compactionEnds(r *rig) []map[string]any {
	var ends []map[string]any
	for _, notice := range r.sink.Notifications() {
		if notice[contracts.NotificationFieldType] == contracts.NotificationTypeCompactionEnded {
			ends = append(ends, notice)
		}
	}
	return ends
}

func transcriptWith(compactions ...int) object {
	rows := []any{object{"row_kind": "message", "row_id": 900}}
	for _, row := range compactions {
		rows = append(rows, object{"row_kind": "compaction", "row_id": row})
	}
	return object{"rows": rows}
}

func contextOf(used int) object {
	return object{"usage": object{"context_used": used, "context_max": 1000}}
}

// The gateway compacts a full session before the next turn, and states nothing.
func TestACompactionBeforeATurnIsFound(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := r.prompt("Work.")
	r.emit("agent.step", first, object{})
	r.emit("session.usage", first, contextOf(900))
	r.finish(first, "completed", nil)
	r.settle()
	assert.Empty(t, r.gateway.called(methodTranscript), "a session that starts empty holds no compaction")

	r.gateway.reply(methodTranscript, transcriptWith(7))
	second := r.prompt("Go on.")
	assert.Empty(t, r.gateway.called(methodTranscript), "the gateway compacts after the start of the turn")
	r.emit("agent.step", second, object{})
	r.settle()
	require.Len(t, compactionEnds(r), 1)
	assert.NotContains(t, compactionEnds(r)[0], contracts.NotificationFieldOutcome)
	assert.Equal(t, map[string]any{"session_id": testSession, "limit": float64(transcriptPage), "order": "latest"}, r.gateway.called(methodTranscript)[0])

	r.emit("agent.step", second, object{})
	r.emit("session.usage", second, contextOf(100))
	r.finish(second, "completed", nil)
	r.settle()
	assert.Len(t, r.gateway.called(methodTranscript), 2, "a later step asks nothing, and a smaller context asks once")
	assert.Len(t, compactionEnds(r), 1, "the same row states no second compaction")
}

// A limit on the number of messages can also start a compaction, and the gateway
// compacts an idle session.
func TestAContextThatShrinksCanBeACompaction(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("session.usage", "", contextOf(300))
	r.gateway.reply(methodTranscript, transcriptWith(3, 7, 5))
	r.emit("session.usage", "", contextOf(200))
	r.settle()
	require.Len(t, compactionEnds(r), 1)
	r.emit("session.usage", "", contextOf(100))
	r.settle()
	assert.Len(t, compactionEnds(r), 1, "the user can also remove messages")
}

func TestAnAnnouncedCompactionGetsNoSecondNotice(t *testing.T) {
	t.Parallel()
	for name, announce := range map[string]func(r *rig, admission string){
		"inside a turn": func(r *rig, admission string) {
			r.emit("status.update", admission, object{"kind": "compacted", "text": "Context compaction complete"})
		},
		"of the user": func(r *rig, _ string) {
			r.emit("session.updated", "", object{"operation": "compress", "summary": object{"noop": false}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			admission := r.prompt("Work.")
			r.emit("session.usage", admission, contextOf(900))
			r.gateway.reply(methodTranscript, transcriptWith(7))
			announce(r, admission)
			r.emit("session.usage", admission, contextOf(100))
			r.settle()
			assert.Empty(t, compactionEnds(r))

			r.gateway.reply(methodTranscript, transcriptWith(7, 12))
			r.emit("session.usage", admission, contextOf(50))
			r.settle()
			assert.Len(t, compactionEnds(r), 1, "the next compaction came without an event")
		})
	}
}

func TestACompactionOfTheUserThatDidNothingAnnouncesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("session.usage", "", contextOf(900))
	r.emit("session.updated", "", object{"operation": "compress", "summary": object{"noop": true}})
	r.settle()
	assert.Empty(t, r.gateway.called(methodTranscript))
	r.gateway.reply(methodTranscript, transcriptWith(7))
	r.emit("session.usage", "", contextOf(100))
	r.settle()
	assert.Len(t, compactionEnds(r), 1)
}

func TestAResumedSessionKeepsItsOldCompactions(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	gateway.reply(methodTranscript, transcriptWith(7))
	r := newRigWith(t, gateway, agent.Options{Session: agent.ResumeSession(testSession)})
	r.settle()
	assert.Len(t, gateway.called(methodTranscript), 1)
	assert.Empty(t, compactionEnds(r), "the compaction is older than the tab")
	assert.Equal(t, 1, r.sink.EarlierCompactions(), "the conversation can have lost the shared memory")
	gateway.reply(methodTranscript, transcriptWith(7, 30))
	r.emit("session.usage", "", contextOf(900))
	r.emit("session.usage", "", contextOf(100))
	r.settle()
	assert.Len(t, compactionEnds(r), 1)
	assert.Equal(t, 1, r.sink.EarlierCompactions(), "the row shows this one")
}

func TestAResumedSessionWithoutACompaction(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	gateway.reply(methodTranscript, transcriptWith())
	r := newRigWith(t, gateway, agent.Options{Session: agent.ResumeSession(testSession)})
	r.settle()
	assert.Zero(t, r.sink.EarlierCompactions())
	assert.Empty(t, compactionEnds(r))
}

func TestATranscriptThatCannotBeReadStatesNoCompaction(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.refuse(methodTranscript, "busy")
	r.emit("session.usage", "", contextOf(900))
	r.emit("session.usage", "", contextOf(100))
	r.settle()
	assert.Empty(t, compactionEnds(r))
}

// A compaction stores the recent messages again, under new rows.
func TestAReconnectAfterACompactionImportsNoCopy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.finish(admission, "completed", object{"persisted_turn": object{"row_ids": []int{1, 2}}})
	end := float64(r.clock.Now().UnixMilli()) / 1000
	r.gateway.reply(methodSessionEvents, object{"snapshot_required": true})
	r.gateway.reply(methodTranscript, transcriptWith(20))
	r.gateway.reply(methodSessionResume, snapshotWith(object{"messages": []any{
		object{"row_id": 20, "role": "assistant", "content": "[CONTEXT COMPACTION]", "timestamp": end - 2},
		object{"row_id": 21, "role": "assistant", "content": "Shown already.", "timestamp": end - 1},
		object{"row_id": 22, "role": "assistant", "content": "Missed.", "timestamp": end + 1},
		object{"row_id": 23, "role": "assistant", "content": "[CONTEXT COMPACTION — REFERENCE ONLY] A later summary.", "timestamp": end + 2},
	}}))
	before := len(texts(r.sink.Messages()))
	r.reconnect()
	r.settle()
	assert.Equal(t, []string{"Missed."}, texts(r.sink.Messages())[before:])
	assert.Len(t, compactionEnds(r), 1)
}

func TestStoredBy(t *testing.T) {
	t.Parallel()
	limit := time.UnixMicro(1_797_468_473_994_541)
	for name, tc := range map[string]struct {
		timestamp float64
		want      bool
	}{
		"earlier":    {1797468473.994540, true},
		"equal":      {1797468473.994541, true},
		"later":      {1797468473.994543, false},
		"no time":    {0, false},
		"a bad time": {-1, false},
	} {
		message := historyMessage{Timestamp: tc.timestamp}
		assert.Equal(t, tc.want, message.storedBy(limit), name)
	}
	message := historyMessage{Timestamp: 1}
	assert.False(t, message.storedBy(time.Time{}), "no turn ended yet")
}
