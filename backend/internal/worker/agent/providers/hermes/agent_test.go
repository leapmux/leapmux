package hermes

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestPublishTurnActiveRaisesItsToken(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newAgent(agent.Options{AgentID: "agent-1"}, agent.NewProviderServices(sink), hermesCLI{}, testutil.NewQuartzMock(t))
	agenttest.AssertRisingTurnTokens(t, sink, a)
}

func TestBusyRefusalRepublishesTheTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.prompt("Work.")
	_, err := r.submit("Another message.")
	agenttest.AssertBusyRefusalRepublishesTheTurn(t, &r.sink.Sink, r.agent, err)
	assert.Len(t, r.gateway.called(methodPromptSubmit), 1, "a busy agent sends nothing")
}

func TestRejectsMissingAndReplacedSessions(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	agenttest.AssertRejectsMissingAndReplacedSessions(t, r.agent)
	assert.Empty(t, r.gateway.called(methodPromptSubmit))
}

func TestSendInputSubmitsThePromptAndReturnsItsIdentity(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.acceptPrompts()
	delivery, err := r.agent.SendInputForSession(testSession, agent.Input{Text: "Read the file."})
	require.NoError(t, err)

	calls := r.gateway.called(methodPromptSubmit)
	require.Len(t, calls, 1)
	assert.Equal(t, testSession, calls[0]["session_id"])
	assert.Equal(t, "Read the file.", calls[0]["text"])
	assert.Equal(t, true, calls[0]["clarify_batch"])
	assert.NotContains(t, calls[0], "attachments")
	assert.Equal(t, calls[0]["submission_id"], delivery.Receipt.InputID)
	assert.Equal(t, testSession, delivery.Receipt.SessionID)
	assert.Equal(t, "admission-1", delivery.Receipt.TurnID)

	state, published := r.sink.LatestTurnState()
	require.True(t, published)
	assert.Equal(t, agent.TurnState{Active: true}, state, "the prompt holds the queue, and nothing runs that a steer could reach")
	r.emit("message.start", "admission-1", object{"turn_id": "turn-1"})
	state, _ = r.sink.LatestTurnState()
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, state)
	r.finish("admission-1", "completed", nil)
	state, _ = r.sink.LatestTurnState()
	assert.Equal(t, agent.TurnState{}, state)
}

// The events of a turn and the response of its submission use one connection,
// but the response can arrive last.
func TestATurnThatRunsBeforeItsSubmissionIsAnswered(t *testing.T) {
	t.Parallel()
	for name, ended := range map[string]bool{"the turn runs": false, "the turn ended": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.gateway.handle(methodPromptSubmit, func(params map[string]any) any {
				r.emit("session.info", "", object{"pending": []any{object{"admission_id": "early", "status": "queued", "input_id": params["submission_id"], "text": "Hi"}}})
				r.emit("message.start", "early", object{"turn_id": "turn-1"})
				if ended {
					r.finish("early", "completed", object{"text": "Hello."})
				}
				return object{"admission_id": "early", "status": "queued"}
			})
			delivery, err := r.agent.SendInput(agent.Input{Text: "Hi"})
			require.NoError(t, err)
			assert.Equal(t, "early", delivery.Receipt.TurnID)
			assert.Equal(t, !ended, r.agent.PublishTurnActive().Active)
			for _, row := range r.sink.Messages() {
				assert.NotEqual(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, row.Source, "the queue writes the row of the user's own prompt")
			}
		})
	}
}

func TestSendInputReturnsARefusal(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.refuse(methodPromptSubmit, "queue_full")
	_, err := r.agent.SendInput(agent.Input{Text: "Hi"})
	require.ErrorContains(t, err, "queue_full")
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, "a refused prompt reached no model")
	assert.False(t, r.agent.PublishTurnActive().Active)
}

func TestSendInputRejectsAnAcceptanceWithoutAnAdmission(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.reply(methodPromptSubmit, object{"status": "queued"})
	_, err := r.agent.SendInput(agent.Input{Text: "Hi"})
	require.ErrorContains(t, err, "has no admission")
	assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
}

// Hermes can run a prompt although the connection failed before its response.
func TestALostSubmissionIsUncertainUntilTheGatewayListsIt(t *testing.T) {
	t.Parallel()
	for name, listed := range map[string]bool{"not listed": false, "listed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.gateway.handle(methodPromptSubmit, func(params map[string]any) any {
				if listed {
					r.emit("session.info", "", object{"pending": []any{object{"admission_id": "adm", "status": "queued", "input_id": params["submission_id"], "text": "Hi"}}})
					r.emit("message.start", "adm", object{"turn_id": "turn-1"})
				}
				r.gateway.drop()
				return noReply{}
			})
			delivery, err := r.agent.SendInput(agent.Input{Text: "Hi"})
			if !listed {
				require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
				assert.Empty(t, delivery.Receipt)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "adm", delivery.Receipt.TurnID)
		})
	}
}

func TestSteerInputReachesTheRunningTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.gateway.reply(methodSessionSteer, object{"status": "queued"})
	delivery, err := r.agent.SteerInput(agent.SteerRequest{InputID: "input-1", Content: "Also test it."})
	require.NoError(t, err)
	assert.Equal(t, admission, delivery.Receipt.TurnID)
	assert.NotEmpty(t, delivery.Receipt.InputID)
	calls := r.gateway.called(methodSessionSteer)
	require.Len(t, calls, 1)
	assert.Equal(t, "Also test it.", calls[0]["text"])
	assert.EqualValues(t, 1, calls[0]["execution_generation"])

	r.finish(admission, "completed", nil)
	assert.Empty(t, r.sink.RequeuedInputs(), "Hermes delivers each accepted message of a completed turn")
	assert.True(t, r.agent.SteerSurvivesTurnEnd())
}

func TestSteerCompletesBeforeAcknowledgement(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	id := r.prompt("Work.")
	r.gateway.handle(methodSessionSteer, func(object) any {
		r.finish(id, "completed", object{"text": "Done."})
		return object{"status": "queued"}
	})
	delivery, err := r.agent.SteerInput(agent.SteerRequest{InputID: "s", Content: "Check."})
	require.NoError(t, err)
	turns := r.sink.NativeReplyTurns()
	require.Len(t, turns, 1)
	require.Len(t, turns[0].Inputs, 2)
	assert.Equal(t, delivery.Receipt.InputID, turns[0].Inputs[1].InputID)
	assert.Len(t, turns[0].Items, 1)
}

func TestASteerCarriesTextFilesAndImages(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.prompt("Work.")
	r.gateway.reply(methodSessionSteer, object{"status": "queued"})
	image := []byte("\x89PNG\r\n\x1a\nimage")
	_, err := r.agent.SteerInput(agent.SteerRequest{InputID: "input-1", Content: "Look.", Attachments: []*leapmuxv1.Attachment{
		{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("The note.")},
		{Filename: "shot.png", MimeType: "image/png", Data: image},
	}})
	require.NoError(t, err)
	text := r.gateway.called(methodSessionSteer)[0]["text"].(string)
	assert.True(t, strings.HasPrefix(text, "Look.\n\nAttached image, saved as a file."), text)
	assert.Contains(t, text, "The note.")
	var path string
	for line := range strings.Lines(text) {
		if name, found := strings.CutPrefix(strings.TrimSpace(line), "- "); found {
			path = name
		}
	}
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, image, saved)
}

func TestSteerInputRefusals(t *testing.T) {
	t.Parallel()
	request := agent.SteerRequest{InputID: "input-1", Content: "Also test it."}
	cases := map[string]struct {
		answer  any
		request agent.SteerRequest
		idle    bool
		want    error
		absent  error
	}{
		"no turn runs":              {request: request, idle: true, want: agent.ErrNoActiveTurn},
		"the turn takes no message": {request: request, answer: object{"status": "rejected"}, want: agent.ErrNoActiveTurn},
		"the turn ended":            {request: request, answer: fakeRefusal{reasonStaleGeneration}, want: agent.ErrNoActiveTurn},
		"another refusal":           {request: request, answer: fakeRefusal{"session_closed"}, absent: agent.ErrDeliveryUncertain},
		"a file that text cannot hold": {
			request: agent.SteerRequest{InputID: "input-1", Attachments: []*leapmuxv1.Attachment{{Filename: "a.pdf", MimeType: "application/pdf", Data: []byte("%PDF-1.4")}}},
			want:    agent.ErrSteeringUnsupported,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			if !tc.idle {
				r.prompt("Work.")
			}
			if tc.answer != nil {
				r.gateway.reply(methodSessionSteer, tc.answer)
			}
			_, err := r.agent.SteerInput(tc.request)
			require.Error(t, err)
			if tc.want != nil {
				assert.ErrorIs(t, err, tc.want)
			}
			if tc.absent != nil {
				assert.NotErrorIs(t, err, tc.absent)
			}
			require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
			if !tc.idle {
				r.finish("admission-1", "cancelled", nil)
			}
			assert.Empty(t, r.sink.RequeuedInputs(), "the queue keeps a refused message by itself")
		})
	}
}

func TestALostSteerIsUncertain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.prompt("Work.")
	r.gateway.handle(methodSessionSteer, func(map[string]any) any { r.gateway.drop(); return noReply{} })
	_, err := r.agent.SteerInput(agent.SteerRequest{InputID: "input-1", Content: "Also test it."})
	assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
}

// The stored messages of a stopped turn decide whether the model read a message.
func TestAStoppedTurnHandsBackTheMessagesThatTheModelDidNotRead(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.gateway.reply(methodSessionSteer, object{"status": "queued"})
	for _, request := range []agent.SteerRequest{{InputID: "read", Content: "First."}, {InputID: "dropped", Content: "Second."}} {
		_, err := r.agent.SteerInput(request)
		require.NoError(t, err)
	}
	r.gateway.reply(methodTranscript, object{"rows": []any{
		object{"row_id": 10, "text": "Work."},
		object{"row_id": 12, "text": "First.", "display_kind": "steer"},
		object{"row_id": 5, "text": "Second.", "display_kind": "steer"},
	}})
	r.finish(admission, "cancelled", object{"persisted_turn": object{"row_ids": []int{10, 11, 12}, "user_row_ids": []int{10, 12}}})
	requeued := r.sink.RequeuedInputs()
	require.Len(t, requeued, 1)
	assert.Equal(t, "dropped", requeued[0].Request.InputID)
}

func TestSteerDeliveryNeedsCompleteEvidence(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		reply     any
		second    string
		uncertain bool
	}{
		"failed":    {fakeRefusal{"busy"}, "Again.", true},
		"truncated": {object{"rows": []any{}}, "Again.", true},
		"duplicate": {object{"rows": []any{object{"row_id": 12, "text": "Check logs.", "display_kind": "steer"}}}, "Check logs.", false},
		"substring": {object{"rows": []any{object{"row_id": 12, "text": "Check logs.", "display_kind": "steer"}}}, "logs.", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			id := r.prompt("Work.")
			r.gateway.reply(methodSessionSteer, object{"status": "queued"})
			for _, req := range []agent.SteerRequest{{InputID: "first", Content: "Check logs."}, {InputID: "second", Content: tc.second}} {
				_, err := r.agent.SteerInput(req)
				require.NoError(t, err)
			}
			r.gateway.reply(methodTranscript, tc.reply)
			r.finish(id, "cancelled", object{"persisted_turn": object{"user_row_ids": []int{10, 12}}})
			if tc.uncertain {
				assert.Empty(t, r.sink.RequeuedInputs())
				require.Len(t, r.errorTexts(), 1)
				assert.Contains(t, r.errorTexts()[0], "could not confirm")
				return
			}
			require.Len(t, r.sink.RequeuedInputs(), 1)
			assert.Equal(t, "second", r.sink.RequeuedInputs()[0].Request.InputID)
		})
	}
}

func TestAStoppedTurnReportsAMessageThatCannotBeQueuedAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	admission := r.prompt("Work.")
	r.gateway.reply(methodSessionSteer, object{"status": "queued"})
	_, err := r.agent.SteerInput(agent.SteerRequest{InputID: "input-1", Content: "Second."})
	require.NoError(t, err)
	r.sink.RequeueErr = errors.New("the queue is gone")
	r.finish(admission, "cancelled", nil)
	require.Len(t, r.errorTexts(), 1)
	assert.Contains(t, r.errorTexts()[0], "Second.")
	assert.Empty(t, r.gateway.called(methodTranscript), "a turn with one stored user message delivered none of the messages")
}

func TestClearContextStartsANewAgent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.agent.ClearContext("")
	assert.ErrorIs(t, err, agent.ErrContextClearUnsupported)
	assert.Empty(t, r.gateway.called(methodSessionMutate), "the conversation stays in the history of Hermes")
}

func TestAnAgentOwnsNoProcess(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	assert.Zero(t, r.agent.RootPID())
	assert.Empty(t, r.agent.Stderr())
	assert.Equal(t, "agent-1", r.agent.AgentID())
	assert.True(t, r.agent.SupportsSteering())
	r.agent.Stop()
	assert.False(t, r.agent.SupportsSteering())
	_, err := r.agent.SendInput(agent.Input{Text: "Hi"})
	assert.ErrorIs(t, err, errAgentStopped)
	_, err = r.agent.SteerInput(agent.SteerRequest{InputID: "input-1", Content: "x"})
	assert.ErrorIs(t, err, errAgentStopped)
}

func TestHandleOutputIgnoresAFrameThatIsNotJSONRPC(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	before := r.sink.MessageCount()
	for _, frame := range []string{"", "not json", "[]", `{"jsonrpc":"2.0","method":"event"}`, `{"jsonrpc":"2.0","method":"event","params":{"payload":{}}}`, `{"jsonrpc":"2.0","method":"later"}`} {
		r.agent.HandleOutput([]byte(frame))
	}
	assert.Equal(t, before, r.sink.MessageCount())
	assert.Empty(t, r.sink.PersistedNotifications())
}

func TestDiscardOutputStoresNothingMore(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.prompt("Work.")
	before := r.sink.MessageCount()
	r.agent.DiscardOutput()
	r.emit("tool.start", "admission-1", object{"tool_id": "call-1", "name": "terminal", "args": object{}})
	r.agent.Stop()
	assert.Equal(t, before, r.sink.MessageCount())
}

func TestWithoutSteerRemovesOneInput(t *testing.T) {
	t.Parallel()
	steers := []sentSteer{{InputID: "a"}, {InputID: "b"}}
	assert.Equal(t, steers[1:], withoutSteer(steers, "a"))
	assert.Equal(t, steers, withoutSteer(steers, "c"))
	assert.Empty(t, withoutSteer(nil, "a"))
	assert.Len(t, steers, 2, "the argument does not change")
}

func jsonOf(t *testing.T, raw []byte) object {
	t.Helper()
	var value object
	require.NoError(t, json.Unmarshal(raw, &value))
	return value
}
