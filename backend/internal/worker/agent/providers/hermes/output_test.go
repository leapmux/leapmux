package hermes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

func delta(segment, offset int, text string) object {
	return object{"text": text, "turn_id": "t1", "segment": segment, "offset": offset}
}

func TestATurnStoresItsSegmentsAndItsEnd(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.emit("reasoning.delta", admission, object{"text": "I must "})
	r.emit("reasoning.delta", admission, object{"text": "look."})
	r.emit("message.delta", admission, delta(0, 0, "Looking "))
	r.emit("message.delta", admission, delta(0, 8, "now."))
	r.emit("message.interim", admission, object{"text": "", "already_streamed": true, "turn_id": "t1", "segment": 0})
	r.emit("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "ls"}})
	r.emit("tool.complete", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "ls"}, "result": `{"output":"a.txt","exit_code":0}`})
	r.emit("message.delta", admission, delta(1, 0, "\n\nDone."))
	r.clock.Advance(1500 * time.Millisecond)
	r.finish(admission, "completed", object{"text": "Done."})

	rows := r.sink.Messages()
	assert.Equal(t, []string{"Looking now.", "Done."}, texts(rows))
	require.Len(t, rows, 6)
	kind, reasoning, completion, ok := agenttest.DecodeAssembledMessage(rows[0].Content)
	require.True(t, ok)
	assert.Equal(t, agent.AssembledMessageKindReasoning, kind)
	assert.Equal(t, "I must look.", reasoning)
	assert.Equal(t, agent.MessageCompletionComplete, completion)
	assert.True(t, rows[2].Opening)
	assert.Equal(t, "terminal", rows[2].SpanType)
	assert.True(t, rows[3].Closing)
	assert.Equal(t, agent.MessageCompletionComplete, rows[3].Completion)
	end := rows[5]
	assert.True(t, end.TurnEnd)
	assert.Equal(t, agent.MessageCompletionComplete, end.Completion)
	assert.Equal(t, 1, agenttest.MessageToolUseCount(t, end))
	assert.EqualValues(t, 1500, jsonOf(t, end.Metadata)[contracts.MessageMetadataFieldDurationMs])
	for _, row := range rows {
		assert.Equal(t, testSession, row.AgentSessionID)
		assert.Equal(t, admission, row.NativeTurnID)
		assert.NotEmpty(t, row.IdempotencyKey)
	}
	assert.Equal(t, []string{"c1"}, r.sink.ClosedSpans())
}

func TestTheTextOfASegment(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		feed func(r *rig, admission string)
		end  object
		want []string
	}{
		"split blank lines": {feed: func(r *rig, id string) {
			r.emit("message.delta", id, delta(0, 0, "\n"))
			r.emit("message.delta", id, delta(0, 1, "\nDone."))
		}, end: object{"text": "Done."}, want: []string{"Done."}},
		"nothing streamed": {end: object{"text": "Whole answer."}, want: []string{"Whole answer."}},
		"no text at all":   {end: object{"text": " \n"}, want: nil},
		"the stream lost its start": {
			feed: func(r *rig, admission string) { r.emit("message.delta", admission, delta(0, 6, "answer.")) },
			end:  object{"text": "Whole answer."}, want: []string{"Whole answer."},
		},
		"the stream lost its start and the end states no text": {
			feed: func(r *rig, admission string) { r.emit("message.delta", admission, delta(0, 6, "answer.")) },
			end:  object{"text": ""}, want: []string{"answer."},
		},
		"a character of several bytes counts once": {
			feed: func(r *rig, admission string) {
				r.emit("message.delta", admission, delta(0, 0, "Ünï "))
				r.emit("message.delta", admission, delta(0, 4, "😀"))
			},
			end: object{"text": "other"}, want: []string{"Ünï 😀"},
		},
		"Hermes replaced the text": {
			feed: func(r *rig, admission string) { r.emit("message.delta", admission, delta(0, 0, "Draft.")) },
			end:  object{"text": "Final.", "response_transformed": true}, want: []string{"Final."},
		},
		"a sealed segment that did not stream": {
			feed: func(r *rig, admission string) {
				r.emit("message.interim", admission, object{"text": "First part.", "turn_id": "t1", "segment": 0})
			},
			end: object{"text": "Second part."}, want: []string{"First part.", "Second part."},
		},
		"the end repeats an earlier segment": {
			feed: func(r *rig, admission string) {
				r.emit("message.interim", admission, object{"text": "Only part.", "turn_id": "t1", "segment": 0})
			},
			end: object{"text": "Only part."}, want: []string{"Only part."},
		},
		"a blank segment": {
			feed: func(r *rig, admission string) {
				r.emit("message.delta", admission, delta(0, 0, "\n\n"))
				r.emit("tool.generating", admission, object{"name": "terminal"})
				r.emit("message.delta", admission, delta(1, 0, "Text."))
			},
			end: object{"text": "Text."}, want: []string{"Text."},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			admission := r.prompt("Work.")
			if tc.feed != nil {
				tc.feed(r, admission)
			}
			r.finish(admission, "completed", tc.end)
			assert.Equal(t, tc.want, texts(r.sink.Messages()))
		})
	}
}

func TestReasoningWithoutAStream(t *testing.T) {
	t.Parallel()
	for name, streamed := range map[string]bool{"not streamed": false, "streamed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			admission := r.prompt("Work.")
			if streamed {
				r.emit("reasoning.delta", admission, object{"text": "Streamed."})
			}
			r.finish(admission, "completed", object{"text": "Done.", "reasoning": "Whole reasoning."})
			rows := r.sink.Messages()
			require.Len(t, rows, 3)
			_, reasoning, _, _ := agenttest.DecodeAssembledMessage(rows[0].Content)
			if streamed {
				assert.Equal(t, "Streamed.", reasoning)
			} else {
				assert.Equal(t, "Whole reasoning.", reasoning)
			}
		})
	}
}

func TestToolResults(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.emit("tool.start", admission, object{"tool_id": "c1", "name": "read_file", "args": object{"path": "a"}})
	r.emit("tool.complete", admission, object{"tool_id": "c1", "result": `{"error":"no such file"}`, "is_error": true})
	r.emit("tool.complete", admission, object{"tool_id": "late", "name": "terminal", "result": "{}"})
	r.emit("tool.start", admission, object{"name": "nameless"})
	r.emit("tool.complete", admission, object{"result": "{}"})

	rows := r.sink.Messages()
	require.Len(t, rows, 5)
	assert.Equal(t, agent.MessageCompletionError, rows[1].Completion)
	assert.Equal(t, "read_file", rows[1].SpanType, "a result without a name takes the name of its call")
	assert.True(t, rows[2].NoSpan, "a result without its call closes no span")
	assert.False(t, rows[2].Closing)
	assert.Empty(t, rows[3].SpanID, "a call without an id keeps its raw row")
	assert.Empty(t, rows[4].SpanID)
	r.finish(admission, "completed", nil)
	assert.Equal(t, 2, agenttest.MessageToolUseCount(t, turnEnds(r.sink.Messages())[0]))
}

func TestAnEndedTurnClosesItsOpenCalls(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[string]agent.MessageCompletion{
		"completed": agent.MessageCompletionFinished, "cancelled": agent.MessageCompletionInterrupted, "failed": agent.MessageCompletionError,
	} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			admission := r.prompt("Work.")
			r.emit("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "sleep 60"}})
			r.finish(admission, outcome, nil)
			closed := rowsWithKey(r.sink.Messages(), "event:epoch-1:2:unfinished")
			require.Len(t, closed, 1)
			assert.Equal(t, want, closed[0].Completion)
			assert.Equal(t, []string{"c1"}, r.sink.ClosedSpans())
		})
	}
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()
	run := func(outcome string, values object) func(t *testing.T) *agenttest.Sink {
		return func(t *testing.T) *agenttest.Sink {
			r := newRig(t)
			r.finish(r.prompt("Work."), outcome, values)
			return &r.sink.Sink
		}
	}
	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{Name: "completed", Run: run("completed", object{"text": "Done."}), Want: agent.MessageCompletionComplete},
		{Name: "interrupted", Run: run("cancelled", nil), Want: agent.MessageCompletionInterrupted},
		{
			Name: "failed", Run: run("failed", object{"text": "HTTP 401", "failure_reason": "auth"}), Want: agent.MessageCompletionError,
			Check: func(t *testing.T, sink *agenttest.Sink) {
				assert.Empty(t, texts(sink.Messages()), "the turn end shows the failure, so no reply repeats it")
			},
		},
		{Name: "an outcome of a later version", Run: run("paused", nil), Want: agent.MessageCompletionError},
		{
			Name: "the agent stops", Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.prompt("Work.")
				r.agent.Stop()
				return &r.sink.Sink
			},
		},
		{
			Name: "the next turn starts without an end", Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.prompt("Work.")
				r.emit("message.start", "other", object{"turn_id": "t2"})
				return &r.sink.Sink
			},
		},
	})
}

// Another Hermes client can write to the session, and Hermes can start a turn by
// itself.
func TestATurnThatLeapMuxDidNotStartShowsItsCause(t *testing.T) {
	t.Parallel()
	listed := func(r *rig, entry object) {
		entry["admission_id"], entry["status"] = "foreign", "queued"
		r.emit("session.info", "", object{"pending": []any{entry}})
	}
	t.Run("another client", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		listed(r, object{"input_id": "elsewhere", "text": "From the terminal UI."})
		r.emit("message.start", "foreign", object{"turn_id": "t1"})
		rows := r.sink.Messages()
		require.Len(t, rows, 1)
		assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
		assert.JSONEq(t, `{"content":"From the terminal UI."}`, string(rows[0].Content))
		assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, rows[0].LandmarkKind)
		assert.True(t, r.agent.PublishTurnActive().Active)
	})
	t.Run("another client without a text", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		listed(r, object{"input_id": "elsewhere", "text": " "})
		r.emit("message.start", "foreign", object{"turn_id": "t1"})
		assert.Empty(t, r.sink.Messages())
	})
	t.Run("automation", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		listed(r, object{"input_id": "", "text": "[goal] continue", "automation": true})
		r.emit("message.start", "foreign", object{"turn_id": "t1", "display_kind": "goal", "display_text": "Continue the goal"})
		assert.Empty(t, r.sink.Messages())
		notices := r.sink.PersistedNotifications()
		require.Len(t, notices, 1)
		assert.Equal(t, "message.start", jsonOf(t, notices[0].Content)["type"])
	})
	t.Run("a hidden prompt of another client", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		listed(r, object{"input_id": "elsewhere", "text": "Internal text."})
		r.emit("message.start", "foreign", object{"turn_id": "t1", "display_kind": "hidden"})
		assert.Empty(t, r.sink.Messages())
		assert.Empty(t, r.sink.PersistedNotifications())
		r.agent.Stop()
		assert.Empty(t, r.gateway.called(methodSessionInterrupt), "the turn belongs to the other client")
	})
	t.Run("a prompt that no list showed", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit("message.start", "unlisted", object{"turn_id": "t1"})
		assert.Empty(t, r.sink.Messages())
		r.finish("unlisted", "completed", object{"text": "Done."})
		assert.Len(t, turnEnds(r.sink.Messages()), 1)
	})
}

func TestAPromptThatHermesCancelledBeforeItsTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	receipt, err := r.submit("Work.")
	require.NoError(t, err)
	r.finish("another", "cancelled", nil)
	assert.Empty(t, r.sink.Messages(), "the prompt of another client ended")
	r.finish(receipt.TurnID, "cancelled", nil)
	ends := turnEnds(r.sink.Messages())
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, ends[0].Completion)
	assert.False(t, r.agent.PublishTurnActive().Active)
}

func TestAFailedTurnSchedulesItsRetry(t *testing.T) {
	t.Parallel()
	reset := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		outcome string
		surface object
		resets  time.Time
	}{
		"a failure that can pass":    {outcome: "failed", surface: object{"code": "server_error", "retryable": true}},
		"a failure that cannot pass": {outcome: "failed", surface: object{"code": "auth", "retryable": false}},
		"a usage limit":              {outcome: "failed", surface: object{"code": "rate_limit", "retryable": true, "resets_at": reset.Unix()}, resets: reset},
		"no surface":                 {outcome: "failed"},
		"a stopped turn":             {outcome: "cancelled", surface: object{"retryable": true}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			values := object{}
			if tc.surface != nil {
				values["error_surface"] = tc.surface
			}
			r.finish(r.prompt("Work."), tc.outcome, values)
			switch {
			case !tc.resets.IsZero():
				require.Equal(t, 1, r.sink.AutoScheduleCount())
				assert.WithinDuration(t, tc.resets, r.sink.LastAutoSchedule().ResetAt, time.Second)
			case name == "a failure that can pass":
				require.Equal(t, 1, r.sink.AutoScheduleCount())
			default:
				assert.Zero(t, r.sink.AutoScheduleCount())
			}
		})
	}
}

func TestStatusUpdates(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.emit("message.delta", admission, delta(0, 0, "Before. "))
	r.emit("status.update", admission, object{"kind": "lifecycle", "text": "⏳ Provider temporarily unavailable — retrying automatically in 15s (cycle 1/5); press Esc to stop"})
	r.emit("status.update", admission, object{"kind": "lifecycle", "text": "❌ API failed after 3 retries"})
	r.emit("status.update", admission, object{"kind": "lifecycle", "text": "  "})
	r.emit("status.update", admission, object{"kind": "goal", "text": "↻ Continuing toward goal (1/250)"})
	r.emit("status.update", admission, object{"kind": "warn", "text": "The context is almost full"})
	notices := r.sink.PersistedNotifications()
	require.Len(t, notices, 2, "a goal notice belongs to an active goal, and the end of the turn states a failure")
	assert.Contains(t, string(notices[0].Content), "cycle 1/5")
	assert.Contains(t, string(notices[1].Content), "almost full")
	assert.Equal(t, []string{"Before. "}, texts(r.sink.Messages()), "a notice ends the text before it")

	r.emit("session.control.update", "", object{"control": object{"goal": object{"title": "Ship it", "status": "active"}}})
	r.emit("status.update", admission, object{"kind": "goal", "text": "↻ Continuing toward goal (1/250)"})
	assert.Len(t, r.sink.PersistedNotifications(), 3)

	r.emit("status.update", admission, "not an object")
	rows := r.sink.Messages()
	assert.Contains(t, string(rows[len(rows)-1].Content), "not an object", "a status that cannot be read keeps its raw row")
}

// Hermes announces a repeated model call only on the line of its spinner.
func TestTheWaitLineAnnouncesARetry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	for _, text := range []string{"(°ロ°) deliberating...", "", "⏳ Provider temporarily unavailable — retrying automatically in 15s (cycle 1/5)"} {
		r.emit("thinking.delta", admission, object{"text": text})
	}
	r.emit("thinking.delta", admission, "not an object")
	assert.Empty(t, r.sink.PersistedNotifications())
	assert.Zero(t, r.sink.MessageCount())

	r.emit("message.delta", admission, delta(0, 0, "Before."))
	r.emit("thinking.delta", admission, object{"text": "⏳ waiting on provider — retrying in 2s (attempt 1/3)"})
	require.Len(t, r.sink.PersistedNotifications(), 1)
	assert.Contains(t, string(r.sink.PersistedNotifications()[0].Content), "attempt 1/3")
	assert.Equal(t, []string{"Before."}, texts(r.sink.Messages()), "a retry ends the text before it")
}

func TestACompactionInsideATurn(t *testing.T) {
	t.Parallel()
	t.Run("completed", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		admission := r.prompt("Work.")
		r.emit("status.update", admission, object{"kind": "compacting", "text": "Compacting context"})
		assert.Empty(t, r.sink.PersistedNotifications(), "only the end writes a row")
		r.emit("status.update", admission, object{"kind": "compacted", "text": "Context compaction complete"})
		notices := r.sink.PersistedNotifications()
		require.Len(t, notices, 1)
		assert.Equal(t, agent.CompactionBoundaryNotification(), hermesProvider{}.Classify(notices[0].Content))
		r.finish(admission, "completed", nil)
		assert.Len(t, r.sink.PersistedNotifications(), 1)
		r.settle()
		assert.Empty(t, compactionEnds(r), "the native notice states the compaction")
	})
	t.Run("the turn stopped first", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		admission := r.prompt("Work.")
		r.emit("status.update", admission, object{"kind": "compacting", "text": "Compacting context"})
		r.finish(admission, "cancelled", nil)
		r.agent.dispatchMu.Lock()
		defer r.agent.dispatchMu.Unlock()
		assert.False(t, r.agent.out.compacting)
		assert.NotEmpty(t, r.sink.Notifications(), "the transcript states that the compaction did not finish")
	})
}

func TestOnlyACompactionOfTheSessionLeavesARow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, operation := range []string{"model", "reasoning", "rename", "branch"} {
		r.emit("session.updated", "", object{"operation": operation, "revision": 5, "execution_generation": 4})
	}
	assert.Empty(t, r.sink.PersistedNotifications())
	r.emit("session.updated", "", object{"operation": "compress", "revision": 6, "execution_generation": 5})
	assert.Len(t, r.sink.PersistedNotifications(), 1)
	r.agent.mu.Lock()
	defer r.agent.mu.Unlock()
	assert.EqualValues(t, 6, r.agent.settings.revision)
	assert.EqualValues(t, 5, r.agent.settings.generation)
}

func TestATodoEventReplacesTheList(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("todo.updated", "", object{"todos": []any{object{"id": "1", "content": "First", "status": "pending"}}})
	assert.Equal(t, []todoevents.Item{{ID: "1", Content: "First", Status: todoevents.StatusPending}}, r.sink.TodoSnapshot())
	r.emit("todo.updated", "", object{"revision": 2})
	assert.Len(t, r.sink.TodoSnapshot(), 1, "an event without a list changes nothing")
	r.emit("todo.updated", "", object{"todos": []any{}})
	assert.Empty(t, r.sink.TodoSnapshot())
}

func TestReadTodos(t *testing.T) {
	t.Parallel()
	items, ok := readTodos([]byte(`{"todos":[
		{"id":"1","content":"First","status":"in_progress"},{"id":"2","content":"Second","status":"completed"},
		{"id":"3","content":"Third","status":"cancelled"},{"id":"4","content":"Fourth","status":"pending"},
		{"id":"5","content":"Fifth","status":"later"},{"id":"6","content":" "}],"revision":3}`))
	require.True(t, ok)
	assert.Equal(t, []todoevents.Item{
		{ID: "1", Content: "First", Status: todoevents.StatusInProgress}, {ID: "2", Content: "Second", Status: todoevents.StatusCompleted},
		{ID: "3", Content: "Third", Status: todoevents.StatusDeleted}, {ID: "4", Content: "Fourth", Status: todoevents.StatusPending},
		{ID: "5", Content: "Fifth", Status: todoevents.StatusPending},
	}, items)

	items, ok = readTodos([]byte(`{"todos":[]}`))
	assert.True(t, ok, "an empty list clears the list")
	assert.Empty(t, items)
	for _, payload := range []string{`{}`, `{"todos":null}`, `[]`, `not json`} {
		_, ok = readTodos([]byte(payload))
		assert.False(t, ok, payload)
	}

	var long []any
	for range todoevents.MaxTodos + 5 {
		long = append(long, object{"id": "x", "content": "Item", "status": "pending"})
	}
	items, ok = readTodos(agenttest.MustJSON(t, object{"todos": long}))
	assert.True(t, ok)
	assert.Len(t, items, todoevents.MaxTodos)
}
