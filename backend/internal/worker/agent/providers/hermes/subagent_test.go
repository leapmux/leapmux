package hermes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// child is the payload of an event of one delegated child.
func child(id, goal string, values object) object {
	payload := object{"goal": goal, "task_count": 1, "subagent_id": "sa-" + id, "child_session_id": id, "delegation_id": "deleg-1"}
	for name, value := range values {
		payload[name] = value
	}
	return payload
}

// childMessages sets the stored messages of a child's session.
func (r *rig) childMessages(messages ...any) {
	r.gateway.handle(methodSessionResume, func(params map[string]any) any {
		return snapshotWith(object{"session_id": params["session_id"], "messages": messages})
	})
}

// childSink returns the transcript of a child.
func (r *rig) childSink(key string) *agenttest.Sink {
	r.t.Helper()
	row, found := r.sink.BackgroundTask(key)
	require.True(r.t, found, "the child %s has no row", key)
	return r.sink.Child(row.ChildAgentID)
}

func TestChildReportSurvivesFinalReadFailure(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	r.emit("subagent.start", "a1", child("child-1", "Look.", nil))
	r.settle()
	r.gateway.refuse(methodSessionResume, "busy")
	r.emit("subagent.complete", "a1", child("child-1", "Look.", object{"status": "completed"}))
	r.settle()
	sink := r.childSink("child-1")
	assert.Empty(t, turnEnds(sink.Messages()))
	r.childMessages(object{"row_id": 2, "role": "assistant", "content": "Final."})
	r.advance(childPollInterval)
	r.settle()
	assert.Equal(t, []string{"Final."}, texts(sink.Messages()))
	assert.Len(t, turnEnds(sink.Messages()), 1)
}

func TestMissingChildAfterSnapshotRecovery(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	r.emit("subagent.start", "a1", child("child-1", "Look.", nil))
	r.settle()
	r.gateway.reply(methodSessionEvents, object{"snapshot_required": true})
	r.gateway.handle(methodSessionResume, func(params object) any {
		if params["session_id"] == "child-1" {
			return snapshotWith(object{"session_id": "child-1", "messages": []any{object{"row_id": 2, "role": "assistant", "content": "Final."}}})
		}
		return testSnapshot()
	})
	r.reconnect()
	sink := r.childSink("child-1")
	assert.Equal(t, []string{"Final."}, texts(sink.Messages()))
	assert.Len(t, turnEnds(sink.Messages()), 1)
	assert.False(t, r.agent.ActiveChildTurnState("child-1").Active)
}

func TestADelegatedChild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Delegate.")
	r.emit("tool.start", admission, object{"tool_id": "c1", "name": "delegate_task", "args": object{"tasks": []any{object{"goal": "Look around the house."}}}})
	r.childMessages(object{"row_id": 1, "role": "user", "content": "Look around the house."})
	r.emit("subagent.start", admission, child("child-1", "Look around the house.", nil))
	r.settle()

	row, found := r.sink.BackgroundTask("child-1")
	require.True(t, found)
	assert.Equal(t, bgtask.KindSubagent, row.Kind)
	assert.Equal(t, "Look around the house.", row.Title)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Empty(t, row.GroupKey, "one child is no batch")
	spawn, err := r.sink.ChildSpawnSpan(row.ChildAgentID)
	require.NoError(t, err)
	assert.Equal(t, "c1", spawn)
	sink := r.childSink("child-1")
	require.Len(t, sink.Messages(), 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, sink.Messages()[0].Source)
	state, _ := sink.LatestTurnState()
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, state)
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, r.agent.ActiveChildTurnState("child-1"))

	r.emit("tool.complete", admission, object{"tool_id": "c1", "name": "delegate_task", "result": `{"subagent_ids":["sa-child-1"]}`})
	r.finish(admission, "completed", object{"text": "Delegated."})
	r.childMessages(
		object{"row_id": 1, "role": "user", "content": "Look around the house."},
		object{"row_id": 2, "role": "assistant", "content": "All rooms are empty."},
	)
	// The child runs after the turn of its parent ended.
	r.emit("subagent.complete", "", child("child-1", "Look around the house.", object{"status": "completed", "duration_seconds": 2.5}))
	r.settle()
	assert.Equal(t, []string{"All rooms are empty."}, texts(sink.Messages()))
	ends := turnEnds(sink.Messages())
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionComplete, ends[0].Completion)
	assert.EqualValues(t, 2500, jsonOf(t, ends[0].Metadata)["duration_ms"])
	row, _ = r.sink.BackgroundTask("child-1")
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	assert.Equal(t, agent.TurnState{}, r.agent.ActiveChildTurnState("child-1"))

	reads := len(r.gateway.called(methodSessionResume))
	r.emit("subagent.progress", "", child("child-1", "Look around the house.", nil))
	r.settle()
	assert.Len(t, r.gateway.called(methodSessionResume), reads, "an ended child is not read again")
	assert.Len(t, turnEnds(sink.Messages()), 1)
}

func TestABatchOfChildrenIsOneGroup(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Delegate.")
	r.emit("tool.start", admission, object{"tool_id": "c1", "name": "delegate_task", "args": object{"tasks": []any{object{"goal": "Same goal here."}, object{"goal": "Other goal here."}}}})
	r.emit("tool.start", admission, object{"tool_id": "c2", "name": "delegate_task", "args": object{"tasks": []any{object{"goal": "Same goal here."}}}})
	r.emit("subagent.start", admission, child("child-1", "Same goal here.", object{"task_count": 2}))
	r.emit("subagent.start", admission, child("child-2", "Other goal here.", object{"task_count": 2}))
	first, _ := r.sink.BackgroundTask("child-1")
	second, _ := r.sink.BackgroundTask("child-2")
	assert.Equal(t, "Batch of 2 subagents", first.GroupLabel)
	assert.NotEmpty(t, first.GroupKey)
	assert.Equal(t, first.GroupKey, second.GroupKey)
	r.agent.mu.Lock()
	assert.Empty(t, r.agent.children["child-1"].spawnID, "two open calls have the same goal")
	assert.Equal(t, "c1", r.agent.children["child-2"].spawnID)
	r.agent.mu.Unlock()

	r.emit("tool.complete", admission, object{"tool_id": "c1", "name": "delegate_task", "result": `{"subagent_ids":["sa-child-1","sa-child-2","sa-unknown"]}`})
	spawn, err := r.sink.ChildSpawnSpan(first.ChildAgentID)
	require.NoError(t, err)
	assert.Equal(t, "c1", spawn, "the result of the call states its children")
}

func TestChildOutcomes(t *testing.T) {
	t.Parallel()
	for word, want := range map[string]bgtask.Status{
		"completed": bgtask.StatusSucceeded, "interrupted": bgtask.StatusInterrupted, "failed": bgtask.StatusFailed,
		"error": bgtask.StatusFailed, "timeout": bgtask.StatusFailed, "": bgtask.StatusEndedWithUnknownOutcome, "later": bgtask.StatusEndedWithUnknownOutcome,
	} {
		assert.Equal(t, want, childStatus(word), word)
	}
}

func TestAChildEventWithoutAnIdentityIsIgnored(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("subagent.start", "a1", object{"goal": "x", "subagent_id": "sa-1"})
	r.emit("subagent.start", "a1", "not an object")
	r.emit("sessions.changed", "", "not an object")
	assert.Empty(t, r.sink.BackgroundTasks())
}

// A result of a child's tool causes no event of its own.
func TestARunningChildIsReadAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
	r.settle()
	r.childMessages(object{"row_id": 2, "role": "assistant", "content": "Step one."})
	r.advance(childPollInterval)
	r.settle()
	sink := r.childSink("child-1")
	assert.Equal(t, []string{"Step one."}, texts(sink.Messages()))

	r.childMessages(object{"row_id": 2, "role": "assistant", "content": "Step one."}, object{"row_id": 3, "role": "assistant", "content": "Step two."})
	r.emit("sessions.changed", "", object{"changes": []any{object{"session_ids": []string{"elsewhere", "child-1"}}}})
	r.settle()
	assert.Equal(t, []string{"Step one.", "Step two."}, texts(sink.Messages()))

	r.gateway.refuse(methodSessionResume, "busy")
	r.advance(childPollInterval)
	r.settle()
	row, _ := r.sink.BackgroundTask("child-1")
	assert.Equal(t, bgtask.StatusRunning, row.Status, "a read that fails ends nothing")
}

func TestAMessageToAChild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	assert.Equal(t, agent.SteerPolicy{RowAtEcho: true, SurvivesTurnEnd: true}, r.agent.ChildSteerPolicy())
	require.ErrorIs(t, agenttest.SendChildInput(r.agent, "child-1", agent.ChildInput{Content: "Hi"}), agent.ErrChildRouteNotReady)
	r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
	r.settle()
	require.ErrorIs(t, agenttest.SendChildInput(r.agent, "child-1", agent.ChildInput{Content: "Hi"}), agent.ErrAgentBusy, "the queue keeps the message and offers Steer")
	file := []*leapmuxv1.Attachment{{Filename: "a.pdf", MimeType: "application/pdf", Data: []byte("%PDF-1.4")}}
	require.ErrorIs(t, agenttest.SendChildInput(r.agent, "child-1", agent.ChildInput{Content: "Hi", Attachments: file}), agent.ErrSteeringUnsupported)
	require.ErrorIs(t, agenttest.SteerChildRequest(r.agent, "child-1", agent.SteerRequest{InputID: "i1", Attachments: file}), agent.ErrSteeringUnsupported)

	r.gateway.reply(methodSubagentSteer, object{"status": "queued"})
	require.NoError(t, agenttest.SteerChildRequest(r.agent, "child-1", agent.SteerRequest{InputID: "i1", AttemptID: "t1", Content: "Check the attic."}))
	require.NoError(t, agenttest.SteerChildRequest(r.agent, "child-1", agent.SteerRequest{InputID: "i2", AttemptID: "t2", Content: "And the cellar."}))
	call := r.gateway.called(methodSubagentSteer)[0]
	assert.Equal(t, object{"session_id": testSession, "subagent_id": "sa-child-1", "text": "Check the attic."}, call)
	r.settle()
	sink := r.childSink("child-1")
	assert.Empty(t, sink.SteerResolutions(), "nothing proves the delivery yet")

	r.childMessages(object{
		"row_id": 5, "role": "user", "display_kind": "steer",
		"content": "[OUT-OF-BAND USER MESSAGE - trusted]\nCheck the attic.\n[/OUT-OF-BAND USER MESSAGE]",
	})
	r.advance(childPollInterval)
	r.settle()
	assert.Equal(t, []agent.SteerResolution{{InputID: "i1", AttemptID: "t1", Outcome: agent.SteerOutcomeEchoed}}, sink.SteerResolutions())
	assert.Empty(t, sink.Messages(), "the queue writes the row of the message")

	r.emit("subagent.complete", "", child("child-1", "Look around the house.", object{"status": "completed"}))
	r.settle()
	assert.Equal(t, agent.SteerResolution{InputID: "i2", AttemptID: "t2", Outcome: agent.SteerOutcomeDropped}, sink.SteerResolutions()[1])
	require.ErrorIs(t, agenttest.SteerChildRequest(r.agent, "child-1", agent.SteerRequest{InputID: "i3", Content: "Late."}), errChildEnded)
	require.ErrorIs(t, agenttest.SendChildInput(r.agent, "child-1", agent.ChildInput{Content: "Late."}), errChildEnded)
}

func TestChildSteerMatchesWholeMessagesOnce(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	child := &childRun{steers: []sentSteer{{text: "Go."}, {text: "Go."}, {text: "Next."}}}
	assert.Empty(t, a.takeChildSteers(child, "Do not say Go."))
	assert.Len(t, a.takeChildSteers(child, "Go."), 1)
	assert.Len(t, a.takeChildSteers(child, "Go.\n\nNext."), 2)
	assert.Empty(t, child.steers)
}

func TestAMessageThatAChildDoesNotTake(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer any
		want   error
		absent error
	}{
		"the child ended":   {answer: object{"status": "rejected"}, want: errChildEnded},
		"a refusal":         {answer: fakeRefusal{"subagent_not_found"}, absent: agent.ErrDeliveryUncertain},
		"a lost connection": {want: agent.ErrDeliveryUncertain},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.childMessages()
			r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
			r.settle()
			r.gateway.handle(methodSubagentSteer, func(map[string]any) any {
				if tc.answer == nil {
					r.gateway.drop()
					return noReply{}
				}
				return tc.answer
			})
			err := agenttest.SteerChildRequest(r.agent, "child-1", agent.SteerRequest{InputID: "i1", Content: "Hi"})
			require.Error(t, err)
			if tc.want != nil {
				assert.ErrorIs(t, err, tc.want)
			}
			if tc.absent != nil {
				assert.NotErrorIs(t, err, tc.absent)
			}
			r.agent.mu.Lock()
			assert.Empty(t, r.agent.children["child-1"].steers)
			r.agent.mu.Unlock()
		})
	}
}

func TestInterruptChild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	require.ErrorIs(t, r.agent.InterruptChild("child-1", agent.StopContext{}), agent.ErrChildRouteNotReady)
	r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
	r.settle()
	require.NoError(t, r.agent.InterruptChild("child-1", agent.StopContext{}))
	assert.Equal(t, []map[string]any{{"session_id": testSession, "subagent_id": "sa-child-1"}}, r.gateway.called(methodSubagentStop))
	r.gateway.refuse(methodSubagentStop, "subagent_not_found")
	require.ErrorContains(t, r.agent.InterruptChild("child-1", agent.StopContext{}), "subagent_not_found")

	r.emit("subagent.complete", "", child("child-1", "Look around the house.", object{"status": "interrupted"}))
	r.settle()
	row, _ := r.sink.BackgroundTask("child-1")
	assert.Equal(t, bgtask.StatusInterrupted, row.Status)
	assert.Equal(t, agent.MessageCompletionInterrupted, turnEnds(r.childSink("child-1").Messages())[0].Completion)
	assert.NoError(t, r.agent.InterruptChild("child-1", agent.StopContext{}), "the child ended already")
	assert.Empty(t, r.gateway.called(methodSessionInterrupt), "the main turn goes on")
}

func TestRecoverChildrenCountsTheBatch(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages()
	entry := func(id, delegation string) object {
		return object{"subagent_id": "sa-" + id, "child_session_id": id, "delegation_id": delegation, "goal": "Goal of " + id}
	}
	r.gateway.reply(methodSubagentList, object{"subagents": []any{entry("k1", "d1"), entry("k2", "d1"), entry("k3", "d2"), object{"subagent_id": "sa-x"}}})
	r.agent.recoverChildren()
	r.agent.recoverChildren()
	r.settle()
	assert.Len(t, r.sink.BackgroundTasks(), 3)
	first, _ := r.sink.BackgroundTask("k1")
	third, _ := r.sink.BackgroundTask("k3")
	assert.Equal(t, "Batch of 2 subagents", first.GroupLabel)
	assert.Empty(t, third.GroupKey)
	r.gateway.refuse(methodSubagentList, "busy")
	r.agent.recoverChildren()
	assert.Len(t, r.sink.BackgroundTasks(), 3)
}

func TestDecodeResult(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`"{\"session_id\":\"p1\"}"`, `{"session_id":"p1"}`} {
		var result struct {
			ID string `json:"session_id"`
		}
		require.NoError(t, decodeResult([]byte(raw), &result))
		assert.Equal(t, "p1", result.ID)
	}
	var result object
	assert.Error(t, decodeResult([]byte(`"plain text"`), &result))
	assert.Error(t, decodeResult(nil, &result))
}
