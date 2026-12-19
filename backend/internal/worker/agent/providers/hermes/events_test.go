package hermes

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestUnknownFramesPersist(t *testing.T) {
	t.Parallel()
	frame := func(session string, extra object) []byte {
		params := object{"type": "agent.later", "session_id": session, "payload": object{"text": "new"}}
		for name, value := range extra {
			params[name] = value
		}
		return eventFrame(t, params)
	}
	stored := func(raw []byte) []byte { return agenttest.MustJSON(t, jsonOf(t, raw)["params"]) }
	current := frame(testSession, object{"replay_epoch": testEpoch, "seq": 5})
	unnumbered := frame(testSession, nil)
	agenttest.AssertUnknownFramePersists(t, []agenttest.UnknownFrameCase{
		{Name: "event of a later version", Frame: current, Stored: stored(current)},
		{Name: "event without a sequence", Frame: unnumbered, Stored: stored(unnumbered)},
		{Name: "event of no session", Frame: frame("", nil), OtherSession: true},
		{Name: "event of another session", Frame: frame("local-2", nil), OtherSession: true},
	}, func(t *testing.T, tc agenttest.UnknownFrameCase) *agenttest.Sink {
		r := newRig(t)
		r.agent.HandleOutput(tc.Frame)
		return &r.sink.Sink
	})
}

func TestTurnFrames(t *testing.T) {
	t.Parallel()
	line := func(eventType string, payload object) string {
		return string(eventFrame(t, object{
			"type": eventType, "session_id": testSession, "replay_epoch": testEpoch, "seq": 1, "admission_id": "a1", "execution_generation": 1, "payload": payload,
		}))
	}
	cases := []agenttest.TurnFrameCase{
		{Name: "turn start", Line: line("message.start", object{"turn_id": "t1"}), Moves: true},
		{Name: "turn start of a goal", Line: line("message.start", object{"turn_id": "t1", "display_kind": "goal"}), Moves: true},
		{Name: "end of a turn that is not open", Line: line("message.complete", object{"outcome": "completed", "admission_id": "a1"})},
		{Name: "text", Line: line("message.delta", object{"text": "Hi", "turn_id": "t1", "segment": 0, "offset": 0})},
		{Name: "reasoning", Line: line("reasoning.delta", object{"text": "Hm"})},
		{Name: "sealed text", Line: line("message.interim", object{"text": "Hi", "turn_id": "t1", "segment": 0})},
		{Name: "tool start", Line: line("tool.start", object{"tool_id": "c1", "name": "terminal", "args": object{}})},
		{Name: "tool end", Line: line("tool.complete", object{"tool_id": "c1", "name": "terminal", "result": "{}"})},
		{Name: "tool generation", Line: line("tool.generating", object{"name": "terminal"})},
		{Name: "queue", Line: line("session.info", object{"running": true, "pending": []any{object{"admission_id": "a1"}}})},
		{Name: "usage", Line: line("session.usage", object{"usage": object{"context_used": 10}})},
		{Name: "status", Line: line("status.update", object{"kind": "lifecycle", "text": "Working"})},
		{Name: "step", Line: line("agent.step", object{"iteration": 1})},
		{Name: "to-do list", Line: line("todo.updated", object{"todos": []any{}})},
		{Name: "approval", Line: line("approval.request", object{"kind": "approval", "prompt_id": "p1", "choices": []string{"once"}})},
		{Name: "later event", Line: line("agent.later", object{})},
	}
	agenttest.AssertTurnFrames(t, cases, func(t *testing.T, tc agenttest.TurnFrameCase) []bool {
		r := newRig(t)
		before := len(r.sink.TurnActives())
		r.agent.HandleOutput([]byte(tc.Line))
		return r.sink.TurnActives()[before:]
	})
}

func TestARepeatedEventChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	start := r.gateway.next("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "ls"}})
	r.agent.HandleOutput(eventFrame(t, start))
	before := r.sink.MessageCount()
	r.agent.HandleOutput(eventFrame(t, start))
	assert.Equal(t, before, r.sink.MessageCount())

	// A new replay epoch counts from 1 again.
	r.gateway.mu.Lock()
	r.gateway.epoch, r.gateway.seq = "epoch-2", 0
	r.gateway.mu.Unlock()
	r.emit("tool.start", admission, object{"tool_id": "c2", "name": "terminal", "args": object{"command": "pwd"}})
	assert.Equal(t, before+1, r.sink.MessageCount())
}

// These events repeat what the Worker reads elsewhere, or decorate the terminal
// UI of Hermes.
func TestSilentEventsLeaveNoRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for name := range silentEvents {
		r.emit(name, "a1", object{"text": "(°ロ°) deliberating..."})
	}
	r.emit(eventSubagentRequested, "a1", object{"goal": "x"})
	assert.Zero(t, r.sink.MessageCount())
	assert.Empty(t, r.sink.PersistedNotifications())
}

// Hermes states these to the user beside the messages of the turn.
func TestNoticesBecomeNotifications(t *testing.T) {
	t.Parallel()
	for name := range noticeEvents {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, silent := silentEvents[name]
			assert.False(t, silent)
			r := newRig(t)
			admission := r.prompt("Work.")
			r.emit("message.delta", admission, delta(0, 0, "Before."))
			r.emit(name, admission, object{"text": "A notice"})
			require.Len(t, r.sink.PersistedNotifications(), 1)
			assert.Equal(t, name, jsonOf(t, r.sink.PersistedNotifications()[0].Content)["type"])
			assert.Equal(t, []string{"Before."}, texts(r.sink.Messages()), "the notice ends the text before it")
		})
	}
}

// Every client gets these, whatever session it shows.
func TestAnEventOfNoSessionLeavesNoRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, name := range []string{"skills.changed", "cron.changed", "gateway.ready", "later.changed"} {
		r.agent.HandleOutput(eventFrame(t, object{"type": name, "session_id": "", "payload": object{}}))
	}
	assert.Empty(t, r.sink.Messages())
	assert.Empty(t, r.sink.PersistedNotifications())
}

func TestARowThatTheSinkRefusesDoesNotStopTheTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.sink.PersistErr = errors.New("the database is full")
	r.emit("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{}})
	r.emit("agent.later", admission, object{})
	r.sink.PersistErr = nil
	r.finish(admission, "completed", object{"text": "Done."})
	require.Len(t, turnEnds(r.sink.Messages()), 1)
	assert.False(t, r.agent.PublishTurnActive().Active)
}
