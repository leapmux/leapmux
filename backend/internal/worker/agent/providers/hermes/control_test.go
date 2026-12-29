package hermes

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func approval(promptID string) object {
	return object{
		"kind": "approval", "prompt_id": promptID, "execution_generation": 5, "command": "rm -rf ./x",
		"description": "deletes files", "choices": []string{"once", "session", "always", "deny"}, "timeout_s": 300,
	}
}

func questions(id string, qids ...string) object {
	list := []any{}
	for _, qid := range qids {
		list = append(list, object{"qid": qid, "question": "Which " + qid + "?", "choices": []string{"A (Recommended)", "B"}})
	}
	return object{"session_id": testSession, "questions": list}
}

// clarify sends a set of questions as a request of the gateway, and waits until
// the agent shows it.
func (r *rig) clarify(id string, params any) {
	r.t.Helper()
	before := r.sink.PublishedControlCount()
	r.gateway.request(id, requestClarify, params)
	r.eventually(func() bool { return r.sink.PublishedControlCount() > before }, "the questions did not appear")
}

func (r *rig) answer(key string, answer any) error {
	return r.agent.SendRawInput(r.sink.Answer(key, agent.ControlResponseEnvelope(key, answer)))
}

func TestPublishedControlKeys(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	r.emit("clarify.request", "a1", object{"kind": "clarify", "prompt_id": "p2", "question": "Your name?", "choices": []string{}})
	r.clarify("srq-1", questions("srq-1", "q1"))
	agenttest.AssertPublishedControlKeys(t, hermesProvider{}, r.sink)
	published := r.sink.PublishedControls()
	require.Len(t, published, 3)
	assert.Equal(t, "hermes:prompt:p1", published[0].RequestID)
	assert.Equal(t, "hermes:prompt:p2", published[1].RequestID)
	assert.Equal(t, "hermes:request:srq-1", published[2].RequestID)
	assert.Equal(t, testSession, published[0].AgentSessionID)

	r.emit("approval.request", "a1", approval("p1"))
	r.emit("approval.request", "a1", approval(""))
	r.emit("approval.request", "a1", "not an object")
	assert.Equal(t, 3, r.sink.PublishedControlCount(), "a repeated request and one without an identity publish nothing")
}

func TestAnsweringAnApproval(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	require.NoError(t, r.answer("hermes:prompt:p1", object{"choice": "session"}))
	assert.Equal(t, []map[string]any{
		{"session_id": testSession, "prompt_id": "p1", "execution_generation": float64(5), "choice": "session"},
	}, r.gateway.called(methodApprovalRespond))
	assert.ErrorIs(t, r.answer("hermes:prompt:p1", object{"choice": "once"}), errControlClosed)
	r.emit("approval.settled", "a1", object{"prompt_id": "p1"})
	assert.Empty(t, r.sink.CanceledControls(), "the answer of the user closed the request already")
}

func TestAnsweringQuestions(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("clarify.request", "a1", object{"kind": "clarify", "prompt_id": "p2", "execution_generation": 4, "question": "Your name?"})
	require.NoError(t, r.answer("hermes:prompt:p2", object{"answer": ""}))
	assert.Equal(t, "", r.gateway.called(methodClarifyRespond)[0]["answer"], "an empty answer is an answer")

	r.clarify("srq-1", questions("srq-1", "q1", "q2"))
	require.NoError(t, r.answer("hermes:request:srq-1", object{"answers": object{"q1": "A", "q2": nil}}))
	r.eventually(func() bool { return len(r.gateway.answered()) == 1 }, "the gateway received no response")
	answer := r.gateway.answered()[0]
	assert.JSONEq(t, `"srq-1"`, string(answer.ID))
	assert.JSONEq(t, `{"answers":{"q1":"A","q2":null}}`, string(answer.Result))
}

func TestAnAnswerThatDoesNotFit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	r.clarify("srq-1", questions("srq-1", "q1"))
	require.ErrorContains(t, r.answer("hermes:prompt:p1", object{"answer": "yes"}), "does not fit")
	require.ErrorContains(t, r.answer("hermes:request:srq-1", object{"choice": "once"}), "states no answers")
	require.ErrorIs(t, r.answer("hermes:prompt:unknown", object{"choice": "once"}), errControlClosed)
	require.ErrorContains(t, r.agent.SendRawInput(agent.RawInput{Data: []byte("not json")}), "cannot be read")

	stale := r.sink.Answer("hermes:prompt:p1", agent.ControlResponseEnvelope("hermes:prompt:p1", object{"choice": "once"}))
	stale.ControlInstanceID = "another"
	require.Error(t, r.agent.SendRawInput(stale))
	assert.Empty(t, r.gateway.called(methodApprovalRespond))
	assert.NoError(t, r.answer("hermes:prompt:p1", object{"choice": "once"}), "the request still waits after a refused answer")
}

func TestAnAnswerThatHermesRefuses(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	r.gateway.refuse(methodApprovalRespond, "prompt_not_found")
	err := r.answer("hermes:prompt:p1", object{"choice": "once"})
	require.ErrorContains(t, err, "prompt_not_found")
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)

	r.gateway.handle(methodApprovalRespond, func(map[string]any) any { r.gateway.drop(); return noReply{} })
	assert.ErrorIs(t, r.answer("hermes:prompt:p1", object{"choice": "once"}), agent.ErrDeliveryUncertain)
}

// Another client, a timeout, or the end of the turn can settle a request.
func TestARequestThatHermesSettled(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	r.clarify("srq-1", questions("srq-1", "q1"))
	r.emit("approval.settled", "a1", object{"prompt_id": "p1"})
	r.emit("request.cancel", "a1", object{"id": "srq-1", "method": "clarify", "reason": "resolved"})
	r.emit("approval.settled", "a1", object{})
	r.emit("request.cancel", "a1", object{"id": "unknown"})
	assert.Equal(t, []string{"hermes:prompt:p1", "hermes:request:srq-1"}, r.sink.CanceledControls())
	assert.ErrorIs(t, r.answer("hermes:prompt:p1", object{"choice": "once"}), errControlClosed)
}

// A request for a password reaches the user, and the answer reaches the gateway as
// its {value} result. A request that the Worker does not know is refused at once.
func TestAnsweringARequestForAValue(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.request("srq-1", requestSudo, object{"session_id": testSession, "command": "sudo ls"})
	r.eventually(func() bool { return r.sink.PublishedControlCount() == 1 }, "the request did not appear")
	assert.Equal(t, "hermes:request:srq-1", r.sink.PublishedControls()[0].RequestID)
	require.ErrorContains(t, r.answer("hermes:request:srq-1", object{"answers": object{}}), "states no value")
	require.NoError(t, r.answer("hermes:request:srq-1", object{"value": "hunter2"}))
	r.eventually(func() bool { return len(r.gateway.answered()) == 1 }, "the gateway received no response")
	answer := r.gateway.answered()[0]
	assert.JSONEq(t, `"srq-1"`, string(answer.ID))
	assert.JSONEq(t, `{"value":"hunter2"}`, string(answer.Result))
	assert.ErrorIs(t, r.answer("hermes:request:srq-1", object{"value": "again"}), errControlClosed)

	r.gateway.request("srq-2", requestSecret, object{"session_id": testSession, "env_var": "TENOR_API_KEY", "prompt": "Tenor API key"})
	r.eventually(func() bool { return r.sink.PublishedControlCount() == 2 }, "the second request did not appear")
	r.emit("request.cancel", "a1", object{"id": "srq-2", "method": requestSecret, "reason": "timeout"})
	assert.Equal(t, []string{"hermes:request:srq-2"}, r.sink.CanceledControls(), "Hermes skipped the request after its deadline")

	r.gateway.request("srq-3", "later", object{})
	r.eventually(func() bool { return len(r.gateway.answered()) == 2 }, "the agent did not refuse the request")
	assert.Equal(t, rpcMethodNotFound, r.gateway.answered()[1].Error.Code)
	assert.Equal(t, 2, r.sink.PublishedControlCount())
	assert.Empty(t, r.errorTexts())
}

func TestApprovalRequiresConfirmedYolo(t *testing.T) {
	t.Parallel()
	for name, value := range map[string]any{"unavailable": fakeRefusal{"busy"}, "disabled": "0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newFakeGateway(t)
			g.replySwitches(value, serviceTierNormal)
			g.reply(methodSessionResume, snapshotWith(object{"info": object{"yolo": true}}))
			r := newRigWith(t, g, agent.Options{Session: agent.ResumeSession(testSession)})
			r.emit("approval.request", "a1", approval("p1"))
			r.settle()
			assert.Empty(t, g.called(methodApprovalRespond))
			assert.Equal(t, 1, r.sink.PublishedControlCount())
		})
	}
}

func TestAutoApprovalRechecksTheCurrentMode(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: "yolo"})
	r.gateway.replySwitches("0", serviceTierNormal)
	r.emit("approval.request", "a1", approval("p1"))
	r.settle()
	assert.Empty(t, r.gateway.called(methodApprovalRespond))
	assert.Equal(t, 1, r.sink.PublishedControlCount())
}

func TestYoloApprovesWhatWaits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	r.clarify("srq-1", questions("srq-1", "q1"))
	r.gateway.replySwitches("1", serviceTierNormal)
	r.agent.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: "yolo"})
	r.settle()
	assert.Equal(t, "once", r.gateway.called(methodApprovalRespond)[0]["choice"])
	assert.Equal(t, []string{"hermes:prompt:p1"}, r.sink.CanceledControls(), "a question still waits for the user")

	// This request left Hermes before the mode changed.
	r.emit("approval.request", "a1", approval("p2"))
	r.settle()
	assert.Len(t, r.gateway.called(methodApprovalRespond), 2)
	assert.Equal(t, 2, r.sink.PublishedControlCount())

	r.gateway.refuse(methodApprovalRespond, "prompt_not_found")
	r.emit("approval.request", "a1", approval("p3"))
	r.settle()
	assert.Equal(t, 3, r.sink.PublishedControlCount(), "the user must see a request that LeapMux could not answer")
	assert.True(t, r.sink.LastPublishedControl().AutomaticAnswerFailed)
	r.gateway.reply(methodApprovalRespond, object{})
	require.NoError(t, r.answer("hermes:prompt:p3", object{"choice": "deny"}))
}

func TestARequestThatTheWorkerDidNotStoreIsForgotten(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.sink.PublicationError = errors.New("the database is full")
	r.emit("approval.request", "a1", approval("p1"))
	r.agent.mu.Lock()
	assert.Empty(t, r.agent.controls)
	r.agent.mu.Unlock()
	r.sink.PublicationError = nil
	r.emit("approval.request", "a1", approval("p1"))
	assert.Equal(t, 1, r.sink.PublishedControlCount(), "a repeated request gets another chance")
}

func TestTwoAnswersAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit("approval.request", "a1", approval("p1"))
	started, finish := make(chan struct{}), make(chan struct{})
	r.gateway.handle(methodApprovalRespond, func(map[string]any) any { close(started); <-finish; return object{} })
	done := make(chan error, 1)
	go func() { done <- r.answer("hermes:prompt:p1", object{"choice": "once"}) }()
	<-started
	require.ErrorIs(t, r.answer("hermes:prompt:p1", object{"choice": "deny"}), errControlClosed)
	close(finish)
	require.NoError(t, testutil.Receive(t, done, "the result of the first answer"))
	assert.Len(t, r.gateway.called(methodApprovalRespond), 1)
}

func TestAnsweringABatchedScheduleApproval(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	card := func(promptID string) object {
		return object{
			"kind": "approval", "prompt_id": promptID, "execution_generation": 5,
			"approval_kind": "schedule", "choices": []string{"once", "deny"},
			"jobs": []object{
				{"index": 1, "name": "Pack"},
				{"index": 2, "name": "Backup"},
				{"index": 1, "name": "Duplicate"},
			},
		}
	}
	r.emit("approval.request", "a1", card("p1"))
	require.NoError(t, r.answer("hermes:prompt:p1", object{"choice": "once"}))

	r.emit("approval.request", "a1", card("p2"))
	require.NoError(t, r.answer("hermes:prompt:p2", object{"choice": "deny"}))

	assert.Equal(t, []map[string]any{
		{"session_id": testSession, "prompt_id": "p1", "execution_generation": float64(5), "choice": "once", "include": []any{float64(1), float64(2)}},
		{"session_id": testSession, "prompt_id": "p2", "execution_generation": float64(5), "choice": "deny"},
	}, r.gateway.called(methodApprovalRespond))
}
