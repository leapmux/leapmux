package hermes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func TestANewSessionStatesOnlyTheChosenSettings(t *testing.T) {
	t.Parallel()
	t.Run("nothing chosen", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		calls := r.gateway.called(methodSessionCreate)
		require.Len(t, calls, 1)
		assert.Equal(t, r.agent.workingDir, calls[0]["cwd"])
		assert.Equal(t, sessionSource, calls[0]["source"])
		assert.Equal(t, clientName, calls[0]["client"].(object)["name"])
		assert.NotEmpty(t, calls[0]["request_id"])
		for _, name := range []string{"model", "provider", "yolo", "client_env"} {
			assert.NotContains(t, calls[0], name, "Hermes takes the setting from the profile")
		}
		assert.Equal(t, testSession, r.sink.LastSessionID())
		assert.Empty(t, r.gateway.called(methodSessionMutate))
	})
	t.Run("a model and a mode", func(t *testing.T) {
		t.Parallel()
		gateway := newFakeGateway(t)
		gateway.reply(methodSessionCreate, snapshotWith(object{"info": object{"model": "plain-1", "provider": "acme", "yolo": false}}))
		newRigWith(t, gateway, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "acme/plain-1", agent.OptionIDPermissionMode: "yolo"}})
		calls := gateway.called(methodSessionCreate)
		require.Len(t, calls, 1)
		assert.Equal(t, "plain-1", calls[0]["model"])
		assert.Equal(t, "acme", calls[0]["provider"])
		assert.NotContains(t, calls[0], "yolo", "Hermes states the YOLO of a creation for the whole life of the session")
		assert.Equal(t, []map[string]any{{"session_id": testSession, "key": "yolo", "value": "1"}}, gateway.called(methodConfigSet))
		assert.Empty(t, gateway.called(methodConfigGet))
	})
}

func TestAStartThatFails(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		prepare func(g *fakeGateway)
		opts    agent.Options
		want    string
	}{
		"the gateway refuses the session": {prepare: func(g *fakeGateway) { g.refuse(methodSessionCreate, "cwd_not_found") }, want: "cwd_not_found"},
		"a session without an identity":   {prepare: func(g *fakeGateway) { g.reply(methodSessionCreate, object{}) }, want: "has no identity"},
		"a model without its provider":    {opts: agent.Options{Options: optionmap.Map{agent.OptionIDModel: "plain-1"}}, want: "needs its provider"},
		"no models":                       {prepare: func(g *fakeGateway) { g.refuse(methodModelOptions, "busy") }, want: "read the Hermes models"},
		"a session that does not exist": {
			prepare: func(g *fakeGateway) { g.refuse(methodSessionResume, "session_not_found") },
			opts:    agent.Options{Session: agent.ResumeSession("gone")}, want: "session_not_found",
		},
		"a resumed session without an identity": {
			prepare: func(g *fakeGateway) { g.reply(methodSessionResume, object{}) },
			opts:    agent.Options{Session: agent.ResumeSession("gone")}, want: "has no identity",
		},
		"a fork that Hermes refuses": {
			prepare: func(g *fakeGateway) { g.refuse(methodSessionMutate, "session_busy") },
			opts:    agent.Options{Session: agent.ForkSession(testSession, "")}, want: "session_busy",
		},
		"a fork without an identity": {opts: agent.Options{Session: agent.ForkSession(testSession, "")}, want: "has no identity"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeGateway(t)
			if tc.prepare != nil {
				tc.prepare(gateway)
			}
			_, err := startRig(t, gateway, tc.opts)
			require.ErrorContains(t, err, tc.want)
			if tc.opts.Session.IsResume() {
				assert.ErrorContains(t, err, "gone", "the error states the session that did not resume")
			}
		})
	}
}

func TestResumeContinuesWhatTheSessionDoes(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	gateway.reply(methodSessionResume, snapshotWith(object{
		"last_sequence": 40, "running": true, "execution_generation": 3,
		"pending":       []any{object{"admission_id": "running", "status": "started", "input_id": "elsewhere", "text": "Work."}},
		"prompts":       []any{object{"kind": "approval", "prompt_id": "p1", "execution_generation": 3, "command": "rm x", "choices": []string{"once", "deny"}}},
		"open_requests": []any{object{"id": "srq-1", "method": "clarify", "params": object{"questions": []any{object{"qid": "q1", "question": "Which?"}}}}},
		"todo_state":    object{"todos": []any{object{"id": "1", "content": "First", "status": "pending"}}},
		"info":          object{"model": "fast-1", "provider": "acme", "usage": object{"context_used": 500, "context_max": 128000}},
	}))
	gateway.reply(methodControlRead, object{"control": object{"goal": object{"title": "Ship it", "status": "active"}}})
	gateway.reply(methodSubagentList, object{"subagents": []any{object{"subagent_id": "sa-1", "child_session_id": "child-1", "goal": "Look around."}}})
	gateway.reply(methodProcessList, object{"processes": []any{object{"session_id": "proc-1", "command": "sleep 60", "status": "running"}}})
	r := newRigWith(t, gateway, agent.Options{Session: agent.ResumeSession(testSession)})

	assert.Empty(t, gateway.called(methodSessionCreate))
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, r.agent.PublishTurnActive())
	keys := []string{}
	for _, control := range r.sink.PublishedControls() {
		keys = append(keys, control.RequestID)
	}
	assert.ElementsMatch(t, []string{"hermes:prompt:p1", "hermes:request:srq-1"}, keys)
	assert.Len(t, r.sink.TodoSnapshot(), 1)
	goal, ok := r.sink.LastGoal()
	require.True(t, ok)
	assert.Equal(t, "Ship it", goal.Objective)
	assert.True(t, goal.Snapshot, "a goal that existed before is no news")
	for _, key := range []string{"child-1", "hermes-process:proc-1"} {
		row, found := r.sink.BackgroundTask(key)
		require.True(t, found, key)
		assert.Equal(t, bgtask.StatusRunning, row.Status, key)
	}

	r.emit("message.complete", "running", object{"admission_id": "running", "outcome": "completed", "text": "Done."})
	assert.Empty(t, turnEnds(r.sink.Messages()), "an event that the snapshot covers changes nothing")
	r.gateway.mu.Lock()
	r.gateway.seq = 40
	r.gateway.mu.Unlock()
	r.finish("running", "completed", object{"text": "Done."})
	assert.Len(t, turnEnds(r.sink.Messages()), 1)
}

func TestAForkCopiesTheConversationAndLeavesTheSource(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	gateway.handle(methodSessionResume, func(params map[string]any) any {
		return snapshotWith(object{"session_id": params["session_id"], "subscription_id": "sub-" + params["session_id"].(string), "revision": 7, "execution_generation": 4})
	})
	gateway.reply(methodSessionMutate, object{"branched_session_id": "local-2"})
	r := newRigWith(t, gateway, agent.Options{Session: agent.ForkSession("local-1", "")})
	mutations := gateway.called(methodSessionMutate)
	require.Len(t, mutations, 1)
	assert.Equal(t, "branch", mutations[0]["operation"])
	assert.EqualValues(t, 7, mutations[0]["expected_revision"])
	assert.EqualValues(t, 4, mutations[0]["expected_generation"])
	detached := gateway.called(methodSessionDetach)
	require.Len(t, detached, 1)
	assert.Equal(t, "local-1", detached[0]["session_id"])
	assert.Equal(t, "sub-local-1", detached[0]["subscription_id"])
	assert.Equal(t, "local-2", r.sink.LastSessionID())
	assert.Equal(t, "local-2", r.agent.session())
}

// reconnect drops the connection, and lets the client open the next one.
func (r *rig) reconnect() {
	r.t.Helper()
	trap := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer trap.Close()
	connects := r.gateway.connected()
	r.gateway.drop()
	trap.MustWait(r.t.Context()).MustRelease(r.t.Context())
	r.advance(gatewayFirstBackoff)
	r.eventually(func() bool { return r.gateway.connected() > connects }, "the client did not connect again")
	r.eventually(r.ready, "the new connection did not become ready")
	// The handler runs what the resume left behind every frame before it.
	handled := make(chan struct{})
	r.agent.gateway.enqueue(func() { close(handled) })
	<-handled
	r.settle()
}

func (r *rig) ready() bool {
	r.agent.gateway.mu.Lock()
	defer r.agent.gateway.mu.Unlock()
	return isClosed(r.agent.gateway.ready)
}

func TestAReconnectReadsTheMissedEvents(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.emit("message.delta", admission, delta(0, 0, "Before "))
	seen := r.gateway.next("agent.step", admission, object{})["seq"]
	missed := r.gateway.next("message.delta", admission, delta(0, 7, "and after."))
	end := r.gateway.next("message.complete", admission, object{"admission_id": admission, "outcome": "completed", "text": "Before and after."})
	r.gateway.reply(methodSessionEvents, object{"events": []any{missed, end}})
	r.gateway.reply(methodSessionResume, snapshotWith(object{"last_sequence": end["seq"]}))
	r.reconnect()

	calls := r.gateway.called(methodSessionEvents)
	require.Len(t, calls, 1)
	assert.EqualValues(t, seen.(int64)-1, calls[0]["last_sequence"])
	assert.Equal(t, testEpoch, calls[0]["replay_epoch"])
	resumed := r.gateway.called(methodSessionResume)
	require.Len(t, resumed, 1)
	assert.Equal(t, true, resumed[0]["omit_messages"], "the replay holds everything")
	assert.Equal(t, []string{"Before and after."}, texts(r.sink.Messages()))
	assert.Len(t, turnEnds(r.sink.Messages()), 1)
	assert.False(t, r.agent.PublishTurnActive().Active)
}

func TestReconnectRejectsInvalidSnapshots(t *testing.T) {
	t.Parallel()
	for name, snapshot := range map[string]any{"malformed": []any{}, "empty": object{}, "mismatched": snapshotWith(object{"session_id": "other"})} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.gateway.reply(methodSessionResume, snapshot)
			r.agent.gateway.mu.Lock()
			conn := r.agent.gateway.conn
			r.agent.gateway.mu.Unlock()
			require.Error(t, r.agent.resumeConnection(t.Context(), conn))
			assert.Equal(t, testSession, r.agent.session())
		})
	}
}

func TestReconnectReplaysFromSequenceZero(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	receipt, err := r.submit("Work.")
	require.NoError(t, err)
	start := r.gateway.next("message.start", receipt.TurnID, object{"turn_id": "turn-1"})
	end := r.gateway.next("message.complete", receipt.TurnID, object{"outcome": "completed", "text": "Done."})
	r.gateway.reply(methodSessionEvents, object{"events": []any{start, end}})
	r.gateway.reply(methodSessionResume, snapshotWith(object{"last_sequence": end["seq"]}))
	r.reconnect()
	assert.Equal(t, []string{"Done."}, texts(r.sink.Messages()))
	assert.False(t, r.agent.PublishTurnActive().Active)
}

func TestReconnectRestoresOnlyNewHistoryAndRefreshesGoal(t *testing.T) {
	t.Parallel()
	g := newFakeGateway(t)
	old := object{"row_id": 1, "role": "assistant", "content": "Old."}
	g.reply(methodSessionResume, snapshotWith(object{"last_sequence": 1, "messages": []any{old}}))
	g.reply(methodControlRead, object{"control": object{"goal": object{"title": "Run", "status": "active"}}})
	r := newRigWith(t, g, agent.Options{Session: agent.ResumeSession(testSession)})
	g.reply(methodSessionEvents, object{"snapshot_required": true})
	g.reply(methodControlRead, object{"control": object{"goal": nil}})
	g.reply(methodSessionResume, snapshotWith(object{"last_sequence": 4, "messages": []any{old, object{"row_id": 2, "role": "assistant", "content": "New."}}}))
	r.reconnect()
	assert.Equal(t, []string{"New."}, texts(r.sink.Messages()))
	assert.Equal(t, []bool{true}, r.sink.GoalClearSnapshots())
}

// The gateway lost its replay buffer, so the stored messages fill the gap.
func TestAReconnectReadsTheStoredMessagesWhenTheEventsAreGone(t *testing.T) {
	t.Parallel()
	history := []any{
		object{"row_id": 1, "role": "user", "content": "Work."},
		object{"row_id": 2, "role": "assistant", "content": "Shown already.", "tool_calls": []any{
			object{"id": "c1", "function": object{"name": "terminal", "arguments": `{"command":"ls"}`}},
			object{"id": "c2", "function": object{"name": "read_file", "arguments": `{"path":"a"}`}},
		}},
		object{"row_id": 3, "role": "tool", "tool_call_id": "c1", "tool_name": "terminal", "content": `{"exit_code":0}`},
		object{"row_id": 4, "role": "tool", "tool_call_id": "c2", "tool_name": "read_file", "content": `{"error":"no such file"}`},
		object{"row_id": 5, "role": "assistant", "content": "", "tool_calls": []any{
			object{"id": "c1", "function": object{"name": "terminal", "arguments": `{"command":"pwd"}`}},
		}},
		object{"row_id": 6, "role": "tool", "tool_call_id": "c1", "tool_name": "terminal", "content": `{"exit_code":0}`},
		object{"row_id": 7, "role": "assistant", "content": "Missed answer.", "reasoning": "Missed thought."},
	}
	cases := map[string]struct {
		messages []any
		pending  []any
		want     agent.MessageCompletion
	}{
		"the turn ended":  {messages: history, want: agent.MessageCompletionFinished},
		"the turn failed": {messages: append(history[:6:6], object{"row_id": 7, "role": "assistant", "content": "HTTP 500", "display_kind": "failed_turn"}), want: agent.MessageCompletionError},
		"the turn still runs": {
			messages: history,
			pending:  []any{object{"admission_id": "admission-1", "status": "started", "execution_generation": 1}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			admission := r.prompt("Work.")
			r.emit("message.delta", admission, delta(0, 0, "Shown already."))
			r.emit("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "ls"}})
			r.emit("tool.start", admission, object{"tool_id": "c2", "name": "read_file", "args": object{"path": "a"}})
			r.emit("tool.complete", admission, object{"tool_id": "c1", "name": "terminal", "result": `{"exit_code":0}`})
			shown := r.sink.MessageCount()
			r.gateway.reply(methodSessionEvents, object{"snapshot_required": true})
			r.gateway.reply(methodSessionResume, snapshotWith(object{"replay_epoch": "epoch-2", "messages": tc.messages, "pending": tc.pending}))
			r.reconnect()

			assert.Equal(t, false, r.gateway.called(methodSessionResume)[0]["omit_messages"])
			added := r.sink.Messages()[shown:]
			require.NotEmpty(t, added)
			assert.Equal(t, "row:4", added[0].IdempotencyKey, "the first gap is the result of the open call")
			assert.Equal(t, agent.MessageCompletionError, added[0].Completion)
			assert.Equal(t, "row:5:call:0", added[1].IdempotencyKey, "the id of a finished call can occur again")
			assert.True(t, added[1].Opening)
			assert.Equal(t, "row:6", added[2].IdempotencyKey)
			assert.True(t, added[2].Closing)
			wantTexts := []string{"Missed answer."}
			if name == "the turn failed" {
				wantTexts = nil
			}
			assert.Equal(t, wantTexts, texts(added))
			ends := turnEnds(added)
			if tc.want == "" {
				assert.Empty(t, ends)
				assert.True(t, r.agent.PublishTurnActive().Active)
				return
			}
			require.Len(t, ends, 1)
			assert.Equal(t, tc.want, ends[0].Completion)
			assert.False(t, r.agent.PublishTurnActive().Active)
		})
	}
}

// A gateway that crashed reports the turn as unknown, and never runs it again.
func TestATurnThatTheGatewayLost(t *testing.T) {
	t.Parallel()
	for name, mine := range map[string]bool{"the prompt of the agent": true, "the prompt of another client": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			admission := "foreign"
			if mine {
				admission = r.prompt("Work.")
				r.emit("tool.start", admission, object{"tool_id": "c1", "name": "terminal", "args": object{"command": "make"}})
			}
			r.gateway.refuse(methodSessionEvents, "session_not_found")
			r.gateway.reply(methodSessionResume, snapshotWith(object{"replay_epoch": "epoch-2", "pending": []any{
				object{"admission_id": admission, "status": "unknown", "execution_generation": 1, "input_id": "elsewhere"},
			}}))
			r.reconnect()
			resolved := r.gateway.called(methodResolveUnknown)
			require.Len(t, resolved, 1, "Hermes keeps the queue closed until a client confirms the loss")
			assert.Equal(t, admission, resolved[0]["admission_id"])
			assert.False(t, r.agent.PublishTurnActive().Active)
			ends := turnEnds(r.sink.Messages())
			if !mine {
				assert.Empty(t, ends)
				assert.Empty(t, r.errorTexts())
				return
			}
			require.Len(t, ends, 1)
			assert.Equal(t, agent.MessageCompletionError, ends[0].Completion)
			require.Len(t, r.errorTexts(), 1)
			assert.Contains(t, r.errorTexts()[0], "stopped during this turn")
		})
	}
}

// A prompt that was sent before a crash, and whose turn this agent never saw.
func TestALostTurnThatNeverShowedItself(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.submit("Work.")
	require.NoError(t, err)
	r.gateway.reply(methodSessionResume, snapshotWith(object{"replay_epoch": "epoch-2", "pending": []any{
		object{"admission_id": "admission-1", "status": "unknown", "execution_generation": 1},
	}}))
	r.reconnect()
	require.Len(t, turnEnds(r.sink.Messages()), 1, "the message of the user needs an end")
	assert.False(t, r.agent.PublishTurnActive().Active)
}

func TestAReconnectWithdrawsTheRequestsThatEnded(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, prompt := range []string{"p1", "p2"} {
		r.emit("approval.request", "a1", object{"kind": "approval", "prompt_id": prompt, "choices": []string{"once", "deny"}})
	}
	r.gateway.reply(methodSessionResume, snapshotWith(object{
		"prompts": []any{object{"kind": "approval", "prompt_id": "p2", "choices": []string{"once", "deny"}}},
	}))
	r.reconnect()
	assert.Equal(t, []string{"hermes:prompt:p1"}, r.sink.CanceledControls())
	assert.Equal(t, 2, r.sink.PublishedControlCount(), "the request that still waits is not published again")
}

// The gateway ends the subscription of a connection that fell behind.
func TestAReplayGapAttachesAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	end := r.gateway.next("message.complete", admission, object{"admission_id": admission, "outcome": "completed", "text": "Done."})
	r.gateway.reply(methodSessionEvents, object{"events": []any{end}})
	r.gateway.reply(methodSessionResume, snapshotWith(object{"last_sequence": end["seq"]}))
	r.agent.HandleOutput(eventFrame(t, object{"type": eventReplayGap, "session_id": testSession, "payload": object{}}))
	r.eventually(func() bool { return len(turnEnds(r.sink.Messages())) == 1 }, "the missed end did not arrive")
	assert.Equal(t, 1, r.gateway.connected(), "the connection itself is good")
}

func TestAResumedForeignTurnIsForeign(t *testing.T) {
	t.Parallel()
	for name, automation := range map[string]bool{"another client": false, "automation": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeGateway(t)
			gateway.reply(methodSessionResume, snapshotWith(object{"pending": []any{
				object{"admission_id": "running", "status": "started", "input_id": "elsewhere", "automation": automation, "execution_generation": 9},
			}}))
			r := newRigWith(t, gateway, agent.Options{Session: agent.ResumeSession(testSession)})
			r.agent.mu.Lock()
			turn := *r.agent.turn
			r.agent.mu.Unlock()
			assert.Equal(t, !automation, turn.foreign)
			assert.EqualValues(t, 9, turn.generation)
			for _, row := range r.sink.Messages() {
				assert.NotEqual(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, row.Source)
			}
		})
	}
}

func TestKeepAlive(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.clock.Advance(gatewayPingInterval).MustWait(t.Context())
	r.eventually(func() bool { return len(r.gateway.called(methodPing)) == 1 }, "the client sent no keep-alive request")
	r.clock.Advance(gatewayPingInterval - time.Second).MustWait(t.Context())
	assert.Len(t, r.gateway.called(methodPing), 1)
}
